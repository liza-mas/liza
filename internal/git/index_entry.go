package git

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/liza-mas/liza/internal/gitenv"
)

// ErrIndexEntryChanged reports an index entry that is not the one the caller
// read any more. The index is left as it is.
var ErrIndexEntryChanged = errors.New("index entry changed")

const (
	// indexLockWait bounds the wait for another git process to release the index.
	indexLockWait = 2 * time.Second
	indexLockPoll = 50 * time.Millisecond
)

// testReplaceIndexHook runs once the entry was verified, before it is replaced.
var testReplaceIndexHook func()

// ReplaceIndexEntry makes the index hold entry at path, or nothing when present
// is false, provided it still holds the version want. The check and the
// replacement happen under git's own index lock: a git command that would stage
// another version in between fails instead of losing it. The working file is
// not read.
func (g *Git) ReplaceIndexEntry(wtPath, path, want string, entry TreeEntry, present bool) (retErr error) {
	index, err := g.execInDir(wtPath, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return err
	}
	unlock, err := lockIndex(index)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, unlock()) }()
	staged, err := g.IndexVersions(wtPath, []string{path})
	if err != nil {
		return err
	}
	if staged[path] != want {
		return fmt.Errorf("%s holds %s, not %s: %w", path, staged[path], want, ErrIndexEntryChanged)
	}
	if testReplaceIndexHook != nil {
		testReplaceIndexHook()
	}
	// git would take the lock itself, so it edits a copy.
	next, err := copyIndex(index)
	if err != nil {
		return fmt.Errorf("copy index: %w", err)
	}
	defer os.Remove(next) // Gone once renamed.
	args := []string{"update-index", "--force-remove", "--", path}
	if present {
		args = []string{"update-index", "--add", "--cacheinfo", entry.Mode, entry.OID, path}
	}
	cmd := gitenv.Command(args...)
	cmd.Dir = wtPath
	cmd.Env = append(cmd.Env, "GIT_INDEX_FILE="+next)
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("replace index entry %s: %w\nOutput: %s", path, err, strings.TrimSpace(string(output)))
	}
	return os.Rename(next, index)
}

// lockIndex takes the lock every git process that writes index takes.
func lockIndex(index string) (unlock func() error, err error) {
	lock := index + ".lock"
	deadline := time.Now().Add(indexLockWait)
	for {
		file, err := os.OpenFile(lock, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err == nil {
			return func() error { return os.Remove(lock) }, file.Close()
		}
		if !errors.Is(err, os.ErrExist) || time.Now().After(deadline) {
			return nil, fmt.Errorf("lock index: %w", err)
		}
		<-time.After(indexLockPoll)
	}
}

func copyIndex(index string) (string, error) {
	info, err := os.Stat(index)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(index)
	if err != nil {
		return "", err
	}
	file, err := os.CreateTemp(filepath.Dir(index), "index.replace-*")
	if err != nil {
		return "", err
	}
	_, err = file.Write(data)
	if err = errors.Join(err, file.Close(), os.Chmod(file.Name(), info.Mode().Perm())); err != nil {
		return "", errors.Join(err, os.Remove(file.Name()))
	}
	return file.Name(), nil
}
