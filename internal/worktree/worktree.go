// Package worktree hides workshop definition files from Git inside a sandbox
// clone: tracked files get the skip-worktree bit, untracked files get an
// anchored line in .git/info/exclude. It shells out to the real git binary
// and reports errors instead of degrading silently.
package worktree

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// git runs a git command and returns its stdout, exit code, and whether the
// git binary was found. If git is missing, ok is false. dir selects the
// directory the command runs in ("" = the process's current directory).
func git(dir string, args ...string) (stdout string, code int, ok bool) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return "", 0, false
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return string(out), exitErr.ExitCode(), true
		}
		return "", 0, false
	}
	return string(out), 0, true
}

// gitPath returns the path to a file inside the git directory, or
// ("", false) when git is unavailable or the path cannot be resolved. The
// result is joined with dir when git prints it relative to dir; with an empty
// dir the relative result is returned as-is (resolved against the process's
// current directory by the caller).
func gitPath(dir, name string) (string, bool) {
	out, code, ok := git(dir, "rev-parse", "--git-path", name)
	if !ok || code != 0 {
		return "", false
	}
	p := strings.TrimSpace(out)
	if p == "" {
		return "", false
	}
	if dir != "" && !filepath.IsAbs(p) {
		p = filepath.Join(dir, p)
	}
	return p, true
}

// excludeLinesFromContent splits exclude file content into lines like Python's
// splitlines() (no trailing empty line after a final newline).
func excludeLinesFromContent(content string) []string {
	if content == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(content, "\n"), "\n")
}

// addExcludeLine appends pattern to the exclude file at exclPath unless an
// identical line is already present.
func addExcludeLine(exclPath, pattern string) error {
	var content string
	if data, err := os.ReadFile(exclPath); err == nil {
		content = string(data)
	}

	for _, line := range excludeLinesFromContent(content) {
		if line == pattern {
			return nil
		}
	}

	if err := os.MkdirAll(filepath.Dir(exclPath), 0o755); err != nil {
		return err
	}

	if content != "" && !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	return os.WriteFile(exclPath, []byte(content+pattern+"\n"), 0o644)
}

// HideIn hides relPath (slash-separated, relative to the top level of
// repoDir) from Git in repoDir: tracked files get skip-worktree, untracked
// files get an anchored line in info/exclude. It is silent and returns the
// first Git or file error.
func HideIn(repoDir, relPath string) error {
	_, code, ok := git(repoDir, "ls-files", "--error-unmatch", "--", relPath)
	if !ok {
		return errors.New("git is not available")
	}
	if code == 0 {
		if _, code, ok := git(repoDir, "update-index", "--skip-worktree", "--", relPath); !ok || code != 0 {
			return fmt.Errorf("git update-index --skip-worktree -- %s: exit status %d", relPath, code)
		}
		return nil
	}
	if code != 1 {
		return fmt.Errorf("git ls-files --error-unmatch -- %s: exit status %d", relPath, code)
	}
	excl, ok := gitPath(repoDir, "info/exclude")
	if !ok {
		return errors.New("cannot resolve .git/info/exclude")
	}
	return addExcludeLine(excl, "/"+relPath)
}
