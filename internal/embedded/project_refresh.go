package embedded

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/liza-mas/liza/internal/paths"
)

// projectPathState classifies a release-owned path below a project root.
type projectPathState int

const (
	// projectPathAbsent: nothing there, or a directory above it is not a
	// directory.
	projectPathAbsent projectPathState = iota
	// projectPathRegular: a regular file reached without following a link.
	projectPathRegular
	// projectPathForeign: the path, or a directory between the project root
	// and it, is a symlink or another non-regular entry (a Windows junction,
	// for instance). Writing there would land in a file or directory that can
	// be shared by other repositories or live outside this one.
	projectPathForeign
)

// inspectProjectPath walks path from projectRoot one entry at a time with
// Lstat, so neither the file nor a directory above it is followed when it is
// a link. The project root itself may be a link. info is the
// file's Lstat result when the state is projectPathRegular.
func inspectProjectPath(projectRoot, path string) (projectPathState, os.FileInfo, error) {
	rel, err := filepath.Rel(projectRoot, path)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return projectPathAbsent, nil, fmt.Errorf("%s is not below %s", path, projectRoot)
	}
	parts := strings.Split(rel, string(filepath.Separator))
	current := projectRoot
	for i, part := range parts {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if os.IsNotExist(err) {
			return projectPathAbsent, nil, nil
		}
		if err != nil {
			return projectPathAbsent, nil, err
		}
		leaf := i == len(parts)-1
		switch state := classifyProjectEntry(info.Mode(), leaf); state {
		case projectPathRegular:
			return state, info, nil
		case projectPathForeign:
			// Windows marks a file carrying a reparse point that is not a link
			// (a OneDrive or compressed file) irregular. It is still this file,
			// as before the walk existed: Stat lands on the same file.
			if leaf && info.Mode()&os.ModeIrregular != 0 && info.Mode()&os.ModeSymlink == 0 {
				target, statErr := os.Stat(current)
				if irregularLeafIsFile(info, target, statErr) {
					return projectPathRegular, info, nil
				}
			}
			return state, nil, nil
		case projectPathAbsent:
			return state, nil, nil
		}
	}
	return projectPathAbsent, nil, nil
}

// projectPathDescend is classifyProjectEntry's answer for a directory the
// walk goes through.
const projectPathDescend projectPathState = -1

// classifyProjectEntry classifies one entry of inspectProjectPath's walk from
// its Lstat mode. A directory is descended even when Windows also marks it
// irregular: a directory reparse point that is not a link (a OneDrive folder,
// for instance) keeps ModeDir, while a symlink or junction never has it.
func classifyProjectEntry(mode os.FileMode, leaf bool) projectPathState {
	switch {
	case leaf && mode.IsRegular():
		return projectPathRegular
	case leaf:
		return projectPathForeign
	case mode.IsDir() && mode&os.ModeSymlink == 0:
		return projectPathDescend
	case mode&(os.ModeSymlink|os.ModeIrregular) != 0:
		return projectPathForeign
	default:
		// A file where a directory should be: nothing can be below it.
		return projectPathAbsent
	}
}

// irregularLeafIsFile reports whether a leaf Lstat called irregular is a file
// of its own rather than a link: Stat (stat, statErr) resolves to the same
// file, and not to a directory. A junction or other link resolves elsewhere.
func irregularLeafIsFile(lstat, stat os.FileInfo, statErr error) bool {
	return statErr == nil && !stat.IsDir() && os.SameFile(lstat, stat)
}

// scriptCurrent reports whether an installed script holds want and can run.
// Executable, not exactly 0755: a git checkout applies the umask (0775 under
// umask 002), and the hook commands need only -x. Windows has no executable
// bit to compare.
func scriptCurrent(info os.FileInfo, content, want []byte) bool {
	return bytes.Equal(content, want) && (runtime.GOOS == "windows" || info.Mode().Perm()&0o100 != 0)
}

// linkedScriptCurrent reports whether the script a foreign path leads to
// already holds want and can run. Reading through a link is harmless; only
// writing is not. Only a regular target is read, so a FIFO never blocks.
func linkedScriptCurrent(path string, want []byte) bool {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	content, err := os.ReadFile(path)
	return err == nil && scriptCurrent(info, content, want)
}

