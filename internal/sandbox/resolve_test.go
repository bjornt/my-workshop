package sandbox

import (
	"strings"
	"testing"

	"github.com/bjornt/my-workshop/internal/testsupport/gitenv"
)

func TestBranchSandboxName(t *testing.T) {
	for _, tc := range []struct{ branch, want string }{
		{"fix-login", "fix-login"},
		{"feature/oauth_fix", "feature-oauth-fix"},
		{"Feature/X", "feature-x"},
		{"release--2.0", "release-2-0"},
	} {
		if got := BranchSandboxName(tc.branch); got != tc.want {
			t.Errorf("BranchSandboxName(%q) = %q, want %q", tc.branch, got, tc.want)
		}
	}
}

func TestCurrentBranch(t *testing.T) {
	p, _ := newProject(t, true)

	if got := CurrentBranch(p.Repo); got != "main" {
		t.Fatalf("CurrentBranch on a branch = %q, want main", got)
	}

	gitenv.RunGit(t, ".", "checkout", "--detach", "HEAD")
	if got := CurrentBranch(p.Repo); got != "" {
		t.Fatalf("CurrentBranch on a detached HEAD = %q, want \"\"", got)
	}
}

// recordSandbox writes a sandbox's state without creating a clone; the
// resolver only reads state.json.
func recordSandbox(t *testing.T, p *Project, name, hostBranch string) {
	t.Helper()
	st := State{
		Name:       name,
		Branch:     "sandbox/" + name,
		HostBranch: hostBranch,
		Base:       strings.Repeat("a", 40),
		Definition: "workshop.yaml",
	}
	if err := p.save(st); err != nil {
		t.Fatalf("save %s: %v", name, err)
	}
}

func onBranch(t *testing.T, branch string) {
	t.Helper()
	gitenv.RunGit(t, ".", "checkout", "-b", branch)
}

func TestResolveName(t *testing.T) {
	t.Run("explicit name wins", func(t *testing.T) {
		p, _ := newProject(t, true)
		onBranch(t, "fix-login")
		recordSandbox(t, p, "fix-login", "fix-login")
		got, err := p.ResolveName("other")
		if err != nil || got != "other" {
			t.Fatalf("ResolveName(other) = %q, %v; want other", got, err)
		}
	})

	t.Run("branch sandbox beats the active pointer", func(t *testing.T) {
		p, _ := newProject(t, true)
		onBranch(t, "fix-login")
		recordSandbox(t, p, "fix-login", "fix-login")
		recordSandbox(t, p, "review", "")
		if err := p.setActive("review"); err != nil {
			t.Fatal(err)
		}
		got, err := p.ResolveName("")
		if err != nil || got != "fix-login" {
			t.Fatalf("ResolveName(\"\") = %q, %v; want fix-login", got, err)
		}
	})

	t.Run("legacy unrecorded name match resolves", func(t *testing.T) {
		p, _ := newProject(t, true)
		onBranch(t, "fix-login")
		recordSandbox(t, p, "fix-login", "")
		got, err := p.ResolveName("")
		if err != nil || got != "fix-login" {
			t.Fatalf("ResolveName(\"\") = %q, %v; want fix-login", got, err)
		}
	})

	t.Run("a sandbox recorded for another branch does not match", func(t *testing.T) {
		p, _ := newProject(t, true)
		onBranch(t, "fix-login")
		recordSandbox(t, p, "fix-login", "feature-x")
		got, err := p.ResolveName("")
		if err == nil {
			t.Fatalf("ResolveName(\"\") = %q, want an error", got)
		}
		if !strings.Contains(err.Error(), `no sandbox for branch "fix-login"`) {
			t.Fatalf("error = %v, want the branch message", err)
		}
	})

	t.Run("active pointer is not consulted when on a branch", func(t *testing.T) {
		p, _ := newProject(t, true)
		onBranch(t, "fix-login")
		recordSandbox(t, p, "review", "")
		if err := p.setActive("review"); err != nil {
			t.Fatal(err)
		}
		_, err := p.ResolveName("")
		if err == nil {
			t.Fatalf("ResolveName(\"\") = _, nil; want an error")
		}
		if !strings.Contains(err.Error(), `no sandbox for branch "fix-login"`) {
			t.Fatalf("error = %v, want the branch message", err)
		}
	})
}

func TestResolveNameErrors(t *testing.T) {
	t.Run("branch with sandboxes", func(t *testing.T) {
		p, _ := newProject(t, true)
		onBranch(t, "fix-login")
		recordSandbox(t, p, "spike", "")
		recordSandbox(t, p, "oauth-fix", "")
		_, err := p.ResolveName("")
		want := `no sandbox for branch "fix-login"; launch one with 'my-workshop launch' or name one: oauth-fix, spike`
		if err == nil || err.Error() != want {
			t.Fatalf("error = %v, want %q", err, want)
		}
	})

	t.Run("branch without sandboxes", func(t *testing.T) {
		p, _ := newProject(t, true)
		onBranch(t, "fix-login")
		_, err := p.ResolveName("")
		want := `no sandbox for branch "fix-login"; launch one with 'my-workshop launch'`
		if err == nil || err.Error() != want {
			t.Fatalf("error = %v, want %q", err, want)
		}
	})

	t.Run("detached HEAD with sandboxes", func(t *testing.T) {
		p, _ := newProject(t, true)
		recordSandbox(t, p, "oauth-fix", "")
		gitenv.RunGit(t, ".", "checkout", "--detach", "HEAD")
		_, err := p.ResolveName("")
		want := `no active sandbox; launch one with 'my-workshop launch --name NAME' or name one: oauth-fix`
		if err == nil || err.Error() != want {
			t.Fatalf("error = %v, want %q", err, want)
		}
	})

	t.Run("detached HEAD without sandboxes", func(t *testing.T) {
		p, _ := newProject(t, true)
		gitenv.RunGit(t, ".", "checkout", "--detach", "HEAD")
		_, err := p.ResolveName("")
		want := `no active sandbox; launch one with 'my-workshop launch --name NAME'`
		if err == nil || err.Error() != want {
			t.Fatalf("error = %v, want %q", err, want)
		}
	})

	t.Run("unknown explicit name passes through unvalidated", func(t *testing.T) {
		p, _ := newProject(t, true)
		got, err := p.ResolveName("nope")
		if err != nil || got != "nope" {
			t.Fatalf("ResolveName(nope) = %q, %v; want nope, nil", got, err)
		}
	})

	t.Run("outside a repository Git cannot report a branch", func(t *testing.T) {
		p, _ := newProject(t, true)
		recordSandbox(t, p, "one", "")
		// A path outside any repository: Git cannot resolve a branch there.
		branchless := &Project{Repo: t.TempDir(), Dir: p.Dir, slug: p.slug}
		if _, err := branchless.ResolveName(""); err == nil || !strings.Contains(err.Error(), "no active sandbox") {
			t.Fatalf("error = %v, want the detached message", err)
		}
	})
}
