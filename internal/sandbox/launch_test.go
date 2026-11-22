package sandbox

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/bjornt/my-workshop/internal/testsupport/fakeworkshop"
	"github.com/bjornt/my-workshop/internal/testsupport/gitenv"
)

// launchProject builds a host repository with a commit to clone, on the named
// branch when it is not empty.
func launchProject(t *testing.T, branch string) (*Project, *fakeworkshop.FakeWorkshop) {
	t.Helper()
	p, fake := newProject(t, true)
	gitenv.CommitFile(t, ".", "README.md", "hi\n")
	if branch != "" {
		gitenv.RunGit(t, ".", "checkout", "-b", branch)
	}
	return p, fake
}

func TestLaunchCreatesBranchSandbox(t *testing.T) {
	p, fake := launchProject(t, "fix-login")
	head := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "HEAD"))

	log, logs := capture()
	if err := p.Launch(LaunchOptions{}, fake, log); err != nil {
		t.Fatalf("Launch: %v", err)
	}

	st, err := p.load("fix-login")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if st.HostBranch != "fix-login" {
		t.Errorf("HostBranch = %q, want fix-login", st.HostBranch)
	}
	if st.BaseRef != "fix-login" {
		t.Errorf("BaseRef = %q, want fix-login", st.BaseRef)
	}
	if st.Base != head {
		t.Errorf("Base = %q, want %q", st.Base, head)
	}
	if active, err := p.active(); err != nil || active != "fix-login" {
		t.Errorf("active = %q (err %v), want fix-login", active, err)
	}

	want := []string{
		"Sandbox fix-login is ready on branch sandbox/fix-login (base " + head[:7] + ").",
		"Enter it with 'my-workshop shell' or 'ssh workshop@dev.box.wp'.",
	}
	for _, w := range want {
		if !slices.Contains(*logs, w) {
			t.Errorf("launch should log %q, got:\n%s", w, strings.Join(*logs, "\n"))
		}
	}
}

func TestLaunchRecordsHostBranchInStateFile(t *testing.T) {
	p, fake := launchProject(t, "fix-login")
	if err := p.Launch(LaunchOptions{}, fake, noopLogger); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(p.stateDir("fix-login"), "state.json"))
	if err != nil {
		t.Fatalf("read state: %v", err)
	}
	if !strings.Contains(string(data), `"host_branch": "fix-login"`) {
		t.Fatalf("state.json should record host_branch, got:\n%s", data)
	}
}

func TestLogReadyOmitsSSHWithoutHostname(t *testing.T) {
	base := strings.Repeat("a", 40)

	log, logs := capture()
	logReady(log, "fix-login", base, "")
	want := []string{
		"Sandbox fix-login is ready on branch sandbox/fix-login (base aaaaaaa).",
		"Enter it with 'my-workshop shell'.",
	}
	if !reflect.DeepEqual(*logs, want) {
		t.Fatalf("logReady = %q, want %q", *logs, want)
	}

	log, logs = capture()
	logReady(log, "fix-login", base, "dev.app-fix-login.wp")
	want = []string{
		"Sandbox fix-login is ready on branch sandbox/fix-login (base aaaaaaa).",
		"Enter it with 'my-workshop shell' or 'ssh workshop@dev.app-fix-login.wp'.",
	}
	if !reflect.DeepEqual(*logs, want) {
		t.Fatalf("logReady = %q, want %q", *logs, want)
	}
}

func TestLaunchRefusesUnbornBranch(t *testing.T) {
	p, fake := newProject(t, false) // unborn main, nothing committed
	log, _ := capture()
	err := p.Launch(LaunchOptions{}, fake, log)
	want := `branch "main" has no commits yet; make the first commit (an empty one works: git commit --allow-empty), then try again`
	if err == nil || err.Error() != want {
		t.Fatalf("Launch error = %v, want %q", err, want)
	}
	if _, statErr := os.Lstat(p.TreeDir("main")); !os.IsNotExist(statErr) {
		t.Fatal("the refusal should not leave a clone behind")
	}
}

