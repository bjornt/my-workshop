package worktree_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/bjornt/my-workshop/internal/testsupport/gitenv"
	"github.com/bjornt/my-workshop/internal/worktree"
)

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
