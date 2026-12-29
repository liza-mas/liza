package git

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/liza-mas/liza/internal/gitenv"
)

// VersionAbsent is the version of a path that a layer does not hold. Any other
// version is git's "<mode> <object ID>"; an unmerged index entry joins its
// stages.
const VersionAbsent = "absent"

// Modes git records for the files it stores.
const (
	modeRegular    = "100644"
	modeExecutable = "100755"
	modeSymlink    = "120000"
)

// recordFields counts what ls-tree and ls-files --stage print before a path.
const recordFields = 3

// versionOther marks a working path git cannot store, such as a socket or a
// nested repository.
const versionOther = "other"

// IsAbsent reports a stat error meaning that nothing is at the path, also when
// a file stands where one of its directories was.
func IsAbsent(err error) bool {
	return errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

// TreeVersions returns the version treeish holds of each path.
func (g *Git) TreeVersions(wtPath, treeish string, paths []string) (map[string]string, error) {
	all, err := g.allTreeVersions(wtPath, treeish)
	if err != nil {
		return nil, err
	}
	versions := make(map[string]string, len(paths))
	for _, path := range paths {
		versions[path] = VersionAbsent
		if version, ok := all[path]; ok {
			versions[path] = version
		}
	}
	return versions, nil
}

// allTreeVersions returns the version treeish holds of every path in it.
func (g *Git) allTreeVersions(wtPath, treeish string) (map[string]string, error) {
	output, err := gitenv.Output(wtPath, "ls-tree", "-r", "-z", "--full-tree", treeish)
	if err != nil {
		return nil, fmt.Errorf("list %s: %w", treeish, err)
	}
	versions := map[string]string{}
	for _, record := range splitNUL(output) {
		meta, path, ok := strings.Cut(record, "\t")
		fields := strings.Fields(meta)
		if !ok || len(fields) != recordFields {
			return nil, fmt.Errorf("unexpected git entry %q", record)
		}
		versions[path] = fields[0] + " " + fields[2]
	}
	return versions, nil
}

// LayerVersions returns the distinct versions HEAD, the index and the working
// file hold of each path. Working content is hashed, never stored.
func (g *Git) LayerVersions(wtPath string, paths []string) (map[string][]string, error) {
	head, err := g.TreeVersions(wtPath, "HEAD", paths)
	if err != nil {
		return nil, err
	}
	index, err := g.IndexVersions(wtPath, paths)
	if err != nil {
		return nil, err
	}
	entries, err := dirtyEntries(wtPath)
	if err != nil {
		return nil, err
	}
	working, err := workingVersions(wtPath, paths, index, entries)
	if err != nil {
		return nil, err
	}
	layers := make(map[string][]string, len(paths))
	for _, path := range paths {
		versions := []string{head[path]}
		for _, version := range []string{index[path], working[path]} {
			if version != versions[0] && version != versions[len(versions)-1] {
				versions = append(versions, version)
			}
		}
		layers[path] = versions
	}
	return layers, nil
}

// IndexVersions returns the version staged for each path.
func (g *Git) IndexVersions(wtPath string, paths []string) (map[string]string, error) {
	output, err := gitenv.Output(wtPath, "ls-files", "--stage", "--full-name", "-z", ":/")
	if err != nil {
		return nil, fmt.Errorf("list index: %w", err)
	}
	return versionsOf(paths, output, func(fields []string) string { return fields[0] + " " + fields[1] })
}

// versionsOf reads "<fields>\t<path>" records for paths.
func versionsOf(paths []string, output []byte, version func(fields []string) string) (map[string]string, error) {
	versions := make(map[string]string, len(paths))
	for _, path := range paths {
		versions[path] = VersionAbsent
	}
	for _, record := range splitNUL(output) {
		meta, path, ok := strings.Cut(record, "\t")
		fields := strings.Fields(meta)
		if !ok || len(fields) != recordFields {
			return nil, fmt.Errorf("unexpected git entry %q", record)
		}
		switch known, wanted := versions[path]; {
		case !wanted:
		case known == VersionAbsent:
			versions[path] = version(fields)
		default:
			versions[path] = known + "," + version(fields)
		}
	}
	return versions, nil
}

// NamesRevision reports whether git checkout, run in dir, takes operand for a
// revision: one that resolves, a merge base, the previous branch, or a branch
// only a remote has. An operand it cannot read is not one.
func (g *Git) NamesRevision(dir, operand string) bool {
	if operand == "-" || strings.Contains(operand, "...") {
		return true
	}
	if _, err := gitenv.Output(dir, "rev-parse", "--verify", "--quiet", "--end-of-options", operand+"^{tree}"); err == nil {
		return true
	}
	remote, err := gitenv.Output(dir, "for-each-ref", "--count=1", "--format=%(refname)", "refs/remotes/*/"+operand)
	return err == nil && len(remote) > 0
}

func workingVersions(wtPath string, paths []string, index map[string]string, entries []dirtyEntry) (map[string]string, error) {
	changed := make(map[string]bool, len(entries))
	for _, entry := range entries {
		changed[entry.path] = changed[entry.path] || entry.worktree
	}
	versions := make(map[string]string, len(paths))
	modes := map[string]string{}
	var files []string
	for _, path := range paths {
		if !changed[path] {
			versions[path] = index[path]
			continue
		}
		file := filepath.Join(wtPath, filepath.FromSlash(path))
		info, err := os.Lstat(file)
		switch {
		case IsAbsent(err):
			versions[path] = VersionAbsent
		case err != nil:
			return nil, err
		case info.Mode()&os.ModeSymlink != 0:
			target, err := os.Readlink(file)
			if err != nil {
				return nil, err
			}
			oid, err := gitenv.OutputWithStdin(wtPath, target, "hash-object", "--no-filters", "--stdin")
			if err != nil {
				return nil, fmt.Errorf("hash %s: %w", path, err)
			}
			versions[path] = modeSymlink + " " + strings.TrimSpace(string(oid))
		case info.Mode().IsRegular():
			modes[path] = modeRegular
			if info.Mode().Perm()&0o111 != 0 {
				modes[path] = modeExecutable
			}
			files = append(files, path)
		case info.IsDir() && index[path] != VersionAbsent: // A directory replaced the file.
			versions[path] = VersionAbsent
		default:
			versions[path] = versionOther
		}
	}
	return versions, hashWorkingFiles(wtPath, files, modes, index, versions)
}

// hashWorkingFiles fills in the version of regular files, with the filters git
// add would apply.
func hashWorkingFiles(wtPath string, files []string, modes, index, versions map[string]string) error {
	if len(files) == 0 {
		return nil
	}
	// Without a trusted executable bit git keeps the staged one.
	trusted, err := gitenv.Output(wtPath, "config", "--type=bool", "--default=true", "--get", "core.fileMode")
	if err != nil {
		return fmt.Errorf("read core.fileMode: %w", err)
	}
	if strings.TrimSpace(string(trusted)) == "false" {
		for _, path := range files {
			modes[path] = modeRegular
			if strings.HasPrefix(index[path], modeExecutable) {
				modes[path] = modeExecutable
			}
		}
	}
	// One path per line; a name holding a line break is hashed on its own.
	var batch []string
	for _, path := range files {
		if strings.ContainsAny(path, "\n\"") {
			oid, err := gitenv.Output(wtPath, "hash-object", "--", path)
			if err != nil {
				return fmt.Errorf("hash %s: %w", path, err)
			}
			versions[path] = modes[path] + " " + strings.TrimSpace(string(oid))
			continue
		}
		batch = append(batch, path)
	}
	if len(batch) == 0 {
		return nil
	}
	output, err := gitenv.OutputWithStdin(wtPath, strings.Join(batch, "\n")+"\n", "hash-object", "--stdin-paths")
	if err != nil {
		return fmt.Errorf("hash working files: %w", err)
	}
	oids := strings.Fields(string(output))
	if len(oids) != len(batch) {
		return fmt.Errorf("hash working files: %d of %d hashed", len(oids), len(batch))
	}
	for i, path := range batch {
		versions[path] = modes[path] + " " + oids[i]
	}
	return nil
}
