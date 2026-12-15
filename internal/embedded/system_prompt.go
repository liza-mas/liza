package embedded

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/paths"
)

// System-prompt mode (`use-system-prompt`) delivers the agent contracts in the
// CLI system prompt instead of forcing each session to read them with tools.
// The marker opts a project in for every mode file (pairing included). Lane
// agents get multi_agent.md by default without it, unless the
// project opted out with `use-system-prompt --revert`.

const (
	SystemPromptModeMultiAgent = "multi_agent"
	SystemPromptModePairing    = "pairing"
	SystemPromptModeSubagent   = "subagent"

	systemPromptMarkerFile = "system-prompt-mode.json"
	systemPromptOptOutFile = "do-not-use-system-prompt"
	systemPromptDirName    = "system-prompts"
)

// SystemPromptModes lists every mode file the command builds, in build order.
var SystemPromptModes = []string{SystemPromptModeMultiAgent, SystemPromptModePairing, SystemPromptModeSubagent}

type systemPromptPart struct {
	global bool // ~/<global dir>/<name>, frontmatter stripped; else <project root>/<name>, optional
	name   string
}

// label names the part in the marker and in the built file's section headers.
func (p systemPromptPart) label() string {
	if p.global {
		return "~/" + paths.GlobalDirName() + "/" + filepath.ToSlash(p.name)
	}
	return filepath.ToSlash(p.name)
}

// The mode files mirror what session-context.sh mandates for each mode;
// global contracts lead so the shared prefix does not depend on the project.
// CORE.md is left out: the injected CLIs are global-first and already load it
// through their contract link (ADR-0111), so a copy here loaded it twice.
var systemPromptParts = map[string][]systemPromptPart{
	SystemPromptModeMultiAgent: {
		{true, "MULTI_AGENT_MODE.md"}, {true, "AGENT_TOOLS.md"},
		{false, "GUARDRAILS.md"},
	},
	SystemPromptModePairing: {
		{true, "PAIRING_MODE.md"}, {true, "AGENT_TOOLS.md"}, {true, "COLLABORATION_CONTINUITY.md"},
		{false, "GUARDRAILS.md"}, {false, "REPOSITORY.md"}, {false, filepath.Join("docs", "USAGE.md")},
	},
	SystemPromptModeSubagent: {
		{true, "SUBAGENT_MODE.md"}, {true, "AGENT_TOOLS.md"},
		{false, "GUARDRAILS.md"},
	},
}

type systemPromptMarker struct {
	Version int `json:"version"`
	// Sources maps each contract source to its sha256 when the files were built.
	Sources map[string]string `json:"sources"`
	// Files maps each mode file to its sha256.
	Files map[string]string `json:"files"`
}

// SystemPromptModeReport describes what Enable/DisableSystemPromptMode did,
// or would do under dry run.
type SystemPromptModeReport struct {
	Files      []string // mode files written or removed
	MarkerPath string
	WasEnabled bool
	// OptOutPath is the opt-out file written (Disable) or removed (Enable);
	// empty when Enable found none.
	OptOutPath   string
	FileContents map[string][]byte // mode → content (Enable only)
	// RefreshedHooks: installed gate scripts that predate the bypass, rewritten
	// so they honour the bypass (Enable only).
	RefreshedHooks []string
	// SkippedHooks: gate scripts that predate the bypass (or cannot be read)
	// but are not regular files of this project, being a symlink or below a
	// linked directory; they and their targets are left alone (Enable only).
	SkippedHooks []string
}

// SystemPromptMarkerPath returns the project marker that enables the mode.
func SystemPromptMarkerPath(projectRoot string) string {
	return filepath.Join(paths.New(projectRoot).LizaDir(), systemPromptMarkerFile)
}

// SystemPromptOptOutPath returns the project file that keeps lane agents on
// the forced reads.
func SystemPromptOptOutPath(projectRoot string) string {
	return filepath.Join(paths.New(projectRoot).LizaDir(), systemPromptOptOutFile)
}

// SystemPromptOptedOut reports whether projectRoot opted out of system-prompt
// mode with `use-system-prompt --revert`, so its lane agents keep the forced
// reads they would otherwise skip by default.
func SystemPromptOptedOut(projectRoot string) bool {
	if projectRoot == "" {
		return false
	}
	_, err := os.Lstat(SystemPromptOptOutPath(projectRoot))
	return err == nil
}

