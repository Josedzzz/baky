//go:build unix

package gitbackup

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// shortTimeouts makes commands time out quickly for the length of a test
func shortTimeouts(t *testing.T) {
	t.Helper()
	oldGit, oldHook, oldGrace := gitTimeout, hookTimeout, killGrace
	gitTimeout, hookTimeout, killGrace = time.Second, time.Second, 200*time.Millisecond
	t.Cleanup(func() { gitTimeout, hookTimeout, killGrace = oldGit, oldHook, oldGrace })
}

// pidFilePath returns where a test command writes the PID of the child it
// starts in the background, so the test can check on that child
func pidFilePath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "pid")
}

// alive reports whether the process whose PID is in pidFile still runs.
// A process that is still alive is killed, so it does not outlive the test.
func alive(t *testing.T, pidFile string) bool {
	t.Helper()
	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("the command did not record its child: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	// SIGKILL takes a moment to land
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if syscall.Kill(pid, 0) != nil {
			return false
		}
		time.Sleep(50 * time.Millisecond)
	}
	syscall.Kill(pid, syscall.SIGKILL)
	return true
}

func TestRunCommandStopsTheWholeProcessTree(t *testing.T) {
	shortTimeouts(t)
	pidFile := pidFilePath(t)

	// Like "git push" waiting on ssh: the child holds the output open
	start := time.Now()
	_, err := runCommand(runOptions{Timeout: 300 * time.Millisecond}, "sh", "-c", "sleep 30 & echo $! > "+pidFile+"; wait")

	if !errors.Is(err, errTimedOut) {
		t.Errorf("expected a timeout, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Errorf("the command was not stopped in time: %s", elapsed)
	}
	if alive(t, pidFile) {
		t.Errorf("the child of the command survived the timeout")
	}
}

func TestRunCommandStopsWaitingForOutputHeldOutsideTheGroup(t *testing.T) {
	shortTimeouts(t)
	pidFile := pidFilePath(t)

	// "set -m" puts the child in a process group of its own, out of reach
	// of the signals, like a process that cannot be killed
	start := time.Now()
	_, err := runCommand(runOptions{Timeout: 300 * time.Millisecond}, "sh", "-c", "set -m; sleep 30 & echo $! > "+pidFile+"; wait")
	elapsed := time.Since(start)
	alive(t, pidFile) // only to clean it up

	if !errors.Is(err, errTimedOut) {
		t.Errorf("expected a timeout, got %v", err)
	}
	if elapsed > 3*time.Second {
		t.Errorf("runCommand kept waiting for the output: %s", elapsed)
	}
}

func TestRunCommandSucceedsWhenABackgroundChildKeepsTheOutput(t *testing.T) {
	shortTimeouts(t)
	pidFile := pidFilePath(t)

	start := time.Now()
	res, err := runCommand(runOptions{Timeout: 10 * time.Second}, "sh", "-c", "sleep 30 & echo $! > "+pidFile+"; echo done")
	elapsed := time.Since(start)
	alive(t, pidFile) // only to clean it up

	if err != nil {
		t.Fatalf("the command itself succeeded, got %v", err)
	}
	if got := strings.TrimSpace(res.Stdout.String()); got != "done" {
		t.Errorf("expected the output of the command, got %q", got)
	}
	if elapsed > 3*time.Second {
		t.Errorf("runCommand waited for the background child: %s", elapsed)
	}
}

func TestPushThatHangsIsStopped(t *testing.T) {
	shortTimeouts(t)
	e := newEnv(t)
	run(t, e.repo, "remote", "set-url", "origin", "ssh://example.invalid/config.git")
	// An ssh that never answers, like one on a connection that died. The
	// user's own ssh command is kept, so this one is used.
	t.Setenv("GIT_SSH_COMMAND", "sleep 30; :")

	e.write("rules.conf", "rule")
	start := time.Now()
	if commits := e.b.SyncAll(); commits != 1 {
		t.Fatalf("expected the commit to be kept locally, got %d", commits)
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Errorf("the push was not stopped in time: %s", elapsed)
	}
	if !e.logged("Push failed") || !e.logged("timed out") {
		t.Errorf("expected the timeout in the log, got %v", e.logs)
	}
}

func TestPushUsesTheDefaultSSHCommandUnlessOneIsSet(t *testing.T) {
	e := newEnv(t)
	t.Setenv("GIT_SSH_COMMAND", "")
	t.Setenv("GIT_SSH", "")

	want := []string{"GIT_SSH_COMMAND=" + defaultSSHCommand}
	if got := sshEnv(e.repo); len(got) != 1 || got[0] != want[0] {
		t.Errorf("expected %q, got %q", want, got)
	}

	// An ssh command chosen in the repository, such as one with a deploy key
	run(t, e.repo, "config", "core.sshCommand", "ssh -i /home/grid/.ssh/deploy_key")
	if got := sshEnv(e.repo); got != nil {
		t.Errorf("the ssh command of the repository must be kept, got %q", got)
	}
	run(t, e.repo, "config", "--unset", "core.sshCommand")

	t.Setenv("GIT_SSH_COMMAND", "ssh -v")
	if got := sshEnv(e.repo); got != nil {
		t.Errorf("the ssh command of the environment must be kept, got %q", got)
	}
}

func TestFailedPushIsNotRetriedOnEveryChange(t *testing.T) {
	e := newEnv(t)
	run(t, e.repo, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "missing.git"))
	watch := e.b.opts.Watches[0]
	failures := func() int {
		e.mu.Lock()
		defer e.mu.Unlock()
		n := 0
		for _, l := range e.logs {
			if strings.Contains(l, "Push failed") {
				n++
			}
		}
		return n
	}

	e.write("rules.conf", "rule 1")
	e.b.Sync(watch)
	e.write("rules.conf", "rule 2")
	if commits := e.b.Sync(watch); commits != 1 {
		t.Fatalf("a change must still be committed while pushes wait, got %d", commits)
	}
	if n := failures(); n != 1 {
		t.Errorf("expected one push attempt right after a failure, got %d", n)
	}

	// The resync always tries
	e.b.SyncAll()
	if n := failures(); n != 2 {
		t.Errorf("expected the resync to push, got %d attempts", n)
	}

	// Once the delay is over, a change pushes again, and gets through
	run(t, e.repo, "remote", "set-url", "origin", e.remote)
	later := e.b.now().Add(pushRetryDelay + time.Second)
	e.b.now = func() time.Time { return later }
	e.write("rules.conf", "rule 3")
	e.b.Sync(watch)
	if got := e.subjects(e.remote); len(got) != 3 {
		t.Errorf("expected the three commits on the remote, got %v", got)
	}
}

