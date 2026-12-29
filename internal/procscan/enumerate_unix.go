//go:build !windows

package procscan

// enumerateAgentImagePIDs reports that this host offers no substitute for
// procfs.
//
// On Linux, reaching here means the scan already failed to read procfs. macOS has
// no procfs, and only its command-line lookup is implemented (cmdline_darwin.go),
// not a scan. The Windows build carries the real implementation.
func enumerateAgentImagePIDs() ([]int, error) {
	return nil, ErrProcessScanUnavailable
}
