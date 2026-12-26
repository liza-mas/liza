//go:build !linux

package procscan

// StopSessionProcesses stops nothing: this host has no procfs to tell which
// processes a session started.
func StopSessionProcesses(SessionStopOptions) (SessionStopResult, error) {
	return SessionStopResult{}, ErrSessionStopUnsupported
}

// WatchExit is unavailable without pidfds; callers act after their own Wait.
func WatchExit(int) (<-chan struct{}, error) {
	return nil, ErrSessionStopUnsupported
}

// FindRemovedWorktreeProcesses finds nothing on a host without procfs.
func FindRemovedWorktreeProcesses(string) ([]RemovedWorktreeProcess, error) {
	return nil, nil
}