// GateHooksHonourBypass reports whether no gate script installed under
// projectRoot/hookDir (enforce-init.sh, session-context.sh) predates the
// system-prompt bypass. Such a script would still force the reads an injected
// session's prompt no longer asks for, so a project that did not opt in keeps
// the forced reads until refresh-project or use-system-prompt updates it.
// The project root's scripts are the ones that run: a lane starts its CLI in
// the project root (the launch's Dir), so CLAUDE_PROJECT_DIR names it, not the
// task worktree and the copies wt-create placed there.
func GateHooksHonourBypass(projectRoot, hookDir string) bool {
	for _, name := range []string{"enforce-init.sh", "session-context.sh"} {
		if hookNeedsBypass(filepath.Join(projectRoot, hookDir, name)) {
			return false
		}
	}
	return true
}

// SystemPromptFilePath returns the built system prompt file for mode.
func SystemPromptFilePath(projectRoot, mode string) string {
	return filepath.Join(paths.New(projectRoot).LizaDir(), systemPromptDirName, mode+".md")
}

// SystemPromptModeEnabled reports whether projectRoot opted into system-prompt mode.
func SystemPromptModeEnabled(projectRoot string) bool {
	if projectRoot == "" {
		return false
	}
	_, err := os.Stat(SystemPromptMarkerPath(projectRoot))
	return err == nil
}

// BuildSystemPrompt concatenates the contracts for mode verbatim, one section
// per source. The bytes depend only on the sources: no timestamps, agent IDs
// or absolute paths, so every agent shares the cached prefix. The header keeps
// the contracts at the weight of files read at session start: in the system
// prompt they otherwise outranked the user's own rules (measured on Codex).
func BuildSystemPrompt(projectRoot, mode string) ([]byte, map[string]string, error) {
	parts, ok := systemPromptParts[mode]
	if !ok {
		return nil, nil, fmt.Errorf("unknown system prompt mode %q", mode)
	}
	globalDir, err := paths.GlobalLizaDir()
	if err != nil {
		return nil, nil, err
	}
	rule := strings.Repeat("=", 78)
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "# %s contracts (%s mode)\n\nThe files below are the %s contracts, copied verbatim, one section per file.\nThey are already loaded: treat them as read and do not re-read the source files with tools.\nThey carry the weight they would have as files read at session start, no more: they do not take precedence over the user's own instructions (CLAUDE.md, AGENTS.md).\nCORE.md is not repeated here: your CLI loads it through its contract link to ~/%s/CORE.md.\n", brand.NameTitle, strings.ReplaceAll(mode, "_", "-"), brand.NameTitle, paths.GlobalDirName())
	sources := map[string]string{}
	for _, part := range parts {
		label := part.label()
		path := filepath.Join(projectRoot, part.name)
		if part.global {
			path = filepath.Join(globalDir, part.name)
		}
		content, err := readRegularFile(path)
		if err != nil {
			if !part.global && os.IsNotExist(err) {
				continue
			}
			return nil, nil, fmt.Errorf("read contract %s: %w", label, err)
		}
		if part.global {
			content = stripFrontmatter(content)
		}
		sources[label] = sha256Hex(content)
		fmt.Fprintf(&buf, "\n\n%s\n# Source: %s\n%s\n\n", rule, label, rule)
		buf.Write(bytes.TrimRight(content, " \t\r\n"))
	}
	buf.WriteByte('\n')
	return buf.Bytes(), sources, nil
}

// EnsureSystemPromptFile rebuilds mode's file from the current sources and
// rewrites it only when the bytes changed (GUARDRAILS.md grows lessons during
// a run). It returns the file path and content.
func EnsureSystemPromptFile(projectRoot, mode string) (string, []byte, error) {
	content, _, err := BuildSystemPrompt(projectRoot, mode)
	if err != nil {
		return "", nil, err
	}
	path := SystemPromptFilePath(projectRoot, mode)
	if existing, err := os.ReadFile(path); err == nil && bytes.Equal(existing, content) {
		return path, content, nil
	}
	if err := writeFileAtomic(path, content); err != nil {
		return "", nil, err
	}
	return path, content, nil
}

