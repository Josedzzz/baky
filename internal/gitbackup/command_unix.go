//go:build unix

package gitbackup

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"
)

// stopProcessGroup starts the command in a process group of its own and
// makes the end of its context stop the whole group: SIGTERM first, so
// Git can remove its lock files, then SIGKILL after killGrace.
//
// The group ID is the PID of the command. Linux does not reuse a PID while
// a process group still has that ID, so the late SIGKILL cannot reach an
// unrelated process while any member of the group is alive.
func stopProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		pgid := cmd.Process.Pid
		err := syscall.Kill(-pgid, syscall.SIGTERM)
		time.AfterFunc(killGrace, func() { syscall.Kill(-pgid, syscall.SIGKILL) })
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
}
