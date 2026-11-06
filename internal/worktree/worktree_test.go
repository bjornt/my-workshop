package worktree_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bjornt/my-workshop/internal/testsupport/gitenv"
	"github.com/bjornt/my-workshop/internal/worktree"
)

const prog = "my-workshop"

type logCapture struct {
	logs []string
}

func (l *logCapture) append(s string) {
	l.logs = append(l.logs, s)
}

func (l *logCapture) contains(sub string) bool {
	for _, m := range l.logs {
		if strings.Contains(m, sub) {
			return true
		}
	}
	return false
}

func porcelain(t *testing.T, repo string) string {
	t.Helper()
	return gitenv.RunGit(t, repo, "status", "--porcelain")
}

func TestWorktree(t *testing.T) {
	t.Run("hide tracked sets skip-worktree and hides local edits", func(t *testing.T) {
		repo := gitenv.NewRepo(t)
		path := gitenv.CommitFile(t, repo, "workshop.yaml", "name: dev\n")
		var cap logCapture

		worktree.HideInWorktree("workshop.yaml", prog, cap.append)

		if got := gitenv.SkipWorktreeBit(t, repo, "workshop.yaml"); got != "S" {
			t.Fatalf("skip-worktree bit = %q, want S", got)
		}

		if err := os.WriteFile(path, []byte("name: LOCALLY EDITED\n"), 0o644); err != nil {
			t.Fatalf("edit file: %v", err)
		}
		if strings.Contains(porcelain(t, repo), "workshop.yaml") {
			t.Fatalf("workshop.yaml should not appear in git status")
		}
	})

	t.Run("hide tracked is idempotent", func(t *testing.T) {
		repo := gitenv.NewRepo(t)
		gitenv.CommitFile(t, repo, "workshop.yaml", "name: dev\n")
		var cap logCapture

		worktree.HideInWorktree("workshop.yaml", prog, cap.append)
		worktree.HideInWorktree("workshop.yaml", prog, cap.append)

		if got := gitenv.SkipWorktreeBit(t, repo, "workshop.yaml"); got != "S" {
			t.Fatalf("skip-worktree bit = %q, want S", got)
		}
	})

	t.Run("revert tracked clears bit and restores committed content", func(t *testing.T) {
		repo := gitenv.NewRepo(t)
		path := gitenv.CommitFile(t, repo, "workshop.yaml", "name: dev\n")
		var cap logCapture
		worktree.HideInWorktree("workshop.yaml", prog, cap.append)
		if got := gitenv.SkipWorktreeBit(t, repo, "workshop.yaml"); got != "S" {
			t.Fatalf("skip-worktree bit = %q, want S", got)
		}

		if err := os.WriteFile(path, []byte("name: LOCALLY EDITED\n"), 0o644); err != nil {
			t.Fatalf("edit file: %v", err)
		}

		worktree.Revert("workshop.yaml", prog, cap.append)

		if got := gitenv.SkipWorktreeBit(t, repo, "workshop.yaml"); got == "S" {
			t.Fatalf("skip-worktree bit still set")
		}
		if worktree.SkipWorktreeSet("workshop.yaml") {
			t.Fatalf("SkipWorktreeSet still true")
		}
		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read file: %v", err)
		}
		if string(content) != "name: dev\n" {
			t.Fatalf("content = %q, want committed content", string(content))
		}
	})

	t.Run("hide untracked excludes anchored pattern and drops from status", func(t *testing.T) {
		repo := gitenv.NewRepo(t)
		path := filepath.Join(repo, "workshop.yaml")
		if err := os.WriteFile(path, []byte("name: dev\n"), 0o644); err != nil {
			t.Fatalf("write file: %v", err)
		}
		if !strings.Contains(porcelain(t, repo), "workshop.yaml") {
			t.Fatalf("workshop.yaml should appear in git status before hiding")
		}
		var cap logCapture

		worktree.HideInWorktree("workshop.yaml", prog, cap.append)

		lines := gitenv.ExcludeLines(repo)
		found := false
		for _, line := range lines {
			if line == "/workshop.yaml" {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("/workshop.yaml not in exclude lines: %v", lines)
		}
		if strings.Contains(porcelain(t, repo), "workshop.yaml") {
			t.Fatalf("workshop.yaml should not appear in git status after hiding")
		}
	})

	t.Run("hide untracked does not duplicate exclude line", func(t *testing.T) {
		repo := gitenv.NewRepo(t)
		path := filepath.Join(repo, "workshop.yaml")
		if err := os.WriteFile(path, []byte("name: dev\n"), 0o644); err != nil {
			t.Fatalf("write file: %v", err)
		}
		var cap logCapture

		worktree.HideInWorktree("workshop.yaml", prog, cap.append)
		worktree.HideInWorktree("workshop.yaml", prog, cap.append)

		count := 0
		for _, line := range gitenv.ExcludeLines(repo) {
			if line == "/workshop.yaml" {
				count++
			}
		}
		if count != 1 {
			t.Fatalf("/workshop.yaml appears %d times, want 1", count)
		}
	})

	t.Run("revert untracked removes exclude line but keeps file", func(t *testing.T) {
		repo := gitenv.NewRepo(t)
		path := filepath.Join(repo, "workshop.yaml")
		if err := os.WriteFile(path, []byte("name: dev\n"), 0o644); err != nil {
			t.Fatalf("write file: %v", err)
		}
		var cap logCapture
		worktree.HideInWorktree("workshop.yaml", prog, cap.append)
		found := false
		for _, line := range gitenv.ExcludeLines(repo) {
			if line == "/workshop.yaml" {
				found = true
			}
		}
		if !found {
			t.Fatalf("/workshop.yaml should be in exclude lines before revert")
		}

		worktree.Revert("workshop.yaml", prog, cap.append)

		for _, line := range gitenv.ExcludeLines(repo) {
			if line == "/workshop.yaml" {
				t.Fatalf("/workshop.yaml should be removed from exclude lines")
			}
		}
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("file should still exist: %v", err)
		}
	})

	t.Run("predicates report correct state inside repo", func(t *testing.T) {
		repo := gitenv.NewRepo(t)
		if !worktree.InGitRepo() {
			t.Fatalf("InGitRepo = false, want true")
		}

		gitenv.CommitFile(t, repo, "tracked.txt", "hi\n")
		if !worktree.GitTracked("tracked.txt") {
			t.Fatalf("GitTracked = false, want true")
		}
		if worktree.SkipWorktreeSet("tracked.txt") {
			t.Fatalf("SkipWorktreeSet = true, want false")
		}

		if err := os.WriteFile(filepath.Join(repo, "loose.txt"), []byte("x\n"), 0o644); err != nil {
			t.Fatalf("write loose file: %v", err)
		}
		if worktree.GitTracked("loose.txt") {
			t.Fatalf("GitTracked = true, want false")
		}

		var cap logCapture
		worktree.HideInWorktree("tracked.txt", prog, cap.append)
		if !worktree.SkipWorktreeSet("tracked.txt") {
			t.Fatalf("SkipWorktreeSet = false, want true")
		}
	})

	t.Run("outside repo hide is silent noop and revert reports", func(t *testing.T) {
		_ = gitenv.NewTmp(t)
		if worktree.InGitRepo() {
			t.Fatalf("InGitRepo = true outside repo")
		}

		var hideCap logCapture
		worktree.HideInWorktree("workshop.yaml", prog, hideCap.append)
		if len(hideCap.logs) != 0 {
			t.Fatalf("hide should log nothing outside repo, got %v", hideCap.logs)
		}
		if _, err := os.Stat("workshop.yaml"); !os.IsNotExist(err) {
			t.Fatalf("hide should not create workshop.yaml outside repo")
		}

		var revertCap logCapture
		worktree.Revert("workshop.yaml", prog, revertCap.append)
		if !revertCap.contains("not in a git repository") {
			t.Fatalf("revert should report not in a git repository, got %v", revertCap.logs)
		}
	})

	t.Run("revert plain untracked file reports nothing to revert", func(t *testing.T) {
		repo := gitenv.NewRepo(t)
		path := filepath.Join(repo, "plain.txt")
		if err := os.WriteFile(path, []byte("x\n"), 0o644); err != nil {
			t.Fatalf("write file: %v", err)
		}
		var cap logCapture
		worktree.Revert("plain.txt", prog, cap.append)

		if !cap.contains("not ignored by " + prog) {
			t.Fatalf("revert should report nothing to revert, got %v", cap.logs)
		}
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("file should still exist: %v", err)
		}
	})

	t.Run("outside repo helpers degrade without git", func(t *testing.T) {
		_ = gitenv.NewTmp(t)
		if worktree.ExcludeAdd("x.yaml") {
			t.Fatal("ExcludeAdd should be false outside repo")
		}
		if worktree.ExcludeRemove("x.yaml") {
			t.Fatal("ExcludeRemove should be false outside repo")
		}
		if worktree.GitTracked("x.yaml") {
			t.Fatal("GitTracked should be false outside repo")
		}
		if worktree.SkipWorktreeSet("x.yaml") {
			t.Fatal("SkipWorktreeSet should be false outside repo")
		}
	})

	t.Run("missing git binary degrades gracefully", func(t *testing.T) {
		_ = gitenv.NewTmp(t)
		t.Setenv("PATH", "")

		if worktree.InGitRepo() {
			t.Fatal("InGitRepo should be false when git is missing")
		}
		if worktree.ExcludeAdd("x.yaml") {
			t.Fatal("ExcludeAdd should be false when git is missing")
		}
	})

	t.Run("exclude remove reports false when exclude file missing", func(t *testing.T) {
		repo := gitenv.NewRepo(t)
		path := filepath.Join(repo, ".git", "info", "exclude")
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			t.Fatalf("remove exclude: %v", err)
		}
		if worktree.ExcludeRemove("x.yaml") {
			t.Fatal("ExcludeRemove should be false when exclude file missing")
		}
	})
}