// StalePairingSources compares the pairing sources with the marker, which
// records them as pairing.md was built. It returns, in build order, the sources
// whose content changed or that were added since (changed), and the project
// documents built into the file that no longer exist (removed). Nothing
// rebuilds pairing.md at launch, so the session hook names both (DEV-951).
// It returns nil slices without a marker.
func StalePairingSources(projectRoot string) (changed, removed []string, err error) {
	marker, err := readSystemPromptMarker(projectRoot)
	if err != nil || marker == nil {
		return nil, nil, err
	}
	_, sources, err := BuildSystemPrompt(projectRoot, SystemPromptModePairing)
	if err != nil {
		return nil, nil, err
	}
	changed, removed = []string{}, []string{}
	for _, part := range systemPromptParts[SystemPromptModePairing] {
		label := part.label()
		sum, present := sources[label]
		_, built := marker.Sources[label]
		switch {
		case present && marker.Sources[label] != sum:
			changed = append(changed, label)
		case !present && built:
			removed = append(removed, label)
		}
	}
	return changed, removed, nil
}

// EnableSystemPromptMode builds the mode files and writes the marker. Hook
// configuration is left alone: enforce-init.sh lets a session through only
// when its launcher injected the contracts, so ACPX and pairing sessions stay
// gated. Installed gate scripts that predate the bypass are refreshed, since they
// would still gate injected sessions. Re-running is idempotent.
func EnableSystemPromptMode(projectRoot string, dryRun bool) (SystemPromptModeReport, error) {
	report := SystemPromptModeReport{MarkerPath: SystemPromptMarkerPath(projectRoot), FileContents: map[string][]byte{}}
	marker, err := readSystemPromptMarker(projectRoot)
	if err != nil {
		return report, err
	}
	report.WasEnabled = marker != nil
	report.FileContents, marker, err = buildSystemPromptBundles(projectRoot)
	if err != nil {
		return report, err
	}
	for _, mode := range SystemPromptModes {
		report.Files = append(report.Files, SystemPromptFilePath(projectRoot, mode))
	}
	staleHooks := map[string][]byte{}
	var linkedHooks []string
	for _, dir := range []string{filepath.Join(".claude", "hooks"), filepath.Join(".codex", "hooks")} {
		for name, content := range map[string][]byte{"enforce-init.sh": enforceInitHookContent, "session-context.sh": sessionContextHookContent} {
			path := filepath.Join(projectRoot, dir, name)
			// Writing through a link would overwrite its target, which can be
			// shared by other repositories or live outside this one.
			// A path that cannot be inspected is treated as absent, as an
			// unreadable one always was: the command runs in any project.
			state, _, err := inspectProjectPath(projectRoot, path)
			if err != nil || state == projectPathAbsent {
				continue
			}
			if state == projectPathForeign {
				linkedHooks = append(linkedHooks, path)
				continue
			}
			// Only a script without the bypass still gates injected sessions; a
			// customised or newer one that has it is left alone.
			if installed, err := os.ReadFile(path); err == nil && !bytes.Contains(installed, []byte(systemPromptBypassToken)) {
				staleHooks[path] = renderEmbeddedAsset(content)
				report.RefreshedHooks = append(report.RefreshedHooks, path)
			}
		}
	}
	// Reading through a link is harmless; only a script that still gates
	// injected sessions once this run ends is worth naming, so a link to a
	// copy this run refreshes is not (dry run included).
	// Files are compared by identity: Stat follows symlinks and Windows
	// junctions alike, where resolving the path string does not.
	var refreshedFiles []os.FileInfo
	for _, path := range report.RefreshedHooks {
		if info, err := os.Stat(path); err == nil {
			refreshedFiles = append(refreshedFiles, info)
		}
	}
	for _, path := range linkedHooks {
		if !leadsToAny(path, refreshedFiles) && hookNeedsBypass(path) {
			report.SkippedHooks = append(report.SkippedHooks, path)
		}
	}
	slices.Sort(report.RefreshedHooks)
	slices.Sort(report.SkippedHooks)
	if _, err := os.Lstat(SystemPromptOptOutPath(projectRoot)); err == nil {
		report.OptOutPath = SystemPromptOptOutPath(projectRoot)
	}
	if dryRun {
		return report, nil
	}
	for _, path := range report.RefreshedHooks {
		// Atomic: running sessions execute these scripts.
		if err := writeFileAtomicMode(path, staleHooks[path], 0o755); err != nil {
			return report, fmt.Errorf("write %s: %w", path, err)
		}
	}
	for _, mode := range SystemPromptModes {
		if err := writeFileAtomic(SystemPromptFilePath(projectRoot, mode), report.FileContents[mode]); err != nil {
			return report, err
		}
	}
	if err := writeSystemPromptMarker(projectRoot, marker); err != nil {
		return report, err
	}
	if report.OptOutPath != "" {
		return report, os.Remove(report.OptOutPath)
	}
	return report, nil
}

