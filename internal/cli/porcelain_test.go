package cli

import (
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/bjornt/my-workshop/internal/sandbox"
	"github.com/bjornt/my-workshop/internal/testsupport/fakeworkshop"
	"github.com/bjornt/my-workshop/internal/testsupport/gitenv"
)

// captureStdout runs fn and returns everything it printed to standard output.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	fn()
	w.Close()
	os.Stdout = old
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestHelpListsPorcelainCommands(t *testing.T) {
	newSandboxRepo(t, "workshop.yaml")
	log, _ := logger()
	out := captureStdout(t, func() {
		if err := Run([]string{"--help"}, fakeworkshop.New(), log); err != nil {
			t.Fatalf("Run --help: %v", err)
		}
	})
	for _, want := range []string{
		"my-workshop launch [--from REF] [--base IMAGE] [--name NAME]",
		"my-workshop shell [NAME]",
		"my-workshop info [NAME|--all]",
		"my-workshop remove [NAME] [--force]",
		"  launch     Create or re-enter the current branch's sandbox",
		"  shell      Enter the resolved sandbox",
		"  info       Show a sandbox's workshop, Git, fetch, and definition state",
		"  remove     Delete the resolved sandbox",
		"Running without a command is deprecated; use 'my-workshop launch'.",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("help should contain %q, got:\n%s", want, out)
		}
	}
	if strings.Contains(out, "status") {
		t.Fatalf("help should no longer mention status, got:\n%s", out)
	}
}

func TestSandboxCreatePrintsReadyLines(t *testing.T) {
	newSandboxRepo(t, "workshop.yaml")
	fake := fakeworkshop.New(fakeworkshop.WithHostname("dev.box.wp"))
	log, logs := logger()
	if err := Run([]string{"sandbox", "create", "fix"}, fake, log); err != nil {
		t.Fatalf("sandbox create: %v", err)
	}
	p, err := sandbox.OpenProject(".")
	if err != nil {
		t.Fatalf("OpenProject: %v", err)
	}
	short := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "HEAD"))[:7]
	want := []string{
		"Sandbox fix is ready on branch sandbox/fix (base " + short + ") and is now the active sandbox.",
		"To connect, use 'workshop shell --project " + p.TreeDir("fix") + "' or 'ssh workshop@dev.box.wp'",
	}
	all := logs()
	if len(all) < 2 || !reflect.DeepEqual(all[len(all)-2:], want) {
		t.Fatalf("sandbox create should end with %q, got:\n%s", want, strings.Join(all, "\n"))
	}
}

func TestLaunchDispatch(t *testing.T) {
	newSandboxRepo(t, "workshop.yaml")
	gitenv.CommitFile(t, ".", "README.md", "hi\n")
	gitenv.RunGit(t, ".", "checkout", "-b", "fix-login")
	fake := fakeworkshop.New(fakeworkshop.WithHostname("dev.box.wp"))

	log, logs := logger()
	if err := Run([]string{"launch"}, fake, log); err != nil {
		t.Fatalf("launch: %v", err)
	}
	short := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "HEAD"))[:7]
	want := []string{
		"Sandbox fix-login is ready on branch sandbox/fix-login (base " + short + ").",
		"Enter it with 'my-workshop shell' or 'ssh workshop@dev.box.wp'.",
	}
	for _, w := range want {
		if !slices.Contains(logs(), w) {
			t.Fatalf("launch should log %q, got:\n%s", w, strings.Join(logs(), "\n"))
		}
	}

	p, err := sandbox.OpenProject(".")
	if err != nil {
		t.Fatalf("OpenProject: %v", err)
	}
	if _, err := os.Lstat(p.TreeDir("fix-login")); err != nil {
		t.Fatalf("the clone should exist: %v", err)
	}

	// Idempotent: a second launch must not re-clone.
	log, logs = logger()
	if err := Run([]string{"launch"}, fake, log); err != nil {
		t.Fatalf("second launch: %v", err)
	}
	if slices.ContainsFunc(logs(), func(l string) bool { return strings.HasPrefix(l, "Cloning ") }) {
		t.Fatalf("a re-entry must not re-clone, got:\n%s", strings.Join(logs(), "\n"))
	}
	if !slices.Contains(logs(), want[0]) || !slices.Contains(logs(), want[1]) {
		t.Fatalf("a re-entry should print the same ready lines, got:\n%s", strings.Join(logs(), "\n"))
	}
}

