package gitbackup

import (
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

const (
	// dirPlaceholder is replaced in a hook command by the directory that
	// holds the configuration to validate or apply
	dirPlaceholder = "{dir}"

	// invalidMarker ends the message of a commit whose configuration did
	// not pass the validation command of its watch
	invalidMarker = "[validation failed]"
	// legacyInvalidMarker is the marker of commits made before the
	// messages were translated to English
	legacyInvalidMarker = "[validación fallida]"
)

// hookTimeout bounds a validation or apply command
var hookTimeout = 5 * time.Minute

// ValidateHook checks that a hook command can be used: it must name the
// directory it works on. An empty command means "no hook" and is valid.
func ValidateHook(command string) error {
	if strings.TrimSpace(command) == "" {
		return nil
	}
	if !strings.Contains(command, dirPlaceholder) {
		return fmt.Errorf("the command must include %s, which is replaced by the folder of the configuration", dirPlaceholder)
	}
	return nil
}

// errHookNotRun wraps the errors of a hook that could not be started at
// all, as opposed to one that ran and reported a failure
var errHookNotRun = errors.New("could not run the command")

// runHook runs a hook command on a directory and returns what it printed.
// The command is split on spaces and executed directly, without a shell,
// exactly as written: a command that needs privileges must say so itself
// ("sudo -n shorewall check {dir}").
var runHook = func(command, dir string) (string, error) {
	args := strings.Fields(command)
	if len(args) == 0 {
		return "", nil
	}
	for i := range args {
		args[i] = strings.ReplaceAll(args[i], dirPlaceholder, dir)
	}

	res, err := runCommand(runOptions{Timeout: hookTimeout, Combined: true}, args[0], args[1:]...)
	output := ""
	if res.Stdout != nil {
		output = strings.TrimSpace(res.Stdout.String())
	}

	var exitErr *exec.ExitError
	switch {
	case err == nil:
		return output, nil
	case errors.Is(err, errTimedOut):
		// A command that never answered gave no verdict on the configuration
		return output, fmt.Errorf("%w %q: %v", errHookNotRun, args[0], err)
	case errors.As(err, &exitErr):
		// The command ran and rejected the configuration
		return output, fmt.Errorf("%s exited with an error (code %d)", args[0], exitErr.ExitCode())
	default:
		return output, fmt.Errorf("%w %q: %v", errHookNotRun, args[0], err)
	}
}

// lastLines keeps the end of a command output, where the error usually is
func lastLines(output string, n int) string {
	lines := strings.Split(strings.TrimSpace(output), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
