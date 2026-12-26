package embedded

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/liza-mas/liza/internal/termutil"
)

// ConfirmOptions controls yes/no approval prompts in embedded file writers.
type ConfirmOptions struct {
	AutoConfirm bool
}

// ErrPromptUnanswered reports a confirmation prompt whose answer could not be
// read (end of input, for instance): nobody chose, and nothing was written.
var ErrPromptUnanswered = errors.New("failed to read user input")

// Modes of the files and hook scripts init creates, before the umask.
const (
	assetFileMode  os.FileMode = 0o644
	hookScriptMode os.FileMode = 0o755
	ownerExecute   os.FileMode = 0o100
)

// publishFile replaces path whole: content goes to a new file beside it, which
// is then renamed over it, so a write that is cut short leaves the previous
// file. With exact the file gets exactly perm; without it perm less the umask,
// as os.WriteFile creates files.
func publishFile(path string, content []byte, perm os.FileMode, exact bool) (err error) {
	tmp, err := createSibling(path, perm)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(tmp.Name())
		}
	}()
	if err := writeAndClose(tmp, content); err != nil {
		return err
	}
	if exact {
		if err := os.Chmod(tmp.Name(), perm); err != nil {
			return err
		}
	}
	return os.Rename(tmp.Name(), path)
}

// createSibling creates a new file beside path. Unlike os.CreateTemp it takes
// the mode, so the umask applies.
func createSibling(path string, perm os.FileMode) (*os.File, error) {
	for {
		name := filepath.Join(filepath.Dir(path), fmt.Sprintf(".%s.%d", filepath.Base(path), rand.Uint64()))
		file, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
		if !errors.Is(err, fs.ErrExist) {
			return file, err
		}
	}
}

func writeAndClose(file *os.File, content []byte) error {
	_, err := file.Write(content)
	if err == nil {
		err = file.Sync()
	}
	return errors.Join(err, file.Close())
}

// overwriteKeepingBackup replaces path, a file the user may have written, after
// copying it beside itself, and prints where the copy is.
func overwriteKeepingBackup(path string, content []byte, perm os.FileMode, exact bool) error {
	backup, err := backupUserFile(path)
	if err != nil {
		return fmt.Errorf("back up %s: %w", path, err)
	}
	if err := publishFile(path, content, perm, exact); err != nil {
		_ = os.Remove(backup)
		return err
	}
	fmt.Printf("%s: previous file kept as %s\n", path, backup)
	return nil
}

// backupUserFile copies path to the first free name among path.bak,
// path.bak.1, … and returns it. It never replaces an earlier backup, which can
// be the user's only copy. A symlink is copied as a symlink.
func backupUserFile(path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	var create func(backup string) error
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(path)
		if err != nil {
			return "", err
		}
		create = func(backup string) error { return os.Symlink(target, backup) }
	} else {
		content, err := readRegularFile(path)
		if err != nil {
			return "", err
		}
		create = func(backup string) error { return createFile(backup, content, info.Mode().Perm()) }
	}
	backup := path + ".bak"
	for i := 1; ; i++ {
		err := create(backup)
		if !errors.Is(err, fs.ErrExist) {
			return backup, err
		}
		backup = fmt.Sprintf("%s.bak.%d", path, i)
	}
}

// createFile writes a file that must not exist yet, leaving none on failure.
func createFile(path string, content []byte, perm os.FileMode) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	if err := writeAndClose(file, content); err != nil {
		_ = os.Remove(path)
		return err
	}
	return nil
}

// writeTemplate installs a template the user may customize. A file that
// differs is backed up first, and an identical one is left alone. A link is
// replaced by a file of its own, so what it leads to is never written.
func writeTemplate(path string, content []byte) error {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return publishFile(path, content, assetFileMode, false)
	}
	if err != nil {
		return err
	}
	linked := info.Mode()&os.ModeSymlink != 0
	current, err := readRegularFile(path)
	if err == nil && bytes.Equal(current, content) {
		return nil
	}
	if err != nil && !(linked && os.IsNotExist(err)) {
		return err
	}
	if linked {
		return overwriteKeepingBackup(path, content, assetFileMode, false)
	}
	return overwriteKeepingBackup(path, content, info.Mode().Perm(), true)
}