func TestLaunchArgumentChecks(t *testing.T) {
	t.Run("positional is a usage error", func(t *testing.T) {
		newSandboxRepo(t, "workshop.yaml")
		log, _ := logger()
		err := Run([]string{"launch", "extra"}, fakeworkshop.New(), log)
		if err == nil || err.Error() != "usage: my-workshop launch [--from REF] [--base IMAGE] [--name NAME]" {
			t.Fatalf("expected the launch usage error, got: %v", err)
		}
	})

	t.Run("detached HEAD refuses without --name", func(t *testing.T) {
		newSandboxRepo(t, "workshop.yaml")
		gitenv.RunGit(t, ".", "checkout", "--detach", "HEAD")
		log, _ := logger()
		err := Run([]string{"launch"}, fakeworkshop.New(), log)
		if err == nil || !strings.Contains(err.Error(), "HEAD is detached") {
			t.Fatalf("expected the detached refusal, got: %v", err)
		}
	})

	t.Run("--name works on a detached HEAD", func(t *testing.T) {
		newSandboxRepo(t, "workshop.yaml")
		gitenv.RunGit(t, ".", "checkout", "--detach", "HEAD")
		log, logs := logger()
		if err := Run([]string{"launch", "--name", "spike"}, fakeworkshop.New(fakeworkshop.WithHostname("dev.box.wp")), log); err != nil {
			t.Fatalf("launch --name: %v", err)
		}
		if !slices.ContainsFunc(logs(), func(l string) bool { return strings.HasPrefix(l, "Sandbox spike is ready") }) {
			t.Fatalf("launch --name should print the ready line, got:\n%s", strings.Join(logs(), "\n"))
		}
	})
}

func TestShellDispatch(t *testing.T) {
	t.Run("enters the branch's sandbox", func(t *testing.T) {
		newSandboxRepo(t, "workshop.yaml")
		gitenv.RunGit(t, ".", "checkout", "-b", "fix-login")
		fake := fakeworkshop.New(fakeworkshop.WithHostname("dev.box.wp"))

		log, _ := logger()
		if err := Run([]string{"launch"}, fake, log); err != nil {
			t.Fatalf("launch: %v", err)
		}
		p, err := sandbox.OpenProject(".")
		if err != nil {
			t.Fatalf("OpenProject: %v", err)
		}
		tree := p.TreeDir("fix-login")

		log, logs := logger()
		if err := Run([]string{"shell"}, fake, log); err != nil {
			t.Fatalf("shell: %v", err)
		}
		if !slices.Contains(logs(), `Entering sandbox "fix-login".`) {
			t.Fatalf("shell should announce the sandbox, got:\n%s", strings.Join(logs(), "\n"))
		}
		if !slices.Contains(fake.Project(tree).Ops(), "shell") {
			t.Fatalf("shell should run the shell operation, ops = %v", fake.Project(tree).Ops())
		}
	})

	t.Run("starts a Stopped workshop first", func(t *testing.T) {
		newSandboxRepo(t, "workshop.yaml")
		gitenv.RunGit(t, ".", "checkout", "-b", "fix-login")
		fake := fakeworkshop.New(fakeworkshop.WithHostname("dev.box.wp"))

		log, _ := logger()
		if err := Run([]string{"launch"}, fake, log); err != nil {
			t.Fatalf("launch: %v", err)
		}
		p, err := sandbox.OpenProject(".")
		if err != nil {
			t.Fatalf("OpenProject: %v", err)
		}
		child := fake.Project(p.TreeDir("fix-login"))
		child.State = "Stopped"

		log, _ = logger()
		if err := Run([]string{"shell"}, fake, log); err != nil {
			t.Fatalf("shell: %v", err)
		}
		ops := child.Ops()
		start := slices.Index(ops, "start")
		shell := slices.Index(ops, "shell")
		if start == -1 || shell == -1 || start > shell {
			t.Fatalf("shell should start the workshop before attaching, ops = %v", ops)
		}
	})

	t.Run("no sandbox on a branch", func(t *testing.T) {
		newSandboxRepo(t, "workshop.yaml")
		gitenv.RunGit(t, ".", "checkout", "-b", "fix-login")
		log, _ := logger()
		err := Run([]string{"shell"}, fakeworkshop.New(), log)
		want := `no workshop for branch "fix-login"; create it with 'my-workshop launch'`
		if err == nil || err.Error() != want {
			t.Fatalf("error = %v, want %q", err, want)
		}
	})
}

