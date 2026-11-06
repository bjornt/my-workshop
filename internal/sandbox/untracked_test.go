package sandbox

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bjornt/my-workshop/internal/testsupport/gitenv"
)

// writeFile writes a file below dir, creating parent directories.
func writeFile(t *testing.T, dir, rel, content string, perm os.FileMode) {
	t.Helper()
	target := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(target), err)
	}
	if err := os.WriteFile(target, []byte(content), perm); err != nil {
		t.Fatalf("write %s: %v", target, err)
	}
}

// fileDigest is the sha256 of a file, used to prove that a `.git/index` on
// either side of a transfer did not change.
func fileDigest(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// objectsSnapshot records a repository's object store as `git count-objects
// -v` reports it.
func objectsSnapshot(t *testing.T, repo string) string {
	t.Helper()
	return gitenv.RunGit(t, repo, "count-objects", "-v")
}

// refsSnapshot records a repository's refs, HEAD, and index as one string.
func refsSnapshot(t *testing.T, repo string) string {
	t.Helper()
	return gitenv.RunGit(t, repo, "rev-parse", "HEAD") +
		gitenv.RunGit(t, repo, "for-each-ref") +
		gitenv.RunGit(t, repo, "ls-files", "-s")
}

// readFile returns a file's content as a string.
func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

// appendLine appends one line to a file, creating it when it is missing.
func appendLine(t *testing.T, path, line string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatalf("append %s: %v", path, err)
	}
	if _, err := fmt.Fprintln(f, line); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

// objFmt returns the host repository's object format.
func objFmt(t *testing.T) string {
	t.Helper()
	return strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "--show-object-format"))
}