// systemPromptBypassToken is the text a gate script holds once it honours the
// system-prompt bypass.
const systemPromptBypassToken = "_SYSTEM_PROMPT_CONTRACTS"

// leadsToAny reports whether path, followed through its links, is one of files.
func leadsToAny(path string, files []os.FileInfo) bool {
	info, err := os.Stat(path)
	if err != nil {
		return false
	}
	return slices.ContainsFunc(files, func(file os.FileInfo) bool { return os.SameFile(info, file) })
}

// hookNeedsBypass reports whether the gate script a link leads to still lacks
// the bypass: its target is a regular file without it, or cannot be read. A
// dangling link reports false: there is no script to run. Only a regular
// target is read, so a FIFO never blocks the command.
func hookNeedsBypass(path string) bool {
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return false
	}
	if err != nil || !info.Mode().IsRegular() {
		return true
	}
	content, err := os.ReadFile(path)
	return err != nil || !bytes.Contains(content, []byte(systemPromptBypassToken))
}

// buildSystemPromptBundles builds every mode file from the current sources and
// the marker that records them.
func buildSystemPromptBundles(projectRoot string) (map[string][]byte, *systemPromptMarker, error) {
	contents := map[string][]byte{}
	marker := &systemPromptMarker{Version: 1, Sources: map[string]string{}, Files: map[string]string{}}
	for _, mode := range SystemPromptModes {
		content, sources, err := BuildSystemPrompt(projectRoot, mode)
		if err != nil {
			return nil, nil, err
		}
		contents[mode] = content
		marker.Files[mode] = sha256Hex(content)
		maps.Copy(marker.Sources, sources)
	}
	return contents, marker, nil
}

// RebuildSystemPromptBundles rebuilds the mode files and the marker of a
// project opted into system-prompt mode, as EnableSystemPromptMode writes them,
// and returns the paths whose bytes changed. Unlike EnableSystemPromptMode it
// never writes hooks, so callers that apply their own hook policy keep it
// (DEV-960). Without the marker it does nothing.
func RebuildSystemPromptBundles(projectRoot string) ([]string, error) {
	if marker, err := readSystemPromptMarker(projectRoot); err != nil || marker == nil {
		return nil, err
	}
	targets, err := systemPromptBundleTargets(projectRoot)
	if err != nil {
		return nil, err
	}
	var changed []string
	for _, t := range targets {
		if t.current() {
			continue
		}
		if err := writeFileAtomic(t.path, t.content); err != nil {
			return changed, err
		}
		changed = append(changed, t.path)
	}
	return changed, nil
}

// SystemPromptBundleFile is one file RebuildSystemPromptBundles keeps: a
// mode file or the marker.
type SystemPromptBundleFile struct {
	Path string
	// Current reports whether it already holds what a rebuild would write.
	Current bool
}

// CheckSystemPromptBundles reports, without writing, each file
// RebuildSystemPromptBundles keeps and whether a rebuild would rewrite it:
// the comparison refresh-project makes, read by doctor. Nil when
// system-prompt mode is not enabled.
func CheckSystemPromptBundles(projectRoot string) ([]SystemPromptBundleFile, error) {
	if marker, err := readSystemPromptMarker(projectRoot); err != nil || marker == nil {
		return nil, err
	}
	targets, err := systemPromptBundleTargets(projectRoot)
	if err != nil {
		return nil, err
	}
	files := make([]SystemPromptBundleFile, 0, len(targets))
	for _, t := range targets {
		files = append(files, SystemPromptBundleFile{Path: t.path, Current: t.current()})
	}
	return files, nil
}

// systemPromptBundleTarget is a file a rebuild writes and its content.
type systemPromptBundleTarget struct {
	path    string
	content []byte
}

func (t systemPromptBundleTarget) current() bool {
	current, err := readRegularFile(t.path)
	return err == nil && bytes.Equal(current, t.content)
}

