//go:build windows

package atomicfile

import (
	"errors"
	"os"
	"syscall"
	"time"
)

// renameFile is a variable so a test can release the reader that blocks it.
var renameFile = os.Rename

const (
	replaceRetryBudget   = time.Second
	replaceRetryInterval = 5 * time.Millisecond

	errAccessDenied     = syscall.Errno(5)
	errSharingViolation = syscall.Errno(32)
)

// replace renames tmpPath over dst, retrying while a reader holds either file
// open: Windows refuses the rename then, where POSIX does not. It reports a
// held dst as ERROR_ACCESS_DENIED, like a real permission failure, which
// therefore spends the budget before it surfaces. internal/db/publish_state_windows.go
// records the measurements behind both codes and the budget.
//
// Retrying is safe: tmpPath is unique per call, so every attempt publishes the
// same bytes.
func replace(tmpPath, dst string) error {
	deadline := time.Now().Add(replaceRetryBudget)
	for {
		err := renameFile(tmpPath, dst)
		if err == nil || !errors.Is(err, errAccessDenied) && !errors.Is(err, errSharingViolation) || !time.Now().Before(deadline) {
			return err
		}
		time.Sleep(replaceRetryInterval)
	}
}