func TestStaleIndexLockIsRemoved(t *testing.T) {
	e := newEnv(t)
	now := e.b.now()

	// A lock that is recent may belong to a git command still running
	if err := os.WriteFile(e.b.indexLock, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	os.Chtimes(e.b.indexLock, now, now)
	e.write("rules.conf", "rule")
	if commits := e.b.SyncAll(); commits != 0 {
		t.Errorf("expected Git to refuse while the lock exists, got %d commits", commits)
	}
	if _, err := os.Stat(e.b.indexLock); err != nil {
		t.Fatalf("a recent lock must be left alone: %v", err)
	}

	// The same lock, left behind long ago
	old := now.Add(-staleLockAge - time.Minute)
	os.Chtimes(e.b.indexLock, old, old)
	if commits := e.b.SyncAll(); commits != 1 {
		t.Fatalf("expected the commit once the stale lock is gone, got %d: %v", commits, e.logs)
	}
	if !e.logged("Removed a stale Git lock") {
		t.Errorf("expected the removal in the log, got %v", e.logs)
	}
}

func TestCheckThatTimesOutDoesNotMarkCommits(t *testing.T) {
	shortTimeouts(t)
	e := newEnv(t)
	check, _ := writeHook(t, "check", "sleep 30")
	e.withHooks(check, "")

	e.write("rules.conf", "rule 1\n")
	if commits := e.b.SyncAll(); commits != 1 {
		t.Fatalf("expected the commit, got %d", commits)
	}
	if mustHistory(t, e)[0].Invalid {
		t.Errorf("a check that never answered says nothing about the configuration")
	}
	if !e.logged("Could not validate") || !e.logged("timed out") {
		t.Errorf("expected the timeout in the log: %v", e.logs)
	}
}
