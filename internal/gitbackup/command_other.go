//go:build !unix

package gitbackup

import "os/exec"

// stopProcessGroup has no process groups to use on this platform: the
// command is killed alone, and runCommand still stops waiting in time
func stopProcessGroup(cmd *exec.Cmd) {}