// craftedUntrackedBundle builds an untracked-file bundle in a scratch bare
// repository from `git mktree` input lines, committing the resulting tree
// under refs/heads/untracked. mktree accepts names that normal tooling
// refuses, so tests can craft trees with `..` and `.git` entries. It returns
// the scratch directory and the bundle path.
func craftedUntrackedBundle(t *testing.T, p *Project, treeLines string) (string, string) {
	t.Helper()
	tmp, err := p.scratchDir("crafted-")
	if err != nil {
		t.Fatalf("scratchDir: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(tmp) })
	s := filepath.Join(tmp, "craft.git")
	gitenv.RunGit(t, tmp, "init", "--quiet", "--bare", "--object-format="+objFmt(t), s)
	blob := strings.TrimSpace(gitStdin(t, tmp, "crafted content\n", "--git-dir="+s, "hash-object", "-w", "--stdin"))
	sub := strings.TrimSpace(gitStdin(t, tmp, fmt.Sprintf("100644 blob %s\tentry.txt\n", blob), "--git-dir="+s, "mktree"))
	root := strings.TrimSpace(gitStdin(t, tmp, fmt.Sprintf(treeLines, sub), "--git-dir="+s, "mktree"))
	commit := strings.TrimSpace(gitStdin(t, tmp, "", "--git-dir="+s, "-c", "user.name=t", "-c", "user.email=t@t", "commit-tree", root))
	gitenv.RunGit(t, tmp, "--git-dir="+s, "update-ref", "refs/heads/untracked", commit)
	bundlePath := filepath.Join(tmp, "untracked.bundle")
	gitenv.RunGit(t, tmp, "--git-dir="+s, "bundle", "create", bundlePath, "refs/heads/untracked")
	return tmp, bundlePath
}

func TestPushUntrackedCopiesSelectedFiles(t *testing.T) {
	p, fake, tree := fetchProject(t)
	writeFile(t, ".", "epics/e/SPEC.md", "spec\n", 0o644)
	writeFile(t, ".", "epics/e/run.sh", "#!/bin/sh\n", 0o755)
	writeFile(t, ".", "other.md", "other\n", 0o644)

	cloneRefs := refsSnapshot(t, tree)
	cloneIndex := fileDigest(t, filepath.Join(tree, ".git", "index"))
	hostBefore := hostRefs(t)
	hostIndex := fileDigest(t, filepath.Join(".git", "index"))
	hostObjects := objectsSnapshot(t, ".")

	log, logs := capture()
	if err := p.PushUntracked("one", UntrackedOptions{Paths: []string{"epics"}}, fake, log); err != nil {
		t.Fatalf("PushUntracked: %v", err)
	}

	if got := readFile(t, filepath.Join(tree, "epics/e/SPEC.md")); got != "spec\n" {
		t.Fatalf("clone SPEC.md = %q, want %q", got, "spec\n")
	}
	if got := readFile(t, filepath.Join(tree, "epics/e/run.sh")); got != "#!/bin/sh\n" {
		t.Fatalf("clone run.sh = %q, want %q", got, "#!/bin/sh\n")
	}
	fi, err := os.Lstat(filepath.Join(tree, "epics/e/run.sh"))
	if err != nil || fi.Mode()&0o111 == 0 {
		t.Fatalf("clone run.sh should be executable: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(tree, "other.md")); !os.IsNotExist(err) {
		t.Fatal("other.md should not have been pushed")
	}
	status := gitenv.RunGit(t, tree, "status", "--porcelain")
	if !strings.Contains(status, "?? epics/") {
		t.Fatalf("clone status should list ?? epics/, got %q", status)
	}
	if got := refsSnapshot(t, tree); got != cloneRefs {
		t.Fatalf("clone refs changed:\nbefore:\n%s\nafter:\n%s", cloneRefs, got)
	}
	if got := fileDigest(t, filepath.Join(tree, ".git", "index")); got != cloneIndex {
		t.Fatal("the clone's index changed during the push")
	}
	if got := hostRefs(t); got != hostBefore {
		t.Fatalf("host changed:\nbefore:\n%s\nafter:\n%s", hostBefore, got)
	}
	if got := fileDigest(t, filepath.Join(".git", "index")); got != hostIndex {
		t.Fatal("the host index changed during the push")
	}
	if got := objectsSnapshot(t, "."); got != hostObjects {
		t.Fatalf("the host object store changed during the push:\n%s\n%s", hostObjects, got)
	}
	if logLine(*logs, "epics/e/SPEC.md: new") == "" {
		t.Fatalf("log should report epics/e/SPEC.md: new, got %v", *logs)
	}
	assertTmpEmpty(t, p)
}

func TestFetchUntrackedCopiesSelectedFiles(t *testing.T) {
	p, fake, tree := fetchProject(t)
	writeFile(t, tree, "epics/e/NOTES.md", "notes\n", 0o644)
	writeFile(t, tree, "scratch.txt", "scratch\n", 0o644)

	cloneRefs := refsSnapshot(t, tree)
	cloneIndex := fileDigest(t, filepath.Join(tree, ".git", "index"))
	hostRefs := refsSnapshot(t, ".")
	hostIndex := fileDigest(t, filepath.Join(".git", "index"))
	hostObjects := objectsSnapshot(t, ".")

	log, logs := capture()
	if err := p.FetchUntracked("one", UntrackedOptions{Paths: []string{"epics"}}, fake, log); err != nil {
		t.Fatalf("FetchUntracked: %v", err)
	}

	if got := readFile(t, filepath.Join(".", "epics/e/NOTES.md")); got != "notes\n" {
		t.Fatalf("host NOTES.md = %q, want %q", got, "notes\n")
	}
	if _, err := os.Lstat(filepath.Join(".", "scratch.txt")); !os.IsNotExist(err) {
		t.Fatal("scratch.txt should not have been fetched")
	}
	status := gitenv.RunGit(t, ".", "status", "--porcelain")
	if !strings.Contains(status, "?? epics/") {
		t.Fatalf("host status should list ?? epics/, got %q", status)
	}
	if got := refsSnapshot(t, "."); got != hostRefs {
		t.Fatalf("host refs changed:\nbefore:\n%s\nafter:\n%s", hostRefs, got)
	}
	if got := fileDigest(t, filepath.Join(".git", "index")); got != hostIndex {
		t.Fatal("the host index changed during the fetch")
	}
	if got := objectsSnapshot(t, "."); got != hostObjects {
		t.Fatalf("the host object store changed during the fetch:\n%s\n%s", hostObjects, got)
	}
	if got := refsSnapshot(t, tree); got != cloneRefs {
		t.Fatalf("clone refs changed:\nbefore:\n%s\nafter:\n%s", cloneRefs, got)
	}
	if got := fileDigest(t, filepath.Join(tree, ".git", "index")); got != cloneIndex {
		t.Fatal("the clone's index changed during the fetch")
	}
	if logLine(*logs, "Fetched untracked files from sandbox one into") == "" {
		t.Fatalf("log should contain the fetch header, got %v", *logs)
	}
	if logLine(*logs, "epics/e/NOTES.md: new") == "" {
		t.Fatalf("log should report epics/e/NOTES.md: new, got %v", *logs)
	}
	assertTmpEmpty(t, p)
}

func TestUntrackedDefaultSelection(t *testing.T) {
	p, fake, tree := fetchProject(t)
	writeFile(t, tree, "a.md", "a\n", 0o644)
	writeFile(t, tree, "b/c.md", "c\n", 0o644)
	writeFile(t, tree, "x.log", "log\n", 0o644)
	appendLine(t, filepath.Join(tree, ".git", "info", "exclude"), "*.log")
	writeFile(t, tree, "nested/inside.txt", "inside\n", 0o644)
	agent(t, tree, "init", "-q", "nested")
	hostDef := readFile(t, filepath.Join(".", "workshop.yaml"))

	log, _ := capture()
	if err := p.FetchUntracked("one", UntrackedOptions{}, fake, log); err != nil {
		t.Fatalf("FetchUntracked: %v", err)
	}

	if got := readFile(t, filepath.Join(".", "a.md")); got != "a\n" {
		t.Fatalf("host a.md = %q", got)
	}
	if got := readFile(t, filepath.Join(".", "b/c.md")); got != "c\n" {
		t.Fatalf("host b/c.md = %q", got)
	}
	for _, absent := range []string{"x.log", "nested/inside.txt", ".workshop.lock"} {
		if _, err := os.Lstat(filepath.Join(".", filepath.FromSlash(absent))); !os.IsNotExist(err) {
			t.Fatalf("%s should not have been fetched", absent)
		}
	}
	if got := readFile(t, filepath.Join(".", "workshop.yaml")); got != hostDef {
		t.Fatal("the host workshop.yaml changed")
	}
	assertTmpEmpty(t, p)
}

func TestFetchUntrackedOverwriteRules(t *testing.T) {
	p, fake, tree := fetchProject(t)
	writeFile(t, ".", "notes.md", "old\n", 0o644)
	writeFile(t, tree, "notes.md", "new\n", 0o644)
	writeFile(t, tree, "fresh.md", "fresh\n", 0o644)

	log, _ := capture()
	err := p.FetchUntracked("one", UntrackedOptions{}, fake, log)
	if err == nil {
		t.Fatal("fetch without force should refuse")
	}
	for _, want := range []string{"notes.md: exists with different content", "Nothing was written to", "Re-run with --force"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error should contain %q, got %v", want, err)
		}
	}
	if got := readFile(t, filepath.Join(".", "notes.md")); got != "old\n" {
		t.Fatalf("host notes.md = %q, want old", got)
	}
	if _, err := os.Lstat(filepath.Join(".", "fresh.md")); !os.IsNotExist(err) {
		t.Fatal("fresh.md should not have been written (all or nothing)")
	}

	log, logs := capture()
	if err := p.FetchUntracked("one", UntrackedOptions{Force: true}, fake, log); err != nil {
		t.Fatalf("FetchUntracked with force: %v", err)
	}
	if got := readFile(t, filepath.Join(".", "notes.md")); got != "new\n" {
		t.Fatalf("host notes.md = %q, want new", got)
	}
	if got := readFile(t, filepath.Join(".", "fresh.md")); got != "fresh\n" {
		t.Fatalf("host fresh.md = %q, want fresh", got)
	}
	if logLine(*logs, "notes.md: overwritten") == "" || logLine(*logs, "fresh.md: new") == "" {
		t.Fatalf("log should report overwritten and new, got %v", *logs)
	}

	log, logs = capture()
	if err := p.FetchUntracked("one", UntrackedOptions{}, fake, log); err != nil {
		t.Fatalf("FetchUntracked again without force: %v", err)
	}
	if logLine(*logs, "notes.md: unchanged") == "" || logLine(*logs, "fresh.md: unchanged") == "" {
		t.Fatalf("log should report both unchanged, got %v", *logs)
	}
	assertTmpEmpty(t, p)
}

func TestPushUntrackedOverwriteRules(t *testing.T) {
	p, fake, tree := fetchProject(t)
	writeFile(t, tree, "notes.md", "old\n", 0o644)
	writeFile(t, tree, "exec.sh", "same\n", 0o644)
	writeFile(t, ".", "notes.md", "new\n", 0o644)
	writeFile(t, ".", "exec.sh", "same\n", 0o755)
	writeFile(t, ".", "fresh.md", "fresh\n", 0o644)

	log, _ := capture()
	err := p.PushUntracked("one", UntrackedOptions{}, fake, log)
	if err == nil {
		t.Fatal("push without force should refuse")
	}
	for _, want := range []string{
		"notes.md: exists with different content",
		"exec.sh: exists with different content",
		"Nothing was written in the sandbox.",
		"Re-run with --force",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error should contain %q, got %v", want, err)
		}
	}
	if got := readFile(t, filepath.Join(tree, "notes.md")); got != "old\n" {
		t.Fatalf("clone notes.md = %q, want old", got)
	}
	if _, err := os.Lstat(filepath.Join(tree, "fresh.md")); !os.IsNotExist(err) {
		t.Fatal("fresh.md should not have been written (all or nothing)")
	}

	log, logs := capture()
	if err := p.PushUntracked("one", UntrackedOptions{Force: true}, fake, log); err != nil {
		t.Fatalf("PushUntracked with force: %v", err)
	}
	if got := readFile(t, filepath.Join(tree, "notes.md")); got != "new\n" {
		t.Fatalf("clone notes.md = %q, want new", got)
	}
	if got := readFile(t, filepath.Join(tree, "fresh.md")); got != "fresh\n" {
		t.Fatalf("clone fresh.md = %q, want fresh", got)
	}
	fi, err := os.Lstat(filepath.Join(tree, "exec.sh"))
	if err != nil || fi.Mode()&0o111 == 0 {
		t.Fatalf("clone exec.sh should be executable after force: %v", err)
	}
	if logLine(*logs, "notes.md: overwritten") == "" || logLine(*logs, "fresh.md: new") == "" {
		t.Fatalf("log should report overwritten and new, got %v", *logs)
	}
	assertTmpEmpty(t, p)
}

func TestUntrackedTrackedPaths(t *testing.T) {
	t.Run("fetch refuses host-tracked paths", func(t *testing.T) {
		p, fake, tree := fetchProject(t)
		agent(t, tree, "rm", "--cached", "README.md")
		writeFile(t, tree, "README.md", "agent\n", 0o644)

		log, _ := capture()
		err := p.FetchUntracked("one", UntrackedOptions{Paths: []string{"README.md"}, Force: true}, fake, log)
		if err == nil || !strings.Contains(err.Error(), "README.md: is tracked in "+p.Repo) {
			t.Fatalf("error should name the tracked path, got %v", err)
		}
		if got := readFile(t, filepath.Join(".", "README.md")); got != "hi\n" {
			t.Fatalf("host README.md = %q, want hi", got)
		}
		assertTmpEmpty(t, p)
	})

	t.Run("push refuses sandbox-tracked paths", func(t *testing.T) {
		p, fake, tree := fetchProject(t)
		writeFile(t, ".", "notes.md", "host\n", 0o644)
		agentCommit(t, tree, "notes.md", "agent\n", "agent note")

		log, _ := capture()
		err := p.PushUntracked("one", UntrackedOptions{Paths: []string{"notes.md"}, Force: true}, fake, log)
		if err == nil || !strings.Contains(err.Error(), "notes.md: is tracked in the sandbox") {
			t.Fatalf("error should name the tracked path, got %v", err)
		}
		if got := readFile(t, filepath.Join(tree, "notes.md")); got != "agent\n" {
			t.Fatalf("clone notes.md = %q, want agent", got)
		}
		assertTmpEmpty(t, p)
	})
}

func TestUntrackedSymbolicLinksAndEscapes(t *testing.T) {
	t.Run("fetch refuses a clone symlink", func(t *testing.T) {
		p, fake, tree := fetchProject(t)
		if err := os.Symlink(t.TempDir(), filepath.Join(tree, "link")); err != nil {
			t.Fatal(err)
		}

		log, _ := capture()
		err := p.FetchUntracked("one", UntrackedOptions{}, fake, log)
		if err == nil || !strings.Contains(err.Error(), "link: is a symbolic link") {
			t.Fatalf("error should refuse the symlink, got %v", err)
		}
		if _, err := os.Lstat(filepath.Join(".", "link")); !os.IsNotExist(err) {
			t.Fatal("the host should not have a link")
		}
	})

	t.Run("fetch refuses a symlink parent in the host tree", func(t *testing.T) {
		p, fake, tree := fetchProject(t)
		outside := t.TempDir()
		if err := os.Symlink(outside, filepath.Join(".", "docs")); err != nil {
			t.Fatal(err)
		}
		writeFile(t, tree, "docs/a.md", "a\n", 0o644)

		log, _ := capture()
		err := p.FetchUntracked("one", UntrackedOptions{Force: true}, fake, log)
		if err == nil || !strings.Contains(err.Error(), "docs/a.md: has a parent that is a symbolic link or not a directory") {
			t.Fatalf("error should refuse the escape, got %v", err)
		}
		entries, err := os.ReadDir(outside)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Fatalf("the symlink target should stay empty, has %v", entries)
		}
	})

	t.Run("fetch refuses a directory at the target path", func(t *testing.T) {
		p, fake, tree := fetchProject(t)
		if err := os.MkdirAll(filepath.Join(".", "x.md"), 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, tree, "x.md", "file\n", 0o644)

		log, _ := capture()
		err := p.FetchUntracked("one", UntrackedOptions{Force: true}, fake, log)
		if err == nil || !strings.Contains(err.Error(), "x.md: exists and is not a regular file") {
			t.Fatalf("error should refuse the directory, got %v", err)
		}
	})

	t.Run("push refuses a host symlink without contacting the workshop", func(t *testing.T) {
		p, fake, tree := fetchProject(t)
		if err := os.Symlink(t.TempDir(), filepath.Join(".", "link")); err != nil {
			t.Fatal(err)
		}
		callsBefore := len(fake.Project(tree).Calls)

		log, _ := capture()
		err := p.PushUntracked("one", UntrackedOptions{}, fake, log)
		if err == nil || !strings.Contains(err.Error(), "link: is a symbolic link") {
			t.Fatalf("error should refuse the symlink, got %v", err)
		}
		if !strings.Contains(err.Error(), "Nothing was sent to the sandbox.") {
			t.Fatalf("error should have the push closing line, got %v", err)
		}
		if _, err := os.Lstat(filepath.Join(tree, "link")); !os.IsNotExist(err) {
			t.Fatal("the clone should not have a link")
		}
		if calls := len(fake.Project(tree).Calls); calls != callsBefore {
			t.Fatalf("the workshop should not have been contacted, calls: %v", fake.Project(tree).Calls[callsBefore:])
		}
	})

	t.Run("push refuses a symlink parent in the sandbox", func(t *testing.T) {
		p, fake, tree := fetchProject(t)
		outside := t.TempDir()
		if err := os.Symlink(outside, filepath.Join(tree, "docs")); err != nil {
			t.Fatal(err)
		}
		writeFile(t, ".", "docs/a.md", "a\n", 0o644)

		log, _ := capture()
		err := p.PushUntracked("one", UntrackedOptions{Force: true}, fake, log)
		if err == nil || !strings.Contains(err.Error(), "docs/a.md: is blocked by a symbolic link or non-regular file in the sandbox") {
			t.Fatalf("error should refuse the escape, got %v", err)
		}
		entries, err := os.ReadDir(outside)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Fatalf("the symlink target should stay empty, has %v", entries)
		}
	})
}

