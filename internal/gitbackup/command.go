package gitbackup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"time"
)

// killGrace is how long a command that ran out of time gets to exit after
// it is asked to stop, before everything it started is killed. It is
// also how long its output is waited for once it has exited.
var killGrace = 5 * time.Second

// errTimedOut is returned when a command does not finish in time
var errTimedOut = errors.New("timed out")

// runResult is what a command printed. Stdout and Stderr are the same
// buffer when the output was combined.
type runResult struct {
	Stdout, Stderr *bytes.Buffer
}

// runOptions configures runCommand
type runOptions struct {
	Timeout  time.Duration
	Env      []string // the whole environment; nil inherits it
	Stdin    []byte
	Combined bool // stdout and stderr go to the same buffer
}

// runCommand runs a command and waits until it exits, but never longer
// than the timeout, whatever the command does.
//
// exec.CommandContext alone does not guarantee that: it kills only the
// direct child, and Wait then blocks until every process that inherited
// the output pipes has exited. "git push" starts ssh, which on a dead
// connection can wait forever. So:
//
//   - the command runs in its own process group, which is asked to stop
//     with SIGTERM when the time is up, and killed with SIGKILL after
//     killGrace;
//   - the output pipes are closed killGrace after that, even if a process
//     outside the group still holds them;
//   - a command that cannot be killed at all, such as sudo, which runs as
//     root, is left behind once it had a further killGrace to exit.
//
// When the command timed out, the error wraps errTimedOut and the output
// is not returned: the process may still be writing it.
func runCommand(opts runOptions, name string, args ...string) (runResult, error) {
	ctx, cancel := context.WithTimeout(context.Background(), opts.Timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = opts.Env
	if opts.Stdin != nil {
		cmd.Stdin = bytes.NewReader(opts.Stdin)
	}
	stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
	if opts.Combined {
		stderr = stdout
	}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.WaitDelay = killGrace
	stopProcessGroup(cmd)

	if err := cmd.Start(); err != nil {
		return runResult{}, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	var err error
	select {
	case err = <-done:
	case <-ctx.Done():
		// The command is being stopped: give it time to go
		select {
		case err = <-done:
		case <-time.After(3 * killGrace):
			return runResult{}, fmt.Errorf("%w after %s, and it could not be stopped: it may still be running", errTimedOut, opts.Timeout)
		}
	}

	if ctx.Err() == context.DeadlineExceeded {
		return runResult{}, fmt.Errorf("%w after %s", errTimedOut, opts.Timeout)
	}
	// The command succeeded, but something it started in the background
	// kept its output open: that is not a failure of the command
	if errors.Is(err, exec.ErrWaitDelay) {
		err = nil
	}
	return runResult{Stdout: stdout, Stderr: stderr}, err
}
