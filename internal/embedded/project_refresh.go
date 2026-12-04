package embedded

import (
	"bytes"
	"encoding/json"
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

// HookRefreshReport describes what RefreshInstalledHooks did.
type HookRefreshReport struct {
	// Installed reports whether any hook set was found installed by init.
	Installed bool
	// Refreshed lists the hook scripts written: added, or rewritten because
	// their content or mode (not on Windows) differed from this binary's.
	Refreshed []string
	// Skipped lists managed script paths not written because they, or a
	// directory above them in the project, are not regular (a symlink to a
	// user script or to a shared hooks directory, for instance), and what
	// they lead to differs from this binary's script or is missing.
	Skipped []string
	// MalformedConfigs lists hook configs that could not be parsed; their hook
	// set is treated as not installed.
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
		{claudeHooksDir(projectRoot), claudeHookContents, paths.New(projectRoot).ClaudeSettingsPath(), claudeAnchor, false},
		{codexHooksDir(projectRoot), codexHookContents, filepath.Join(codexDir(projectRoot), "hooks.json"), codexAnchor, false},
		{copilotHooksDir(projectRoot), copilotHookContents, copilotHooksConfigPath(projectRoot), copilotAnchor, true},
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
// user's own broken settings are not ours to report.
func (s installedHookSet) installed(report *HookRefreshReport) (bool, error) {
	data, err := os.ReadFile(s.config)
	if os.IsNotExist(err) {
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
// configs and files other than the managed scripts are never written, and a
// managed path that is not a regular file, or sits below a linked directory,
// is never written: it is reported unless what it leads to is already this
// binary's script.
func RefreshInstalledHooks(projectRoot string) (HookRefreshReport, error) {
	var report HookRefreshReport
	// Linked scripts are judged once every regular script is written, so a
	// link to a copy this run refreshed is not reported.
	type linkedScript struct {
		path string
		want []byte
	}
	var linked []linkedScript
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
			// Atomic: running sessions execute these scripts.
			if err := writeFileAtomicMode(path, want, 0o755); err != nil {
				return report, fmt.Errorf("write %s: %w", path, err)
			}
			report.Refreshed = append(report.Refreshed, path)
		}
	}
	for _, script := range linked {
		if !linkedScriptCurrent(script.path, script.want) {
			report.Skipped = append(report.Skipped, script.path)
		}
	}
	return report, nil
}
