package gitbackup

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// readOnlyRestore prepares a restore into a folder the user cannot write,
// like /etc/shorewall for the service user. It returns the preview of the
// older version of rules.conf and the file the apply command records its
// calls in. sudo answers with sudoAnswer, and installHelper exists only
// when helper is true.
func readOnlyRestore(t *testing.T, helper bool, sudoAnswer func(args []string) (string, error)) (*Preview, string) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root can write anywhere")
	}

	e := newEnv(t)
	e.write("rules.conf", "rule 1\n")
	e.b.SyncAll()
	e.write("rules.conf", "rule 2\n")
	e.b.SyncAll()

	apply, applyCalls := writeHook(t, "apply", `echo "Shorewall restarted"`)
	watches := []Watch{{Source: e.source, Dest: "firewall", Apply: apply}}
	preview, err := PreviewRestore(e.repo, watches, mustHistory(t, e)[1])
	if err != nil {
		t.Fatal(err)
	}

	os.Chmod(e.source, 0o555)
	t.Cleanup(func() { os.Chmod(e.source, 0o755) })

	oldHelper, oldSudo := installHelper, sudo
	installHelper = filepath.Join(t.TempDir(), "baky-install")
	if helper {
		os.WriteFile(installHelper, []byte("#!/bin/sh\n"), 0o755)
	}
	sudo = func(stdin []byte, args ...string) (string, error) { return sudoAnswer(args) }
	t.Cleanup(func() { installHelper, sudo = oldHelper, oldSudo })

	return preview, applyCalls
}

func assertUntouched(t *testing.T, p *Preview) {
	t.Helper()
	if got, _ := os.ReadFile(p.LivePath); string(got) != "rule 2\n" {
		t.Errorf("the file must not change, got %q", got)
	}
}

func TestRestoreIsRefusedBeforeApplyWhenTheHelperIsMissing(t *testing.T) {
	preview, applyCalls := readOnlyRestore(t, false, func([]string) (string, error) {
		t.Error("sudo must not run when the helper is missing")
		return "", nil
	})

	_, err := preview.Restore()
	if err == nil || !strings.Contains(err.Error(), "is not installed") {
		t.Fatalf("expected the missing helper to be reported, got %v", err)
	}
	if len(calls(t, applyCalls)) != 0 {
		t.Errorf("apply must not run when the file cannot be written afterwards")
	}
	assertUntouched(t, preview)
}

func TestRestoreIsRefusedBeforeApplyWhenSudoDoesNotAllowTheHelper(t *testing.T) {
	var asked []string
	preview, applyCalls := readOnlyRestore(t, true, func(args []string) (string, error) {
		asked = args
		return "Sorry, user grid may not run sudo", fmt.Errorf("exit status 1")
	})

	_, err := preview.Restore()
	if err == nil || !strings.Contains(err.Error(), "may not run sudo") {
		t.Fatalf("expected the sudo refusal to be reported, got %v", err)
	}
	// Only a question to sudo, never the write itself
	if want := []string{"-n", "-l", installHelper, preview.LivePath}; !slices.Equal(asked, want) {
		t.Errorf("expected sudo %q, got %q", want, asked)
	}
	if len(calls(t, applyCalls)) != 0 {
		t.Errorf("apply must not run when the file cannot be written afterwards")
	}
	assertUntouched(t, preview)
}

func TestRestoreReportsAVersionAppliedButNotWritten(t *testing.T) {
	// sudo allows the helper, but the write itself fails
	preview, applyCalls := readOnlyRestore(t, true, func(args []string) (string, error) {
		if slices.Contains(args, "-l") {
			return "", nil
		}
		return "baky-install: disk full", fmt.Errorf("exit status 1")
	})

	_, err := preview.Restore()
	if !errors.Is(err, ErrAppliedNotInstalled) {
		t.Fatalf("expected ErrAppliedNotInstalled, got %v", err)
	}
	if !strings.Contains(err.Error(), "disk full") || !strings.Contains(err.Error(), "no longer matches") {
		t.Errorf("expected the cause and its consequence, got %v", err)
	}
	if len(calls(t, applyCalls)) != 1 {
		t.Errorf("expected apply to have run, got %v", calls(t, applyCalls))
	}
	assertUntouched(t, preview)
}

func TestExport(t *testing.T) {
	e := newEnv(t)
	e.write("sub/rules.conf", "rule 1\n")
	e.b.SyncAll()
	os.Remove(filepath.Join(e.source, "sub", "rules.conf"))
	e.b.SyncAll()
	history := mustHistory(t, e) // newest first: the deletion, then the version
	dir := t.TempDir()

	path, err := Export(e.repo, history[1], dir)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(dir, history[1].Hash, "firewall", "sub", "rules.conf"); path != want {
		t.Errorf("expected %s, got %s", want, path)
	}
	if got, _ := os.ReadFile(path); string(got) != "rule 1\n" {
		t.Errorf("expected the version of the commit, got %q", got)
	}

	if _, err := Export(e.repo, history[0], dir); err == nil || !strings.Contains(err.Error(), "deleted") {
		t.Errorf("a commit that deleted the file has nothing to export, got %v", err)
	}

	escape := history[1]
	escape.Path = "../outside"
	if _, err := Export(e.repo, escape, dir); err == nil {
		t.Errorf("a path outside the export folder must be refused")
	}
}
