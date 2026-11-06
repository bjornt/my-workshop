package sandbox

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
)

// runGit runs a git command in dir and returns its stdout. On failure the
// error carries the command and the captured stderr.
func runGit(dir string, args ...string) (string, error) {
	return runGitIn(dir, nil, args...)
}

// runGitInput runs a git command in dir with input on its standard input and
// returns its stdout.
func runGitInput(dir, input string, args ...string) (string, error) {
	return runGitIn(dir, strings.NewReader(input), args...)
}

func runGitIn(dir string, stdin io.Reader, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Stdin = stdin
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

// runGitTo runs a git command in dir with its standard output written to w.
// On failure the error carries the command and the captured stderr.
func runGitTo(dir string, w io.Writer, args ...string) error {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Stdout = w
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// hasCommit reports whether repo contains the commit sha.
func hasCommit(repo, sha string) bool {
	_, err := runGit(repo, "cat-file", "-e", sha+"^{commit}")
	return err == nil
}

// isAncestor reports whether a is an ancestor of, or equal to, b in repo.
// Git signals "no" with exit status 1; anything else is an error.
func isAncestor(repo, a, b string) (bool, error) {
	cmd := exec.Command("git", "merge-base", "--is-ancestor", a, b)
	cmd.Dir = repo
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			return false, nil
		}
		return false, fmt.Errorf("git merge-base --is-ancestor %s %s: %v: %s", a, b, err, strings.TrimSpace(stderr.String()))
	}
	return true, nil
}

// canonical resolves a path to its absolute, symlink-free form. Paths that
// cannot be resolved (typically nonexistent) are returned in absolute form.
func canonical(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return path
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved
	}
	return abs
}

// OpenProject returns the sandbox Project for the Git repository that contains
// cwd.
func OpenProject(cwd string) (*Project, error) {
	root, err := DataRoot()
	if err != nil {
		return nil, err
	}
	rootCanon := canonical(root)
	cwdCanon := canonical(cwd)
	// The data directory is never a host repository; refuse before running
	// any Git there, since a clone's config and hooks would execute on the
	// host.
	if cwdCanon == rootCanon || strings.HasPrefix(cwdCanon, rootCanon+string(filepath.Separator)) {
		return nil, fmt.Errorf("refusing to run inside a sandbox clone managed by my-workshop: %s", cwdCanon)
	}

	out, err := runGit(cwdCanon, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, errors.New("sandbox commands must be run inside a git repository")
	}
	top := strings.TrimSpace(out)
	if top == "" {
		return nil, errors.New("sandbox commands must be run inside a git repository")
	}
	top = canonical(top)

	s := slug(filepath.Base(top))
	return &Project{
		Repo: top,
		Dir:  filepath.Join(rootCanon, "projects", s+"-"+projectKey(top)),
		slug: s,
	}, nil
}

// resolveCommit resolves ref to a full commit SHA in repo.
func resolveCommit(repo, ref string) (string, error) {
	out, err := runGit(repo, "rev-parse", "--verify", "--quiet", "--end-of-options", ref+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("cannot resolve --from %q to a commit in %s", ref, repo)
	}
	return strings.TrimSpace(out), nil
}

// baseBranchOf returns the host branch, without "refs/heads/", that from
// names (HEAD on a branch, a branch name, or refs/heads/NAME), or "" when
// from names no branch.
func baseBranchOf(repo, from string) string {
	if strings.HasPrefix(from, "-") {
		return ""
	}
	out, err := runGit(repo, "rev-parse", "--symbolic-full-name", from)
	if err != nil {
		return ""
	}
	line := strings.TrimSpace(out)
	if line == "" || strings.Contains(line, "\n") || !strings.HasPrefix(line, "refs/heads/") {
		return ""
	}
	return strings.TrimPrefix(line, "refs/heads/")
}

// cloneInto creates a self-contained clone of repo at commit on a new branch:
// a real .git directory with no hardlinked objects, no remotes, and exactly
// one local branch. These host-side Git calls are allowed only because the
// clone has not been launched yet; after launch, my-workshop never runs Git
// with a sandbox as the repository (see docs/adr/0001-isolated-sandbox-clones.md).
func cloneInto(repo, commit, tree, branch string) error {
	if _, err := runGit("", "clone", "--quiet", "--no-hardlinks", "--no-checkout", "--", repo, tree); err != nil {
		return err
	}
	if _, err := runGit(tree, "checkout", "--quiet", "-b", branch, commit); err != nil {
		return err
	}
	refs, err := runGit(tree, "for-each-ref", "--format=%(refname)", "refs/heads/")
	if err != nil {
		return err
	}
	for _, ref := range strings.Split(strings.TrimSpace(refs), "\n") {
		ref = strings.TrimSpace(ref)
		if ref == "" || ref == "refs/heads/"+branch {
			continue
		}
		if _, err := runGit(tree, "update-ref", "-d", ref); err != nil {
			return err
		}
	}
	_, err = runGit(tree, "remote", "remove", "origin")
	return err
}
