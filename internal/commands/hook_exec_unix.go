//go:build !windows

package commands

import "golang.org/x/sys/unix"

// hookExecutable reports whether Git would run the hook at path: Git checks
// access(X_OK) for the current user, not whether any execute bit is set.
func hookExecutable(path string) bool {
	return unix.Access(path, unix.X_OK) == nil
}
