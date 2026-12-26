package procscan

import "errors"

// ErrSessionStopUnsupported reports a host where the commands a session left
// behind cannot be identified, so none is stopped.
var ErrSessionStopUnsupported = errors.New("stopping a session's leftover commands is supported on Linux only")

// SessionProcess names a process without its arguments, which may hold secrets.
type SessionProcess struct {
	PID  int
	Name string
}

// SessionStopOptions selects the commands of one ended agent session.
type SessionStopOptions struct {
	// Generation is the session's registration token, carried by every process
	// that inherited the session's environment.
	Generation string
	// ProjectRoot bounds the selection by working directory.
	ProjectRoot string
	// LiveProviders are the providers this process still runs.
	LiveProviders []int
}

// SessionStopResult separates the commands that were stopped from those that
// belong to the session but still run.
type SessionStopResult struct {
	Stopped   []SessionProcess
	Survivors []SessionProcess
}

// RemovedWorktreeProcess is a process whose working directory was a task
// worktree that no longer exists.
type RemovedWorktreeProcess struct {
	SessionProcess
	TaskID string
	// StartTicks tells two processes that had the same PID apart.
	StartTicks uint64
}
