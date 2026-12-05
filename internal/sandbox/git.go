package sandbox

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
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

// runGitWithObjects runs a git command in dir with objects added as an
// extra, read-only object directory (GIT_ALTERNATE_OBJECT_DIRECTORIES).
// Host Git can then read commits that only the escrow holds, with the
// host repository's configuration; nothing is written to either side.
func runGitWithObjects(dir, objects string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_ALTERNATE_OBJECT_DIRECTORIES="+objects)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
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

// CurrentBranch returns the branch repo has checked out, or "" on a detached
// HEAD or when Git cannot answer.
func CurrentBranch(repo string) string {
	out, err := runGit(repo, "symbolic-ref", "-q", "--short", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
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

// baseRefOf returns the host ref, without "refs/heads/" or "refs/remotes/",
// that from names (HEAD on a branch, a branch name, refs/heads/NAME, a
// remote-tracking ref such as origin/main, or refs/remotes/ORIGIN/BRANCH), or
// "" when from names neither a branch nor a remote-tracking ref.
func baseRefOf(repo, from string) string {
	if strings.HasPrefix(from, "-") {
		return ""
	}
	out, err := runGit(repo, "rev-parse", "--symbolic-full-name", from)
	if err != nil {
		return ""
	}
	line := strings.TrimSpace(out)
	if line == "" || strings.Contains(line, "\n") {
		return ""
	}
	for _, prefix := range []string{"refs/heads/", "refs/remotes/"} {
		if strings.HasPrefix(line, prefix) {
			return strings.TrimPrefix(line, prefix)
		}
	}
	return ""
}

// classifyRef resolves arg to a display name and a full host ref. The full
// refs/heads/ and refs/remotes/ forms are used as given; anything else is
// tried as a local branch first and then as a remote-tracking ref, matching
// Git's ref lookup precedence. A ref that fails the format check or does not
// resolve to a commit is rejected with a message naming the ref as displayed.
func classifyRef(repo, arg string) (display, full string, err error) {
	fail := func() (string, string, error) {
		return "", "", fmt.Errorf("no branch or remote-tracking ref named %q in %s", display, repo)
	}
	if strings.HasPrefix(arg, "refs/heads/") || strings.HasPrefix(arg, "refs/remotes/") {
		full = arg
		display = strings.TrimPrefix(strings.TrimPrefix(arg, "refs/heads/"), "refs/remotes/")
		if _, err := runGit(repo, "check-ref-format", full); err != nil {
			return fail()
		}
		if _, err := runGit(repo, "rev-parse", "--verify", "--quiet", "--end-of-options", full+"^{commit}"); err != nil {
			return fail()
		}
		return display, full, nil
	}
	display = arg
	for _, prefix := range []string{"refs/heads/", "refs/remotes/"} {
		candidate := prefix + arg
		if _, err := runGit(repo, "check-ref-format", candidate); err != nil {
			continue
		}
		if _, err := runGit(repo, "rev-parse", "--verify", "--quiet", "--end-of-options", candidate+"^{commit}"); err == nil {
			return display, candidate, nil
		}
	}
	return fail()
}

// upstreamBehind reports the configured upstream of a host branch and how
// many commits the branch is behind it. ok is false when the branch has no
// upstream, is not behind, or either Git query fails, so callers can treat a
// warning as optional.
func upstreamBehind(repo, branch string) (upstream string, count int, ok bool) {
	out, err := runGit(repo, "rev-parse", "--abbrev-ref", branch+"@{upstream}")
	if err != nil {
		return "", 0, false
	}
	upstream = strings.TrimSpace(out)
	out, err = runGit(repo, "rev-list", "--count", branch+".."+upstream)
	if err != nil {
		return "", 0, false
	}
	count, err = strconv.Atoi(strings.TrimSpace(out))
	if err != nil || count == 0 {
		return "", 0, false
	}
	return upstream, count, true
}

// copyGitIdentity copies the source repository's effective Git identity into
// the destination's local config. Keys not set for the source stay unset.
func copyGitIdentity(from, to string) error {
	for _, key := range []string{"user.name", "user.email"} {
		value, err := runGit(from, "config", "--get", key)
		if err != nil {
			continue
		}
		value = strings.TrimSuffix(value, "\n")
		if _, err := runGit(to, "config", "--local", key, value); err != nil {
			return err
		}
	}
	return nil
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
	if err := copyGitIdentity(repo, tree); err != nil {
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