func TestLaunchWarnsAboutDirtyHost(t *testing.T) {
	t.Run("clean", func(t *testing.T) {
		p, fake := launchProject(t, "fix-login")
		log, logs := capture()
		if err := p.Launch(LaunchOptions{}, fake, log); err != nil {
			t.Fatalf("Launch: %v", err)
		}
		if slices.ContainsFunc(*logs, func(l string) bool { return strings.HasPrefix(l, "warning:") }) {
			t.Fatalf("a clean host should not warn, got %v", *logs)
		}
	})

	t.Run("one path is singular", func(t *testing.T) {
		p, fake := launchProject(t, "fix-login")
		if err := os.WriteFile("notes.md", []byte("n\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		log, logs := capture()
		if err := p.Launch(LaunchOptions{}, fake, log); err != nil {
			t.Fatalf("Launch: %v", err)
		}
		want := "warning: 1 uncommitted or untracked path in " + p.Repo + " are not in the sandbox; copy them with 'my-workshop changes push [--paths PATH...]'"
		if !slices.Contains(*logs, want) {
			t.Fatalf("launch should log %q, got:\n%s", want, strings.Join(*logs, "\n"))
		}
	})

	t.Run("re-entering still warns", func(t *testing.T) {
		p, fake := launchProject(t, "fix-login")
		log, _ := capture()
		if err := p.Launch(LaunchOptions{}, fake, log); err != nil {
			t.Fatalf("first Launch: %v", err)
		}
		if err := os.WriteFile("notes.md", []byte("n\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		log, logs := capture()
		if err := p.Launch(LaunchOptions{}, fake, log); err != nil {
			t.Fatalf("second Launch: %v", err)
		}
		want := "warning: 1 uncommitted or untracked path in " + p.Repo + " are not in the sandbox; copy them with 'my-workshop changes push [--paths PATH...]'"
		if !slices.Contains(*logs, want) {
			t.Fatalf("re-entering launch should log %q, got:\n%s", want, strings.Join(*logs, "\n"))
		}
	})

	t.Run("three paths are plural", func(t *testing.T) {
		p, fake := launchProject(t, "fix-login")
		for _, name := range []string{"a.txt", "b.txt", "c.txt"} {
			if err := os.WriteFile(name, []byte("x\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		log, logs := capture()
		if err := p.Launch(LaunchOptions{}, fake, log); err != nil {
			t.Fatalf("Launch: %v", err)
		}
		want := "warning: 3 uncommitted or untracked paths in " + p.Repo + " are not in the sandbox; copy them with 'my-workshop changes push [--paths PATH...]'"
		if !slices.Contains(*logs, want) {
			t.Fatalf("launch should log %q, got:\n%s", want, strings.Join(*logs, "\n"))
		}
	})
}

// launchWithAdditions sets up a host additions file and launches, so
// provisioning copies and connections are observable on the fake.
func launchWithAdditions(t *testing.T, branch string) (*Project, *fakeworkshop.FakeWorkshop) {
	t.Helper()
	p, fake := launchProject(t, branch)
	if err := os.WriteFile("workshop.my.yaml", []byte(extraAdditions), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := p.Launch(LaunchOptions{}, fake, noopLogger); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	return p, fake
}

func TestLaunchReenter(t *testing.T) {
	t.Run("does not re-clone and re-runs provisioning", func(t *testing.T) {
		p, fake := launchWithAdditions(t, "fix-login")
		child := fake.Project(p.TreeDir("fix-login"))
		copiesAfterCreate := len(child.Copies)
		connsAfterCreate := len(child.Connections)

		log, logs := capture()
		if err := p.Launch(LaunchOptions{}, fake, log); err != nil {
			t.Fatalf("re-enter: %v", err)
		}
		if slices.ContainsFunc(*logs, func(l string) bool { return strings.HasPrefix(l, "Cloning ") }) {
			t.Fatalf("a re-entry must not re-clone, got:\n%s", strings.Join(*logs, "\n"))
		}
		if len(child.Copies) <= copiesAfterCreate || len(child.Connections) <= connsAfterCreate {
			t.Errorf("re-entry should re-run provisioning, copies %d→%d, connections %d→%d",
				copiesAfterCreate, len(child.Copies), connsAfterCreate, len(child.Connections))
		}
		if !slices.ContainsFunc(*logs, func(l string) bool { return strings.HasPrefix(l, "Sandbox fix-login is ready") }) {
			t.Errorf("re-entry should print the ready line, got:\n%s", strings.Join(*logs, "\n"))
		}
	})

	t.Run("starts a Stopped workshop before provisioning", func(t *testing.T) {
		p, fake := launchWithAdditions(t, "fix-login")
		child := fake.Project(p.TreeDir("fix-login"))
		child.State = "Stopped"
		copiesBefore := len(child.Copies)

		if err := p.Launch(LaunchOptions{}, fake, noopLogger); err != nil {
			t.Fatalf("re-enter: %v", err)
		}
		ops := child.Ops()
		start := slices.Index(ops, "start")
		if start == -1 {
			t.Fatalf("the stopped workshop should be started, ops = %v", ops)
		}
		if len(child.Copies) <= copiesBefore {
			t.Errorf("provisioning should run after the start, copies %d→%d", copiesBefore, len(child.Copies))
		}
		lastCopy := -1
		for i, op := range ops {
			if op == "copy_to" {
				lastCopy = i
			}
		}
		if lastCopy < start {
			t.Fatalf("the re-run copies must follow the start, ops = %v", ops)
		}
	})

	t.Run("launches an Off workshop", func(t *testing.T) {
		p, fake := launchWithAdditions(t, "fix-login")
		child := fake.Project(p.TreeDir("fix-login"))
		child.State = "Off"

		if err := p.Launch(LaunchOptions{}, fake, noopLogger); err != nil {
			t.Fatalf("re-enter: %v", err)
		}
		if !slices.Contains(child.Ops(), "launch") {
			t.Fatalf("an Off workshop should be launched, ops = %v", child.Ops())
		}
	})
}

func TestLaunchAdoptsUntiedSandbox(t *testing.T) {
	p, fake := launchProject(t, "fix-login")
	if _, err := p.Create(CreateOptions{Name: "fix-login"}, fake, noopLogger); err != nil {
		t.Fatalf("Create: %v", err)
	}

	log, logs := capture()
	if err := p.Launch(LaunchOptions{}, fake, log); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	st, err := p.load("fix-login")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if st.HostBranch != "fix-login" {
		t.Errorf("HostBranch = %q, want fix-login after adoption", st.HostBranch)
	}
	if !slices.Contains(*logs, `Sandbox "fix-login" is now tied to branch "fix-login".`) {
		t.Fatalf("adoption should be logged, got:\n%s", strings.Join(*logs, "\n"))
	}
}

func TestLaunchCollisionNamesBothBranches(t *testing.T) {
	p, fake := launchProject(t, "")
	if _, err := p.Create(CreateOptions{Name: "feature-x", HostBranch: "feature-x"}, fake, noopLogger); err != nil {
		t.Fatalf("Create: %v", err)
	}
	gitenv.RunGit(t, ".", "checkout", "-b", "feature/x")

	err := p.Launch(LaunchOptions{}, fake, noopLogger)
	want := `cannot launch: branch "feature/x" derives the sandbox name "feature-x", but that sandbox belongs to branch "feature-x"; name yours with 'my-workshop launch --name NAME'`
	if err == nil || err.Error() != want {
		t.Fatalf("error = %v, want %q", err, want)
	}
}

func TestLaunchNameUntiesFromBranch(t *testing.T) {
	p, fake := launchProject(t, "fix-login")
	if err := p.Launch(LaunchOptions{Name: "spike"}, fake, noopLogger); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	st, err := p.load("spike")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if st.HostBranch != "" {
		t.Errorf("--name should leave HostBranch empty, got %q", st.HostBranch)
	}
}

func TestLaunchFromRemoteTrackingRef(t *testing.T) {
	p, fake := launchProject(t, "fix-login")
	head := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "HEAD"))
	gitenv.RunGit(t, ".", "update-ref", "refs/remotes/origin/main", head)

	if err := p.Launch(LaunchOptions{From: "origin/main"}, fake, noopLogger); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	st, err := p.load("fix-login")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if st.BaseRef != "origin/main" {
		t.Errorf("BaseRef = %q, want origin/main", st.BaseRef)
	}
	if st.HostBranch != "fix-login" {
		t.Errorf("HostBranch = %q, want fix-login", st.HostBranch)
	}
}

func TestLaunchDetachedHead(t *testing.T) {
	p, fake := launchProject(t, "")
	gitenv.RunGit(t, ".", "checkout", "--detach", "HEAD")

	err := p.Launch(LaunchOptions{}, fake, noopLogger)
	want := "cannot launch: HEAD is detached, so no branch gives the sandbox a name; name one with 'my-workshop launch --name NAME'"
	if err == nil || err.Error() != want {
		t.Fatalf("error = %v, want %q", err, want)
	}

	if err := p.Launch(LaunchOptions{Name: "spike"}, fake, noopLogger); err != nil {
		t.Fatalf("Launch --name on detached HEAD: %v", err)
	}
	if _, err := p.load("spike"); err != nil {
		t.Fatalf("load spike: %v", err)
	}
}

func TestLaunchRefusesFromOnExistingSandbox(t *testing.T) {
	p, fake := launchProject(t, "fix-login")
	if err := p.Launch(LaunchOptions{}, fake, noopLogger); err != nil {
		t.Fatalf("Launch: %v", err)
	}

	for _, opts := range []LaunchOptions{{From: "HEAD"}, {Base: "alpine@3.20"}} {
		err := p.Launch(opts, fake, noopLogger)
		want := `sandbox "fix-login" already exists; --from and --base apply only when creating it`
		if err == nil || err.Error() != want {
			t.Fatalf("Launch(%+v) error = %v, want %q", opts, err, want)
		}
	}
}

func TestLaunchMissingCloneDirectory(t *testing.T) {
	p, fake := launchProject(t, "fix-login")
	if err := p.Launch(LaunchOptions{}, fake, noopLogger); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if err := os.RemoveAll(p.TreeDir("fix-login")); err != nil {
		t.Fatal(err)
	}

	err := p.Launch(LaunchOptions{}, fake, noopLogger)
	want := `the clone of sandbox "fix-login" is missing; remove it with 'my-workshop remove fix-login' and launch again`
	if err == nil || err.Error() != want {
		t.Fatalf("error = %v, want %q", err, want)
	}
}
