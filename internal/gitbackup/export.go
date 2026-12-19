package gitbackup

import (
	"fmt"
	"os"
	"path/filepath"
)

// Export writes the version of a file recorded in a commit to
// dir/<commit hash>/<path in the repository> and returns where it went.
// It is how a version leaves baky when restore is turned off: the file
// is then deployed with the tool that manages the machine.
func Export(repoDir string, commit Commit, dir string) (string, error) {
	if commit.Path == "" || !filepath.IsLocal(commit.Path) {
		return "", fmt.Errorf("the commit records no file that can be exported: %q", commit.Path)
	}
	content, inCommit, err := FileAt(repoDir, commit.Hash, commit.Path)
	if err != nil {
		return "", err
	}
	if !inCommit {
		return "", fmt.Errorf("the commit deleted %s: it holds no version to export", commit.Path)
	}

	target := filepath.Join(dir, commit.Hash, filepath.FromSlash(commit.Path))
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return "", err
	}
	if err := os.WriteFile(target, content, 0o600); err != nil {
		return "", err
	}
	return target, nil
}
