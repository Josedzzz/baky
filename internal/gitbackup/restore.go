package gitbackup

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/Josedzzz/baky/internal/textdiff"
)

// Preview describes what restoring a file to the version of a commit would do
type Preview struct {
	LivePath string // The watched file the restore would write
	Content  []byte // The version of the file recorded in the commit
	Watch    Watch  // The watch the file belongs to, with its hook commands

	// CheckOutput is what the validation command reported when this
	// commit was made, if the configuration did not pass it
	CheckOutput string

	// InCommit is false when the commit removed the file: there is no
	// version to restore from it.
	InCommit bool
	// LiveExists is false when the watched file does not exist right now
	LiveExists bool
	// Identical is true when the current file already equals that version
	Identical bool

	// Lines goes from the current file to the version of the commit:
	// removed lines would disappear, added lines would come back.
	Lines []textdiff.Line
}

// LivePath returns the watched file that a path of the repository backs up
func LivePath(watches []Watch, repoPath string) (string, bool) {
	path, _, ok := liveFile(watches, repoPath)
	return path, ok
}

// liveFile returns the watched file that a path of the repository backs
// up, and the watch it belongs to
func liveFile(watches []Watch, repoPath string) (string, Watch, bool) {
	repoPath = filepath.ToSlash(filepath.Clean(repoPath))
	for _, w := range watches {
		if rest, ok := strings.CutPrefix(repoPath, w.Dest+"/"); ok {
			return filepath.Join(w.Source, filepath.FromSlash(rest)), w, true
		}
	}
	return "", Watch{}, false
}

// FileAt returns a file as it was recorded in a commit. The second value
// is false when the file does not exist in that commit.
func FileAt(repoDir, hash, path string) ([]byte, bool, error) {
	object := hash + ":" + filepath.ToSlash(path)
	if _, err := git(repoDir, "cat-file", "-e", object); err != nil {
		return nil, false, nil
	}
	out, err := git(repoDir, "show", object)
	if err != nil {
		return nil, false, err
	}
	return []byte(out), true, nil
}

// PreviewRestore compares the watched file with its version in a commit
func PreviewRestore(repoDir string, watches []Watch, commit Commit) (*Preview, error) {
	if commit.Path == "" {
		return nil, fmt.Errorf("the commit records no file")
	}

	livePath, watch, ok := liveFile(watches, commit.Path)
	if !ok {
		return nil, fmt.Errorf("the folder of %s is no longer among the watched folders", commit.Path)
	}

	content, inCommit, err := FileAt(repoDir, commit.Hash, commit.Path)
	if err != nil {
		return nil, err
	}

	preview := &Preview{LivePath: livePath, Content: content, InCommit: inCommit, Watch: watch}
	if commit.Invalid {
		preview.CheckOutput = commitBody(repoDir, commit.Hash)
	}
	if !inCommit {
		return preview, nil
	}

	current, err := os.ReadFile(livePath)
	switch {
	case err == nil:
		preview.LiveExists = true
		preview.Identical = bytes.Equal(current, content)
	case !os.IsNotExist(err):
		return nil, fmt.Errorf("could not read %s: %w", livePath, err)
	}
	if preview.Identical {
		return preview, nil
	}

	preview.Lines, err = diffContent(livePath, content)
	if err != nil {
		return nil, err
	}
	return preview, nil
}