// HookRefreshReport describes what RefreshInstalledHooks did, or what
// PlanHookRefresh found it would do.
type HookRefreshReport struct {
	// Installed reports whether any hook set was found installed by init.
	Installed bool
	// Refreshed lists the hook scripts written (by PlanHookRefresh: to be
	// written): added, or rewritten because their content or mode (not on
	// Windows) differed from this binary's.
	Refreshed []string
	// Skipped lists managed script paths not written because they, or a
	// directory above them in the project, are not regular (a symlink to a
	// user script or to a shared hooks directory, for instance), and what
	// they lead to differs from this binary's script or is missing.
	Skipped []string
	// Pending (PlanHookRefresh only) lists linked scripts out of date now that
	// the refresh brings up to date by writing what they lead to (a link to
	// another provider's copy, for instance); RefreshInstalledHooks reports
	// them in neither list.
	Pending []string
	// MalformedConfigs lists hook configs that could not be parsed, or that
	// are not regular files and so are never read (a FIFO or a device); their
	// hook set is treated as not installed and the other sets are still
	// refreshed.
	MalformedConfigs []string
}

// installedHookSet is one provider's hook scripts and the hook config that
// proves init installed them.
type installedHookSet struct {
	dir      string
	contents map[string][]byte
	config   string
	// isAnchor reports whether a config string is a command init generates to
	// register this set's enforce-init.sh. A script name alone proves nothing:
	// a repository that never ran init can hold its own git-guard.sh.
	isAnchor func(string) bool
	// configOwned: init alone writes the config (a brand-named file).
	configOwned bool
	// name is the provider: it names the hooks directory (.<name>/hooks/)
	// and the set's record of installed hooks.
	name string
	// release is the embedded hook config init installs.
	release []byte
}

// ownedAssetPresent reports whether an asset of ours sits beside the set's
// config: the config itself when only init writes it, else the set's
// enforce-init.sh. It decides only what is reported for a config that cannot
// be read, never whether anything is written.
func (s installedHookSet) ownedAssetPresent() bool {
	if s.configOwned {
		return true
	}
	_, err := os.Lstat(filepath.Join(s.dir, "enforce-init.sh"))
	return err == nil
}

func projectHookSets(projectRoot string) ([]installedHookSet, error) {
	claudeAnchor, err := embeddedAnchor(RenderedClaudeSettings(), ".claude/hooks/enforce-init.sh")
	if err != nil {
		return nil, fmt.Errorf("parse embedded claude-settings.json: %w", err)
	}
	copilotAnchor, err := embeddedAnchor(renderEmbeddedAsset(copilotHooksContent), ".copilot/hooks/enforce-init.sh")
	if err != nil {
		return nil, fmt.Errorf("parse embedded copilot-hooks.json: %w", err)
	}
	codexAnchor := func(command string) bool {
		return currentGeneratedCodexHookID(command) == "enforce-init.sh" || obsoleteGeneratedCodexHookID(command) == "enforce-init.sh"
	}
	return []installedHookSet{
		{claudeHooksDir(projectRoot), claudeHookContents, paths.New(projectRoot).ClaudeSettingsPath(), claudeAnchor, false, "claude", claudeSettingsContent},
		{codexHooksDir(projectRoot), codexHookContents, filepath.Join(codexDir(projectRoot), "hooks.json"), codexAnchor, false, "codex", codexHooksContent},
		{copilotHooksDir(projectRoot), copilotHookContents, copilotHooksConfigPath(projectRoot), copilotAnchor, true, "copilot", copilotHooksContent},
	}, nil
}

// embeddedAnchor matches the commands of the embedded hook config that name
// script.
func embeddedAnchor(config []byte, script string) (func(string) bool, error) {
	var parsed any
	if err := json.Unmarshal(config, &parsed); err != nil {
		return nil, err
	}
	anchors := map[string]bool{}
	walkJSONStrings(parsed, func(s string) {
		if strings.Contains(s, script) {
			anchors[s] = true
		}
	})
	return func(command string) bool { return anchors[command] }, nil
}

