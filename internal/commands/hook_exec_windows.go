//go:build windows

package commands

// hookExecutable reports whether Git would run the hook at path. Git for
// Windows ignores the file mode, so any hook it finds runs.
func hookExecutable(string) bool {
	return true
}