// writeHookScripts installs the hook scripts contents in dir, for every
// provider's init writer. A script that differs from this release's is backed
// up first: an older release's cannot be told from the user's own. Nothing is
// written when checkHookLinks refuses, so callers register the hooks only
// after it returns nil.
func writeHookScripts(projectRoot, dir string, contents map[string][]byte) error {
	if err := checkHookLinks(projectRoot, dir, contents); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("failed to create %s: %w", dir, err)
	}
	for _, name := range slices.Sorted(maps.Keys(contents)) {
		if err := writeHookScript(projectRoot, filepath.Join(dir, name), renderEmbeddedAsset(contents[name])); err != nil {
			return fmt.Errorf("failed to write %s: %w", name, err)
		}
	}
	return nil
}

func writeHookScript(projectRoot, path string, want []byte) error {
	state, info, err := inspectProjectPath(projectRoot, path)
	switch {
	case err != nil:
		return err
	case state == projectPathForeign:
		return nil // leads to this release's script: checkHookLinks
	case state == projectPathAbsent:
		return publishFile(path, want, hookScriptMode, false)
	}
	current, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if scriptCurrent(info, current, want) {
		return nil
	}
	// doctor and refresh-project judge a script without it out of date.
	perm := info.Mode().Perm() | ownerExecute
	if bytes.Equal(current, want) {
		return publishFile(path, want, perm, true)
	}
	return overwriteKeepingBackup(path, want, perm, true)
}

// checkHookLinks refuses a hook script that is a link, or sits below a linked
// directory, unless what it leads to is this release's script. Init never
// writes there, as refresh-project does not: the file can be shared with other
// repositories. Registering it would run something else as our hook.
func checkHookLinks(projectRoot, dir string, contents map[string][]byte) error {
	var stale []string
	for _, name := range slices.Sorted(maps.Keys(contents)) {
		path := filepath.Join(dir, name)
		state, _, err := inspectProjectPath(projectRoot, path)
		if err != nil {
			return fmt.Errorf("inspect %s: %w", path, err)
		}
		if state == projectPathForeign && !linkedScriptCurrent(path, renderEmbeddedAsset(contents[name])) {
			stale = append(stale, path)
		}
	}
	if len(stale) == 0 {
		return nil
	}
	return fmt.Errorf("%s: a link, below a linked directory, or not a regular file, and not this release's hook script; bring what it leads to up to date, or replace the link with a regular copy", strings.Join(stale, ", "))
}

// BackupFile copies src to src.bak using streaming I/O.
func BackupFile(src string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.Create(src + ".bak")
	if err != nil {
		return err
	}
	defer out.Close()

	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	return out.Close()
}

func confirmMergeWithOptions(prompt string, reader *bufio.Reader, opts ConfirmOptions) (bool, error) {
	fmt.Print(prompt)
	if opts.AutoConfirm {
		fmt.Println("yes")
		return true, nil
	}
	response, err := termutil.ReadSingleKey(reader)
	if err != nil {
		return false, fmt.Errorf("%w: %w", ErrPromptUnanswered, err)
	}
	return response == "y", nil
}

func ensureCodexDir(codexDir string) error {
	return ensureProviderDir(codexDir)
}

func ensureProviderDir(dir string) error {
	info, err := os.Lstat(dir)
	if err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			targetInfo, targetErr := os.Stat(dir)
			if targetErr == nil && targetInfo.IsDir() {
				return nil
			}
			if targetErr != nil {
				return fmt.Errorf("%s exists as symlink: %w", dir, targetErr)
			}
			return fmt.Errorf("%s exists as symlink and is not a directory", dir)
		}
		if info.IsDir() {
			return nil
		}
		if info.Mode().IsRegular() && info.Size() == 0 {
			if err := os.Remove(dir); err != nil {
				return err
			}
			return os.MkdirAll(dir, 0755)
		}
		return fmt.Errorf("%s exists and is not a directory", dir)
	}
	if !os.IsNotExist(err) {
		return err
	}
	return os.MkdirAll(dir, 0755)
}