func TestUntrackedCraftedBundles(t *testing.T) {
	log, _ := capture()

	t.Run("a .. subtree fails verification", func(t *testing.T) {
		p, _, _ := fetchProject(t)
		tmp, bundlePath := craftedUntrackedBundle(t, p, "040000 tree %s\t..\n")
		err := p.importUntracked("one", bundlePath, objFmt(t), tmp, false, log)
		if err == nil || !strings.Contains(err.Error(), "failed verification") {
			t.Fatalf("error should report failed verification, got %v", err)
		}
		if _, err := os.Lstat(filepath.Join(filepath.Dir(p.Repo), "escaped.txt")); !os.IsNotExist(err) {
			t.Fatal("nothing should be written outside the repository")
		}
	})

	t.Run("a .git subtree fails verification", func(t *testing.T) {
		p, _, _ := fetchProject(t)
		before := readFile(t, filepath.Join(p.Repo, ".git", "config"))
		tmp, bundlePath := craftedUntrackedBundle(t, p, "040000 tree %s\t.git\n")
		err := p.importUntracked("one", bundlePath, objFmt(t), tmp, false, log)
		if err == nil || !strings.Contains(err.Error(), "failed verification") {
			t.Fatalf("error should report failed verification, got %v", err)
		}
		if got := readFile(t, filepath.Join(p.Repo, ".git", "config")); got != before {
			t.Fatal("the host .git/config changed")
		}
	})

	t.Run("a gitlink is refused", func(t *testing.T) {
		p, _, _ := fetchProject(t)
		tmp, err := p.scratchDir("crafted-")
		if err != nil {
			t.Fatalf("scratchDir: %v", err)
		}
		defer os.RemoveAll(tmp)
		s := filepath.Join(tmp, "craft.git")
		gitenv.RunGit(t, tmp, "init", "--quiet", "--bare", "--object-format="+objFmt(t), s)
		root := strings.TrimSpace(gitStdin(t, tmp, "160000 commit 0000000000000000000000000000000000000001\tsub\n", "--git-dir="+s, "mktree", "--missing"))
		commit := strings.TrimSpace(gitStdin(t, tmp, "", "--git-dir="+s, "-c", "user.name=t", "-c", "user.email=t@t", "commit-tree", root))
		gitenv.RunGit(t, tmp, "--git-dir="+s, "update-ref", "refs/heads/untracked", commit)
		bundlePath := filepath.Join(tmp, "untracked.bundle")
		gitenv.RunGit(t, tmp, "--git-dir="+s, "bundle", "create", bundlePath, "refs/heads/untracked")
		err = p.importUntracked("one", bundlePath, objFmt(t), tmp, false, log)
		if err == nil || !strings.Contains(err.Error(), "sub: is a submodule or nested repository") {
			t.Fatalf("error should refuse the gitlink, got %v", err)
		}
	})

	t.Run("a file that is not a bundle cannot be read", func(t *testing.T) {
		p, _, _ := fetchProject(t)
		tmp, err := p.scratchDir("crafted-")
		if err != nil {
			t.Fatalf("scratchDir: %v", err)
		}
		defer os.RemoveAll(tmp)
		bundlePath := filepath.Join(tmp, "untracked.bundle")
		if err := os.WriteFile(bundlePath, []byte("this is not a bundle\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		err = p.importUntracked("one", bundlePath, objFmt(t), tmp, false, log)
		if err == nil || !strings.Contains(err.Error(), "could not be read") {
			t.Fatalf("error should report an unreadable bundle, got %v", err)
		}
	})
}

func TestUntrackedDefinitionAndAdditionsRefused(t *testing.T) {
	t.Run("fetch refuses additions files from the sandbox", func(t *testing.T) {
		p, fake, tree := fetchProject(t)
		writeFile(t, tree, "sub/workshop.my.yaml", "base: evil\n", 0o644)
		writeFile(t, tree, "ok.md", "ok\n", 0o644)

		log, _ := capture()
		err := p.FetchUntracked("one", UntrackedOptions{}, fake, log)
		if err == nil || !strings.Contains(err.Error(), "sub/workshop.my.yaml: is a Workshop definition or additions file") {
			t.Fatalf("error should refuse the additions file, got %v", err)
		}
		if _, err := os.Lstat(filepath.Join(".", "ok.md")); !os.IsNotExist(err) {
			t.Fatal("ok.md should not have been written (all or nothing)")
		}
	})

	t.Run("push refuses additions files from the host", func(t *testing.T) {
		p, fake, _ := fetchProject(t)
		writeFile(t, ".", "workshop.my.yaml", "base: mine\n", 0o644)

		log, _ := capture()
		err := p.PushUntracked("one", UntrackedOptions{Paths: []string{"workshop.my.yaml"}}, fake, log)
		if err == nil || !strings.Contains(err.Error(), "workshop.my.yaml: is a Workshop definition or additions file") {
			t.Fatalf("error should refuse the additions file, got %v", err)
		}
		if !strings.Contains(err.Error(), "Nothing was sent to the sandbox.") {
			t.Fatalf("error should have the push closing line, got %v", err)
		}
	})
}

func TestUntrackedControlCharacters(t *testing.T) {
	p, fake, tree := fetchProject(t)
	writeFile(t, tree, "e\x1b[31m.md", "evil\n", 0o644)

	log, _ := capture()
	err := p.FetchUntracked("one", UntrackedOptions{}, fake, log)
	if err == nil || !strings.Contains(err.Error(), "is not a safe path") {
		t.Fatalf("error should refuse the unsafe path, got %v", err)
	}
	if !strings.Contains(err.Error(), "e?[31m.md") || strings.Contains(err.Error(), "\x1b") {
		t.Fatalf("error should be sanitized, got %q", err.Error())
	}
}

func TestUntrackedEmptySelections(t *testing.T) {
	t.Run("fetch with no matching paths", func(t *testing.T) {
		p, fake, _ := fetchProject(t)
		log, logs := capture()
		if err := p.FetchUntracked("one", UntrackedOptions{Paths: []string{"nothing"}}, fake, log); err != nil {
			t.Fatalf("FetchUntracked: %v", err)
		}
		if logLine(*logs, "No untracked files to fetch from sandbox one.") == "" {
			t.Fatalf("log should report the empty selection, got %v", *logs)
		}
		assertTmpEmpty(t, p)
	})

	t.Run("push with no matching paths contacts no workshop", func(t *testing.T) {
		p, fake, tree := fetchProject(t)
		fake.Project(tree).State = "Stopped"
		log, logs := capture()
		if err := p.PushUntracked("one", UntrackedOptions{Paths: []string{"nothing"}}, fake, log); err != nil {
			t.Fatalf("PushUntracked: %v", err)
		}
		if logLine(*logs, "No untracked files to push to sandbox one.") == "" {
			t.Fatalf("log should report the empty selection, got %v", *logs)
		}
	})
}

func TestUntrackedInvalidPaths(t *testing.T) {
	for _, tc := range []struct{ name, path string }{
		{"parent escape", "../x"},
		{"absolute", "/etc"},
		{"empty", ""},
	} {
		t.Run("fetch "+tc.name, func(t *testing.T) {
			p, fake, _ := fetchProject(t)
			err := p.FetchUntracked("one", UntrackedOptions{Paths: []string{tc.path}}, fake, noopLogger)
			if err == nil || !strings.Contains(err.Error(), "must be relative to the top level of the repository") {
				t.Fatalf("error should reject the PATH, got %v", err)
			}
		})
		t.Run("push "+tc.name, func(t *testing.T) {
			p, fake, _ := fetchProject(t)
			err := p.PushUntracked("one", UntrackedOptions{Paths: []string{tc.path}}, fake, noopLogger)
			if err == nil || !strings.Contains(err.Error(), "must be relative to the top level of the repository") {
				t.Fatalf("error should reject the PATH, got %v", err)
			}
		})
	}
}

func TestUntrackedRequiresReadyWorkshop(t *testing.T) {
	p, fake, tree := fetchProject(t)
	fake.Project(tree).State = "Stopped"
	writeFile(t, ".", "spec.md", "spec\n", 0o644)
	writeFile(t, tree, "notes.md", "notes\n", 0o644)

	log, _ := capture()
	err := p.FetchUntracked("one", UntrackedOptions{}, fake, log)
	if err == nil || !strings.Contains(err.Error(), "is Stopped; start it with") {
		t.Fatalf("fetch should refuse a stopped workshop, got %v", err)
	}
	err = p.PushUntracked("one", UntrackedOptions{}, fake, log)
	if err == nil || !strings.Contains(err.Error(), "is Stopped; start it with") {
		t.Fatalf("push should refuse a stopped workshop, got %v", err)
	}
}

// TestUntrackedNeverRunsHostGit plants sentinel hooks in the clone and
// transfers real files in both directions: neither may run host Git against
// the clone. The positive control that proves the sentinel would catch a
// violation lives in TestSandboxCommandsNeverRunHostGit.
func TestUntrackedNeverRunsHostGit(t *testing.T) {
	p, fake, tree := fetchProject(t)
	sentinel := filepath.Join(t.TempDir(), "sentinel")
	plantSentinel(t, tree, sentinel)
	writeFile(t, ".", "spec.md", "host spec\n", 0o644)
	writeFile(t, tree, "notes.md", "agent notes\n", 0o644)

	log, _ := capture()
	if err := p.PushUntracked("one", UntrackedOptions{Paths: []string{"spec.md"}}, fake, log); err != nil {
		t.Fatalf("PushUntracked: %v", err)
	}
	if err := p.FetchUntracked("one", UntrackedOptions{Paths: []string{"notes.md"}}, fake, log); err != nil {
		t.Fatalf("FetchUntracked: %v", err)
	}
	if _, err := os.Stat(sentinel); !os.IsNotExist(err) {
		t.Fatal("host Git ran against the clone: the sentinel fired")
	}
}

func TestPathProblem(t *testing.T) {
	for _, tc := range []struct {
		path string
		want string
	}{
		{"changes/x/SPEC.md", ""},
		{"sub/workshop.yaml", ""},
		{"a/.gitignore", ""},
		{"../x", "is not a safe path"},
		{"a/../b", "is not a safe path"},
		{"a//b", "is not a safe path"},
		{"./a", "is not a safe path"},
		{".git/config", "is not a safe path"},
		{"A/.GIT/x", "is not a safe path"},
		{"x\ny", "is not a safe path"},
		{"workshop.yaml", "is a Workshop definition or additions file"},
		{".workshop.lock", "is a Workshop definition or additions file"},
		{".workshop/dev.yaml", "is a Workshop definition or additions file"},
		{"deep/workshop.my.yaml", "is a Workshop definition or additions file"},
	} {
		if got := pathProblem(tc.path); got != tc.want {
			t.Errorf("pathProblem(%q) = %q, want %q", tc.path, got, tc.want)
		}
	}
}

func TestCleanTransferPaths(t *testing.T) {
	cleaned, err := cleanTransferPaths([]string{"changes/x/", ".", "a/../b"})
	if err != nil {
		t.Fatalf("cleanTransferPaths: %v", err)
	}
	want := []string{"changes/x", ".", "b"}
	if fmt.Sprint(cleaned) != fmt.Sprint(want) {
		t.Fatalf("cleanTransferPaths = %v, want %v", cleaned, want)
	}
	for _, bad := range []string{"../x", "/etc", ""} {
		if _, err := cleanTransferPaths([]string{bad}); err == nil ||
			!strings.Contains(err.Error(), "must be relative to the top level of the repository") {
			t.Errorf("cleanTransferPaths(%q) should be rejected, got %v", bad, err)
		}
	}
	if paths, err := cleanTransferPaths(nil); err != nil || len(paths) != 0 {
		t.Errorf("cleanTransferPaths(nil) = %v, %v; want empty", paths, err)
	}
}