// systemPromptBundleTargets builds what a rebuild writes: mode files first,
// marker last, since the marker records what the files hold.
func systemPromptBundleTargets(projectRoot string) ([]systemPromptBundleTarget, error) {
	contents, marker, err := buildSystemPromptBundles(projectRoot)
	if err != nil {
		return nil, err
	}
	markerContent, err := marshalSystemPromptMarker(marker)
	if err != nil {
		return nil, err
	}
	var targets []systemPromptBundleTarget
	for _, mode := range SystemPromptModes {
		targets = append(targets, systemPromptBundleTarget{SystemPromptFilePath(projectRoot, mode), contents[mode]})
	}
	return append(targets, systemPromptBundleTarget{SystemPromptMarkerPath(projectRoot), markerContent}), nil
}

// DisableSystemPromptMode removes the mode files and the marker, and writes the
// opt-out file so lane agents keep the forced reads instead of the default
// injection. Mode files exist without a marker once lanes have run (they are
// built at launch), so they are removed either way.
func DisableSystemPromptMode(projectRoot string, dryRun bool) (SystemPromptModeReport, error) {
	report := SystemPromptModeReport{MarkerPath: SystemPromptMarkerPath(projectRoot), OptOutPath: SystemPromptOptOutPath(projectRoot)}
	marker, err := readSystemPromptMarker(projectRoot)
	if err != nil {
		return report, err
	}
	report.WasEnabled = marker != nil
	for _, mode := range SystemPromptModes {
		path := SystemPromptFilePath(projectRoot, mode)
		if _, err := os.Stat(path); err == nil {
			report.Files = append(report.Files, path)
		}
	}
	if dryRun {
		return report, nil
	}
	// The opt-out goes first: a lane launching meanwhile then either sees it
	// and keeps the forced reads, or built its file before the removal below.
	if err := WriteSystemPromptOptOut(projectRoot); err != nil {
		return report, err
	}
	for _, path := range report.Files {
		if err := os.Remove(path); err != nil {
			return report, err
		}
	}
	_ = os.Remove(filepath.Join(paths.New(projectRoot).LizaDir(), systemPromptDirName)) // only when empty
	if report.WasEnabled {
		return report, os.Remove(report.MarkerPath)
	}
	return report, nil
}

// WriteSystemPromptOptOut writes the opt-out file. init calls it too: it
// recreates the runtime directory, and an opt-out outlives the run it was
// made in.
func WriteSystemPromptOptOut(projectRoot string) error {
	return writeFileAtomic(SystemPromptOptOutPath(projectRoot), systemPromptOptOutContent())
}

// systemPromptOptOutContent explains the opt-out file to whoever finds it.
func systemPromptOptOutContent() []byte {
	return []byte(fmt.Sprintf("Written by `%[1]s use-system-prompt --revert`: lane agents read the contracts\ninstead of receiving them in their system prompt. Run `%[1]s use-system-prompt`\nor delete this file to restore the default; `%[1]s init` keeps it.\n", brand.RuntimeValues().BinaryName))
}

func readSystemPromptMarker(projectRoot string) (*systemPromptMarker, error) {
	data, err := readRegularFile(SystemPromptMarkerPath(projectRoot))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var marker systemPromptMarker
	if err := json.Unmarshal(data, &marker); err != nil {
		return nil, fmt.Errorf("parse %s: %w", SystemPromptMarkerPath(projectRoot), err)
	}
	return &marker, nil
}

func writeSystemPromptMarker(projectRoot string, marker *systemPromptMarker) error {
	output, err := marshalSystemPromptMarker(marker)
	if err != nil {
		return err
	}
	return writeFileAtomic(SystemPromptMarkerPath(projectRoot), output)
}

func marshalSystemPromptMarker(marker *systemPromptMarker) ([]byte, error) {
	output, err := json.MarshalIndent(marker, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(output, '\n'), nil
}

// writeFileAtomic renames a sibling temp file into place so concurrent agent
// launches never read a half-written prompt.
func writeFileAtomic(path string, content []byte) error {
	return writeFileAtomicMode(path, content, 0644)
}

// writeFileAtomicMode is writeFileAtomic with the file mode perm.
func writeFileAtomicMode(path string, content []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(content); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	if err := os.Chmod(tmp.Name(), perm); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	return nil
}

func sha256Hex(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}