func walkJSONStrings(value any, visit func(string)) {
	switch v := value.(type) {
	case string:
		visit(v)
	case []any:
		for _, item := range v {
			walkJSONStrings(item, visit)
		}
	case map[string]any:
		for _, item := range v {
			walkJSONStrings(item, visit)
		}
	}
}

// installed reports whether the set's hook config registers its enforce-init.sh
// with a command init generates. A config that cannot be read or parsed
// reports false; it is an error, or recorded in report, only when it sits
// beside an asset of ours, since the command runs in every repository and a
// user's own broken settings are not ours to report. A config that is not a
// regular file is recorded as one that cannot be parsed, as a read of it once
// was, so it does not stop the other sets.
func (s installedHookSet) installed(report *HookRefreshReport) (bool, error) {
	data, err := readRegularFile(s.config)
	if os.IsNotExist(err) {
		return false, nil
	}
	if errors.Is(err, errNotRegularFile) {
		if s.ownedAssetPresent() {
			report.MalformedConfigs = append(report.MalformedConfigs, s.config)
		}
		return false, nil
	}
	if err != nil {
		if !s.ownedAssetPresent() {
			return false, nil
		}
		return false, fmt.Errorf("read %s: %w", s.config, err)
	}
	var parsed any
	if err := json.Unmarshal(data, &parsed); err != nil {
		if s.ownedAssetPresent() {
			report.MalformedConfigs = append(report.MalformedConfigs, s.config)
		}
		return false, nil
	}
	found := false
	walkJSONStrings(parsed, func(command string) { found = found || s.isAnchor(command) })
	return found, nil
}

// RefreshInstalledHooks brings the hook scripts of every hook set init
// installed in projectRoot to this binary's version, the bytes and mode a
// fresh init writes (DEV-960). A set counts as installed only when its hook
// config registers enforce-init.sh with a command init generates. Hook
// configs and files other than the managed scripts are not written here (see
// RefreshHookRegistrations), and a
// managed path that is not a regular file, or sits below a linked directory,
// is never written: it is reported unless what it leads to is already this
// binary's script.
func RefreshInstalledHooks(projectRoot string) (HookRefreshReport, error) {
	return refreshInstalledHooks(projectRoot, true)
}

// PlanHookRefresh reports what RefreshInstalledHooks would do, writing
// nothing: Refreshed lists the scripts it would write, Skipped the linked
// ones it would leave out of date and Pending the linked ones its writes
// bring up to date. doctor reports from it, so the two judge each
// script the same way.
func PlanHookRefresh(projectRoot string) (HookRefreshReport, error) {
	return refreshInstalledHooks(projectRoot, false)
}

func refreshInstalledHooks(projectRoot string, write bool) (HookRefreshReport, error) {
	var report HookRefreshReport
	// Linked scripts are judged once every regular script is written, so a
	// link to a copy this run refreshed is not reported. A plan judges them
	// as they will be then, from what it would write (plannedScript).
	type linkedScript struct {
		path string
		want []byte
	}
	var linked []linkedScript
	var planned []plannedScript
	sets, err := projectHookSets(projectRoot)
	if err != nil {
		return report, err
	}
	for _, set := range sets {
		installed, err := set.installed(&report)
		if err != nil {
			return report, err
		}
		if !installed {
			continue
		}
		report.Installed = true
		for _, name := range slices.Sorted(maps.Keys(set.contents)) {
			path := filepath.Join(set.dir, name)
			want := renderEmbeddedAsset(set.contents[name])
			state, info, err := inspectProjectPath(projectRoot, path)
			switch {
			case err != nil:
				return report, fmt.Errorf("inspect %s: %w", path, err)
			case state == projectPathAbsent:
			case state == projectPathForeign:
				linked = append(linked, linkedScript{path, want})
				continue
			default:
				current, err := os.ReadFile(path)
				if err != nil {
					return report, fmt.Errorf("read %s: %w", path, err)
				}
				if scriptCurrent(info, current, want) {
					continue
				}
			}
			if write {
				// Atomic: running sessions execute these scripts.
				if err := writeFileAtomicMode(path, want, 0o755); err != nil {
					return report, fmt.Errorf("write %s: %w", path, err)
				}
			} else {
				planned = append(planned, plannedScript{path, want})
			}
			report.Refreshed = append(report.Refreshed, path)
		}
	}
	for _, script := range linked {
		current := linkedScriptCurrent(script.path, script.want)
		if target, ok := plannedTarget(script.path, planned); ok {
			// It will hold what the plan writes there, executable.
			if bytes.Equal(target.want, script.want) {
				if !current {
					report.Pending = append(report.Pending, script.path)
				}
				continue
			}
			current = false
		}
		if !current {
			report.Skipped = append(report.Skipped, script.path)
		}
	}
	return report, nil
}

