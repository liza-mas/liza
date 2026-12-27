//go:build !windows

package atomicfile

import "os"

// replace renames tmpPath over dst. A POSIX rename succeeds over a file other
// processes hold open; the Windows build carries the retry its rules require.
func replace(tmpPath, dst string) error {
	return os.Rename(tmpPath, dst)
}