// diffContent returns the changes that turn the file at currentPath into wanted
func diffContent(currentPath string, wanted []byte) ([]textdiff.Line, error) {
	tmp, err := os.CreateTemp("", "baky-diff-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp.Name())

	if _, err := tmp.Write(wanted); err != nil {
		tmp.Close()
		return nil, err
	}
	if err := tmp.Close(); err != nil {
		return nil, err
	}
	return textdiff.Files(currentPath, tmp.Name())
}

// ErrAppliedNotInstalled is returned by Restore when the apply command
// put the version into service but the file could not be written: the
// running configuration no longer matches the one on disk.
var ErrAppliedNotInstalled = errors.New("the version was applied, but the file could not be written")

// Restore writes the version of the preview to the watched file and
// returns what the hook commands printed.
//
// When the watch has hook commands, the restore never touches the live
// configuration before it is known to be good: the configuration is
// staged in a temporary directory with the restored file, validated there
// with the check command and put into service with the apply command.
// Only then is the file installed.
//
// Whether the file can be written is checked first, so that a version is
// not put into service when it cannot be installed afterwards. If writing
// still fails after the apply command ran, the error wraps
// ErrAppliedNotInstalled. Any other failure leaves the watched directory,
// and the service, exactly as they were.
func (p *Preview) Restore() (string, error) {
	if !p.InCommit {
		return "", fmt.Errorf("the commit holds no version of the file")
	}
	if err := checkInstallable(p.LivePath); err != nil {
		return "", err
	}

	var output []string
	if p.Watch.Check != "" || p.Watch.Apply != "" {
		stage, err := p.stage()
		if err != nil {
			return "", err
		}
		defer os.RemoveAll(stage)

		for _, hook := range []struct{ command, failure string }{
			{p.Watch.Check, "the version to restore does not pass validation"},
			{p.Watch.Apply, "could not apply the version to restore"},
		} {
			if hook.command == "" {
				continue
			}
			out, err := runHook(hook.command, stage)
			if out != "" {
				output = append(output, out)
			}
			if err != nil {
				return strings.Join(output, "\n"), fmt.Errorf("%s: %w", hook.failure, err)
			}
		}
	}

	if err := installFile(p.LivePath, p.Content); err != nil {
		if p.Watch.Apply != "" {
			err = fmt.Errorf("%w to %s: %v. The running configuration no longer matches the file, and goes back to it on the next reload or reboot", ErrAppliedNotInstalled, p.LivePath, err)
		}
		return strings.Join(output, "\n"), err
	}
	return strings.Join(output, "\n"), nil
}

// stage copies the watched directory to a temporary one and puts the
// version to restore in place of the current file
func (p *Preview) stage() (string, error) {
	stage, err := os.MkdirTemp("", "baky-stage-*")
	if err != nil {
		return "", err
	}
	// The hook commands usually run as another user (root, through sudo)
	if err := os.Chmod(stage, 0o755); err != nil {
		os.RemoveAll(stage)
		return "", err
	}

	// Nothing is excluded: the tool being validated needs its keys too, and
	// the stage never leaves the machine. Files that cannot be read are
	// left out: the tool falls back to its own copy of them.
	if err := mirror(p.Watch.Source, stage, nil, func(string) {}); err != nil {
		os.RemoveAll(stage)
		return "", fmt.Errorf("could not prepare the validation: %w", err)
	}

	rel, err := filepath.Rel(p.Watch.Source, p.LivePath)
	if err != nil {
		os.RemoveAll(stage)
		return "", err
	}
	target := filepath.Join(stage, rel)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		os.RemoveAll(stage)
		return "", err
	}
	if err := os.WriteFile(target, p.Content, 0o644); err != nil {
		os.RemoveAll(stage)
		return "", err
	}
	return stage, nil
}

// checkInstallable reports why installFile could not write path: the
// folder is not writable and installHelper is missing, or sudo does not
// allow it for path. Nothing is written.
func checkInstallable(path string) error {
	// The nearest folder that exists: installFile creates the rest
	dir := filepath.Dir(path)
	for {
		if _, err := os.Stat(dir); err == nil || filepath.Dir(dir) == dir {
			break
		}
		dir = filepath.Dir(dir)
	}

	tmp, err := os.CreateTemp(dir, ".baky-check-*")
	if err == nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return nil
	}
	if !os.IsPermission(err) {
		return fmt.Errorf("cannot write %s: %w", path, err)
	}

	if _, err := os.Stat(installHelper); err != nil {
		return fmt.Errorf("no permission to write %s, and %s is not installed (see docs/installation.md)", path, installHelper)
	}
	// "sudo -l COMMAND" succeeds only when sudo would run it
	if out, err := sudo(nil, "-n", "-l", installHelper, path); err != nil {
		detail := lastLines(out, 2)
		if detail == "" {
			detail = err.Error()
		}
		return fmt.Errorf("no permission to write %s, and sudo does not allow %s for it: %s", path, installHelper, detail)
	}
	return nil
}

// installHelper is the root-owned script, installed from
// deploy/baky-install, that writes a file the current user may not write.
// It only writes inside the folders listed in /etc/baky/restore-dirs.
var installHelper = "/usr/local/sbin/baky-install"

// installFile replaces the file at path with content in one step, so it
// is never left half written, keeping its permissions. When the current
// user may not write there, the file is installed through sudo with
// installHelper, which keeps its owner too.
func installFile(path string, content []byte) error {
	perm := os.FileMode(0o644)
	info, statErr := os.Stat(path)
	if statErr == nil {
		perm = info.Mode().Perm()
	}

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err == nil {
		if tmp, err := os.CreateTemp(dir, ".baky-tmp-*"); err == nil {
			defer os.Remove(tmp.Name())
			if _, err := tmp.Write(content); err != nil {
				tmp.Close()
				return err
			}
			if err := tmp.Chmod(perm); err != nil {
				tmp.Close()
				return err
			}
			if err := tmp.Close(); err != nil {
				return err
			}
			return os.Rename(tmp.Name(), path)
		} else if !os.IsPermission(err) {
			return err
		}
	} else if !os.IsPermission(err) {
		return err
	}

	// No permission to write there: the helper writes it as root, with the
	// content on its standard input so it never reads a file we choose
	if out, err := sudo(content, "-n", installHelper, path); err != nil {
		return fmt.Errorf("no permission to write %s, and %s through sudo did not allow it: %s", path, installHelper, lastLines(out, 2))
	}
	return nil
}

// sudo runs a command through sudo with stdin as its standard input and
// returns what it printed
var sudo = func(stdin []byte, args ...string) (string, error) {
	cmd := exec.Command("sudo", args...)
	cmd.Stdin = bytes.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}
