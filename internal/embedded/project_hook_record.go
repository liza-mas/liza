package embedded

// The record of installed hooks, and what Git says about a config: how a
// refresh tells a person's change from a file that went back (ADR-0273).

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/filelock"
	"github.com/liza-mas/liza/internal/gitenv"
)

// hookRecord is what init and refresh have installed or left out in one
// working tree. It lives in the working tree's git directory: it is about this
// checkout, and is never committed.
type hookRecord struct {
	// Retired are the allow rules that were retired when the Claude settings
	// were last written: one found in the file again came back with it.
	Retired   []string                      `json:"retired,omitempty"`
	Providers map[string][]hookRegistration `json:"providers"`
}

// hookRecordPath is "" outside a git repository, where nothing is recorded.
func hookRecordPath(projectRoot string) string {
	out, err := gitenv.Output(projectRoot, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return ""
	}
	gitDir := strings.TrimSpace(string(out))
	if gitDir == "" {
		return ""
	}
	return filepath.Join(gitDir, brand.NameLower+"-hook-registrations.json")
}

// readHookRecord returns the record and its bytes. A missing one is empty.
func readHookRecord(path string) (hookRecord, []byte, error) {
	record := hookRecord{Providers: map[string][]hookRegistration{}}
	if path == "" {
		return record, nil, nil
	}
	data, err := readRegularFile(path)
	if os.IsNotExist(err) {
		return record, nil, nil
	}
	if err != nil {
		return record, nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&record); err != nil {
		return record, data, err
	}
	if record.Providers == nil {
		record.Providers = map[string][]hookRegistration{}
	}
	return record, data, nil
}

// recordInstalledHooks records, after init wrote a provider's hook config,
// which release hooks it holds, so that a later refresh can tell one the person
// removed from one that is new. A failure only warns: the hooks are installed.
func recordInstalledHooks(projectRoot, name string) {
	path := hookRecordPath(projectRoot)
	if path == "" {
		return
	}
	err := filelock.New(path).WithLockOperation("record-hooks", func() error {
		record, _, err := readHookRecord(path)
		if err != nil {
			// init has just written the hooks: start the record again.
			record = hookRecord{Providers: map[string][]hookRegistration{}}
		}
		sets, err := projectHookSets(projectRoot)
		if err != nil {
			return err
		}
		for _, set := range sets {
			if set.name != name {
				continue
			}
			data, err := readRegularFile(set.config)
			if err != nil {
				return err
			}
			config, err := decodeJSONObject(data)
			if err != nil {
				return err
			}
			found, err := registrationsIn(config, set)
			if err != nil {
				return err
			}
			release, err := releaseRegistrations(set)
			if err != nil {
				return err
			}
			head := askGit(projectRoot, set.config, map[string]gitAnswer{}).head
			previous := record.Providers[name]
			var next []hookRegistration
			for _, r := range release {
				slot := r.hookRegistration
				slot.Head = head
				if !slices.ContainsFunc(found, func(f *foundHook) bool {
					return f.sameSlot(slot) && reflect.DeepEqual(f.Hook, slot.Hook)
				}) {
					slot.Hook, slot.Head = nil, ""
					if j := slices.IndexFunc(previous, slot.sameSlot); j >= 0 {
						slot.Hook, slot.Kept, slot.Head = previous[j].Hook, previous[j].Kept, previous[j].Head
						slot.Removed = previous[j].Removed
					}
				}
				next = append(next, slot)
			}
			for _, old := range previous {
				if !slices.ContainsFunc(next, old.sameSlot) {
					next = append(next, old)
				}
			}
			record.Providers[name] = next
			if name == "claude" {
				record.Retired = slices.Sorted(slices.Values(retiredAllowRules))
			}
		}
		output, err := json.MarshalIndent(record, "", "  ")
		if err != nil {
			return err
		}
		return writeFileAtomic(path, append(output, '\n'))
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "Warning: could not record the installed %s hooks in %s: %v\n", name, path, err)
	}
}

// writeHookRecord writes record when it differs from recorded, and reports
// that it does. A plan (write false) only reports. Call it after the configs
// are written: a hook recorded and not registered would be taken for a removed
// one.
func writeHookRecord(path string, record hookRecord, recorded []byte, write bool) (bool, error) {
	if path == "" {
		return false, nil
	}
	output, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return false, err
	}
	output = append(output, '\n')
	if bytes.Equal(output, recorded) {
		return false, nil
	}
	if write {
		if err := writeFileAtomic(path, output); err != nil {
			return false, fmt.Errorf("write %s: %w", path, err)
		}
	}
	return true, nil
}

// unbornHead is what Git reports for HEAD before the first commit.
const unbornHead = "(initial)"

// gitAnswer is what Git says about one config.
type gitAnswer struct {
	// head is the commit checked out, unbornHead before the first one.
	head string
	// unmodified: the file is tracked and holds what Git has for it.
	unmodified bool
	err        error
	// root and descends serve holds.
	root     string
	descends map[string]bool
}

// holds reports whether the commit checked out is commit or descends from it.
// Any failure, a commit gone after a rebase included, is a no: the hook is then
// registered rather than lost.
func (g gitAnswer) holds(commit string) bool {
	if commit == "" || commit == g.head {
		return commit != ""
	}
	yes, asked := g.descends[commit]
	if !asked {
		_, err := gitenv.OutputWithTimeout(gitTimeout, g.root, "merge-base", "--is-ancestor", commit, g.head)
		yes = err == nil
		g.descends[commit] = yes
	}
	return yes
}

// gitTimeout bounds the question: a launcher may wait for the refresh.
const gitTimeout = 5 * time.Second

// askGit asks once per run and file, in one command; asked keeps the answers.
func askGit(projectRoot, path string, asked map[string]gitAnswer) gitAnswer {
	if answer, ok := asked[path]; ok {
		return answer
	}
	answer := gitAnswer{root: projectRoot, descends: map[string]bool{}}
	rel, err := filepath.Rel(projectRoot, path)
	var out []byte
	if err == nil {
		// Untracked and ignored files are asked for by name: without an entry
		// the file is tracked and unmodified.
		out, err = gitenv.OutputWithTimeout(gitTimeout, projectRoot, "--no-optional-locks", "status",
			"--porcelain=v2", "--branch", "--untracked-files=all", "--ignored", "--", rel)
	}
	answer.err = err
	if err == nil {
		answer.unmodified = true
		for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			if oid, ok := strings.CutPrefix(line, "# branch.oid "); ok {
				answer.head = oid
			} else if !strings.HasPrefix(line, "#") {
				answer.unmodified = false
			}
		}
	}
	asked[path] = answer
	return answer
}

// editedShape identifies an edit and the release entry it differs from, so
// that either changing is told anew.
func editedShape(edited, release hookRegistration) string {
	data, err := json.Marshal([]any{edited.Matcher, edited.Hook, release.Matcher, release.Hook})
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

// decodeJSONObject keeps numbers as written, so a rewrite does not alter them.
func decodeJSONObject(data []byte) (map[string]any, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var object map[string]any
	if err := decoder.Decode(&object); err != nil {
		return nil, err
	}
	if object == nil {
		return nil, errors.New("not a JSON object")
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, errors.New("data after the JSON object")
	}
	return object, nil
}

// encodeJSONObject leaves <, > and & as they are, so the person's commands
// stay readable.
func encodeJSONObject(object map[string]any, trailingNewline bool) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(object); err != nil {
		return nil, err
	}
	output := buffer.Bytes()
	if !trailingNewline {
		output = bytes.TrimSuffix(output, []byte("\n"))
	}
	return output, nil
}
