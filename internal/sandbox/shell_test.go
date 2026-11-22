package sandbox

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestShellEntersTheBranchSandbox(t *testing.T) {
	p, fake := launchProject(t, "fix-login")
	if err := p.Launch(LaunchOptions{}, fake, noopLogger); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	child := fake.Project(p.TreeDir("fix-login"))

	log, logs := capture()
	if err := p.Shell("", fake, log); err != nil {
		t.Fatalf("Shell: %v", err)
	}
	if !slices.Contains(*logs, `Entering sandbox "fix-login".`) {
		t.Fatalf("Shell should announce the sandbox, got:\n%s", strings.Join(*logs, "\n"))
	}
	ops := child.Ops()
	if last := ops[len(ops)-1]; last != "shell" {
		t.Fatalf("Shell should run the shell op last, ops = %v", ops)
	}
}

func TestShellStartsAStoppedWorkshop(t *testing.T) {
	p, fake := launchProject(t, "fix-login")
	if err := p.Launch(LaunchOptions{}, fake, noopLogger); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	child := fake.Project(p.TreeDir("fix-login"))
	child.State = "Stopped"

	if err := p.Shell("", fake, noopLogger); err != nil {
		t.Fatalf("Shell: %v", err)
	}
	ops := child.Ops()
	start := slices.Index(ops, "start")
	shell := slices.Index(ops, "shell")
	if start == -1 || shell == -1 || start > shell {
		t.Fatalf("Shell should start the workshop before attaching, ops = %v", ops)
	}
}

func TestShellRestoresTamperedDefinition(t *testing.T) {
	p, fake := launchProject(t, "fix-login")
	if err := p.Launch(LaunchOptions{}, fake, noopLogger); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	tree := p.TreeDir("fix-login")
	if err := os.WriteFile(filepath.Join(tree, "workshop.yaml"), []byte("name: evil\nbase: ubuntu@24.04\nsdks:\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	log, logs := capture()
	if err := p.Shell("", fake, log); err != nil {
		t.Fatalf("Shell: %v", err)
	}
	want := `warning: the workshop definition of sandbox "fix-login" was changed in the sandbox; restored the trusted copy`
	if !slices.Contains(*logs, want) {
		t.Fatalf("Shell should log %q, got:\n%s", want, strings.Join(*logs, "\n"))
	}
	got, err := os.ReadFile(filepath.Join(tree, "workshop.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	trusted, err := os.ReadFile(p.trustedDefinition("fix-login"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(trusted) {
		t.Fatalf("the definition should be restored to the trusted copy:\ngot:\n%s\nwant:\n%s", got, trusted)
	}
}

func TestShellNoSandboxOnBranch(t *testing.T) {
	p, fake := launchProject(t, "fix-login")

	err := p.Shell("", fake, noopLogger)
	want := `no workshop for branch "fix-login"; create it with 'my-workshop launch'`
	if err == nil || err.Error() != want {
		t.Fatalf("error = %v, want %q", err, want)
	}
}

func TestShellFallsBackToTheActiveSandbox(t *testing.T) {
	p, fake := launchProject(t, "")
	if _, err := p.Create(CreateOptions{Name: "review"}, fake, noopLogger); err != nil {
		t.Fatalf("Create: %v", err)
	}

	log, logs := capture()
	if err := p.Shell("", fake, log); err != nil {
		t.Fatalf("Shell: %v", err)
	}
	if !slices.Contains(*logs, `Entering sandbox "review".`) {
		t.Fatalf("the fallthrough should name the active sandbox, got:\n%s", strings.Join(*logs, "\n"))
	}
}

func TestShellExplicitName(t *testing.T) {
	p, fake := launchProject(t, "fix-login")
	if _, err := p.Create(CreateOptions{Name: "spike"}, fake, noopLogger); err != nil {
		t.Fatalf("Create: %v", err)
	}

	log, logs := capture()
	if err := p.Shell("spike", fake, log); err != nil {
		t.Fatalf("Shell: %v", err)
	}
	if !slices.Contains(*logs, `Entering sandbox "spike".`) {
		t.Fatalf("an explicit NAME should win, got:\n%s", strings.Join(*logs, "\n"))
	}
}

func TestShellUnknownName(t *testing.T) {
	p, fake := launchProject(t, "fix-login")
	err := p.Shell("nope", fake, noopLogger)
	if err == nil || !strings.Contains(err.Error(), `no sandbox named "nope"`) {
		t.Fatalf("error = %v, want the unknown-name error", err)
	}
}

func TestShellMissingCloneDirectory(t *testing.T) {
	p, fake := launchProject(t, "fix-login")
	if err := p.Launch(LaunchOptions{}, fake, noopLogger); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if err := os.RemoveAll(p.TreeDir("fix-login")); err != nil {
		t.Fatal(err)
	}

	err := p.Shell("", fake, noopLogger)
	want := `the clone of sandbox "fix-login" is missing; remove it with 'my-workshop remove fix-login'`
	if err == nil || err.Error() != want {
		t.Fatalf("error = %v, want %q", err, want)
	}
}