// plannedScript is a script a hook refresh plan would write and the bytes it
// would hold.
type plannedScript struct {
	path string
	want []byte
}

// plannedTarget returns the planned script a link at path leads to: the one
// whose directory entry the link reaches. The write replaces that entry, so
// a hard link of it elsewhere keeps the old bytes and is not a match.
func plannedTarget(path string, planned []plannedScript) (plannedScript, bool) {
	link, err := landingOf(path)
	if err != nil {
		return plannedScript{}, false
	}
	for _, script := range planned {
		if target, err := landingOf(script.path); err == nil && link.same(target) {
			return script, true
		}
	}
	return plannedScript{}, false
}

// landing is the directory entry a write through a path lands on: the
// deepest existing directory on the way (a write creates the rest), the
// names below it, and the file there when there is one.
type landing struct {
	anchor os.FileInfo
	rest   []string
	file   os.FileInfo
}

// landingOf follows every link on path, a dangling last one too, to the
// entry a write would land on.
func landingOf(path string) (landing, error) {
follow:
	for range 32 {
		info, err := os.Lstat(path)
		if err == nil && info.Mode()&os.ModeSymlink != 0 {
			if path, err = linkTarget(path); err != nil {
				return landing{}, err
			}
			continue
		}
		var l landing
		if err == nil {
			l.file, _ = os.Stat(path)
		}
		dir, rest := filepath.Dir(path), []string{filepath.Base(path)}
		for {
			if anchor, err := os.Stat(dir); err == nil {
				l.anchor, l.rest = anchor, rest
				return l, nil
			}
			if info, err := os.Lstat(dir); err == nil && info.Mode()&os.ModeSymlink != 0 {
				// A directory link whose target a write would create (a hooks
				// directory linked to another provider's missing one).
				target, err := linkTarget(dir)
				if err != nil {
					return landing{}, err
				}
				path = filepath.Join(append([]string{target}, rest...)...)
				continue follow
			}
			parent := filepath.Dir(dir)
			if parent == dir {
				return landing{}, fmt.Errorf("no directory above %s", path)
			}
			rest = append([]string{filepath.Base(dir)}, rest...)
			dir = parent
		}
	}
	return landing{}, fmt.Errorf("%s: too many links", path)
}

// linkTarget returns where the link at path points, a relative target taken
// from the link's real directory, not its spelling.
func linkTarget(path string) (string, error) {
	target, err := os.Readlink(path)
	if err != nil || filepath.IsAbs(target) {
		return target, err
	}
	dir := filepath.Dir(path)
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	return filepath.Join(dir, target), nil
}

// same reports whether a and b are the same entry: the same directory and
// names below it, or (a case-insensitive file system) another spelling of the
// same existing file in that directory.
func (a landing) same(b landing) bool {
	if !os.SameFile(a.anchor, b.anchor) || len(a.rest) != len(b.rest) {
		return false
	}
	if slices.Equal(a.rest, b.rest) {
		return true
	}
	return a.file != nil && b.file != nil && os.SameFile(a.file, b.file)
}

// errNotRegularFile is readRegularFile's refusal to read a path.
var errNotRegularFile = errors.New("not a regular file")

// readRegularFile reads path, followed through its links, unless it is a
// directory or something a read can block on or that holds no file content
// (a FIFO, socket or device), so doctor never hangs. A file Windows
// marks irregular for a reparse point that is not a link (OneDrive, a
// compressed file) is read as before. A missing file keeps its
// os.IsNotExist error.
func readRegularFile(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.Mode()&(os.ModeDir|os.ModeNamedPipe|os.ModeSocket|os.ModeDevice|os.ModeCharDevice) != 0 {
		return nil, fmt.Errorf("%s is %w", path, errNotRegularFile)
	}
	return os.ReadFile(path)
}