// secondRepo creates a real git repository whose directory differs from the
// process's current directory.
func secondRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	gitenv.RunGit(t, dir, "init", "-b", "main")
	gitenv.RunGit(t, dir, "config", "user.email", "dev@example.com")
	gitenv.RunGit(t, dir, "config", "user.name", "Dev")
	return dir
}

func TestHideIn(t *testing.T) {
	t.Run("tracked file gets skip-worktree in an explicit repo", func(t *testing.T) {
		cwdRepo := gitenv.NewRepo(t) // cwd is inside cwdRepo, not repoDir
		repoDir := secondRepo(t)
		gitenv.CommitFile(t, repoDir, "workshop.yaml", "name: dev\n")

		if err := worktree.HideIn(repoDir, "workshop.yaml"); err != nil {
			t.Fatalf("HideIn: %v", err)
		}
		if got := gitenv.SkipWorktreeBit(t, repoDir, "workshop.yaml"); got != "S" {
			t.Fatalf("skip-worktree bit = %q, want S", got)
		}
		if got := gitenv.SkipWorktreeBit(t, cwdRepo, "workshop.yaml"); got == "S" {
			t.Fatalf("skip-worktree leaked into the cwd repo")
		}
	})

	t.Run("untracked nested path gets an anchored exclude line", func(t *testing.T) {
		cwdRepo := gitenv.NewRepo(t)
		repoDir := secondRepo(t)
		nested := filepath.Join(repoDir, ".workshop", "dev.yaml")
		if err := os.MkdirAll(filepath.Dir(nested), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(nested, []byte("name: dev\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		if err := worktree.HideIn(repoDir, ".workshop/dev.yaml"); err != nil {
			t.Fatalf("HideIn: %v", err)
		}
		if lines := gitenv.ExcludeLines(repoDir); !slices.Contains(lines, "/.workshop/dev.yaml") {
			t.Fatalf("/.workshop/dev.yaml not in repoDir exclude lines: %v", lines)
		}
		for _, line := range gitenv.ExcludeLines(cwdRepo) {
			if line == "/.workshop/dev.yaml" {
				t.Fatalf("cwd repo exclude should be untouched, got %v", gitenv.ExcludeLines(cwdRepo))
			}
		}
	})

	t.Run("calling twice does not duplicate the line", func(t *testing.T) {
		_ = gitenv.NewRepo(t)
		repoDir := secondRepo(t)
		nested := filepath.Join(repoDir, ".workshop", "dev.yaml")
		if err := os.MkdirAll(filepath.Dir(nested), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(nested, []byte("name: dev\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		if err := worktree.HideIn(repoDir, ".workshop/dev.yaml"); err != nil {
			t.Fatalf("HideIn: %v", err)
		}
		if err := worktree.HideIn(repoDir, ".workshop/dev.yaml"); err != nil {
			t.Fatalf("second HideIn: %v", err)
		}
		count := 0
		for _, line := range gitenv.ExcludeLines(repoDir) {
			if line == "/.workshop/dev.yaml" {
				count++
			}
		}
		if count != 1 {
			t.Fatalf("/.workshop/dev.yaml appears %d times, want 1", count)
		}
	})
}
