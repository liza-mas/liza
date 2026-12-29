//go:build windows

package toolresultacp

import (
	"os"
	"os/exec"
	"syscall"
)

// configureProcess keeps the default cancellation, which kills the process
// through its handle; subprocess.Start extends it to every descendant.
func configureProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
}

// killProcess also runs after Wait, when the PID may name an unrelated
// process. It must therefore never look processes up by PID.
func killProcess(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return os.ErrProcessDone
	}
	return cmd.Cancel()
}