func TestInfoAllTable(t *testing.T) {
	t.Run("lists every sandbox with its host branch", func(t *testing.T) {
		newSandboxRepo(t, "workshop.yaml")
		gitenv.CommitFile(t, ".", "README.md", "hi\n")
		fake := fakeworkshop.New(fakeworkshop.WithHostname("dev.box.wp"))

		log, _ := logger()
		if err := Run([]string{"sandbox", "create", "oauth-fix"}, fake, log); err != nil {
			t.Fatalf("sandbox create: %v", err)
		}
		gitenv.RunGit(t, ".", "checkout", "-b", "fix-login")
		log, _ = logger()
		if err := Run([]string{"launch"}, fake, log); err != nil {
			t.Fatalf("launch: %v", err)
		}

		log, logs := logger()
		if err := Run([]string{"info", "--all"}, fake, log); err != nil {
			t.Fatalf("info --all: %v", err)
		}
		if !slices.ContainsFunc(logs(), func(l string) bool {
			return strings.Contains(l, "NAME") && strings.Contains(l, "BRANCH") && strings.Contains(l, "PATH")
		}) {
			t.Fatalf("info --all should print the table header, got:\n%s", strings.Join(logs(), "\n"))
		}

		row := func(name string) (branch string, active bool) {
			for _, l := range logs() {
				f := strings.Fields(l)
				if len(f) == 0 {
					continue
				}
				if f[0] == "*" {
					active = true
					f = f[1:]
				} else {
					active = false
				}
				if len(f) >= 3 && f[0] == name {
					return f[2], active
				}
			}
			return "", false
		}

		if branch, active := row("fix-login"); branch != "fix-login" || !active {
			t.Fatalf("fix-login row = (%q, active=%v), want (fix-login, active)", branch, active)
		}
		if branch, active := row("oauth-fix"); branch != "-" || active {
			t.Fatalf("oauth-fix row = (%q, active=%v), want (-, not active)", branch, active)
		}
	})

	t.Run("empty project", func(t *testing.T) {
		newSandboxRepo(t, "workshop.yaml")
		p, err := sandbox.OpenProject(".")
		if err != nil {
			t.Fatalf("OpenProject: %v", err)
		}
		log, logs := logger()
		if err := Run([]string{"info", "--all"}, fakeworkshop.New(), log); err != nil {
			t.Fatalf("info --all: %v", err)
		}
		want := "No sandboxes for " + p.Repo + ". Create one with 'my-workshop launch'."
		if !slices.Contains(logs(), want) {
			t.Fatalf("info --all should log %q, got %v", want, logs())
		}
	})
}

func TestRemoveDispatch(t *testing.T) {
	t.Run("resolves the branch's sandbox with no NAME", func(t *testing.T) {
		newSandboxRepo(t, "workshop.yaml")
		gitenv.RunGit(t, ".", "checkout", "-b", "fix-login")
		fake := fakeworkshop.New(fakeworkshop.WithHostname("dev.box.wp"))

		log, _ := logger()
		if err := Run([]string{"launch"}, fake, log); err != nil {
			t.Fatalf("launch: %v", err)
		}
		p, err := sandbox.OpenProject(".")
		if err != nil {
			t.Fatalf("OpenProject: %v", err)
		}

		log, logs := logger()
		if err := Run([]string{"remove"}, fake, log); err != nil {
			t.Fatalf("remove: %v", err)
		}
		if !slices.Contains(logs(), `Deleted sandbox "fix-login".`) {
			t.Fatalf("remove should delete the branch's sandbox, got:\n%s", strings.Join(logs(), "\n"))
		}
		if _, err := os.Lstat(filepath.Join(p.Dir, "sandboxes", "fix-login")); !os.IsNotExist(err) {
			t.Fatalf("the sandbox state should be gone (err = %v)", err)
		}
	})

	t.Run("falls back to the active sandbox", func(t *testing.T) {
		newSandboxRepo(t, "workshop.yaml")
		gitenv.CommitFile(t, ".", "README.md", "hi\n")
		fake := fakeworkshop.New(fakeworkshop.WithHostname("dev.box.wp"))

		log, _ := logger()
		if err := Run([]string{"sandbox", "create", "one"}, fake, log); err != nil {
			t.Fatalf("sandbox create: %v", err)
		}
		log, logs := logger()
		if err := Run([]string{"remove"}, fake, log); err != nil {
			t.Fatalf("remove: %v", err)
		}
		if !slices.Contains(logs(), `Deleted sandbox "one".`) {
			t.Fatalf("remove should delete the active sandbox, got:\n%s", strings.Join(logs(), "\n"))
		}
	})

	t.Run("positional count is checked", func(t *testing.T) {
		newSandboxRepo(t, "workshop.yaml")
		log, _ := logger()
		err := Run([]string{"remove", "a", "b"}, fakeworkshop.New(), log)
		if err == nil || err.Error() != "usage: my-workshop remove [NAME] [--force]" {
			t.Fatalf("expected the remove usage error, got: %v", err)
		}
	})
}
