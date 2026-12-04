package cli

import (
	"errors"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/bjornt/my-workshop/internal/sandbox"
	"github.com/bjornt/my-workshop/internal/testsupport/fakeworkshop"
	"github.com/bjornt/my-workshop/internal/testsupport/gitenv"
	"github.com/bjornt/my-workshop/internal/yamlconfig"
)

func logger() (yamlconfig.Logger, func() []string) {
	var logs []string
	return yamlconfig.Logger(func(msg string) { logs = append(logs, msg) }),
		func() []string { return logs }
}

func TestParseArgsMapsBaseAndPositional(t *testing.T) {
	args, err := ParseArgs([]string{"--base", "custom:img", "target.yaml"})
	if err != nil {
		t.Fatalf("ParseArgs: %v", err)
	}
	if args.Base != "custom:img" {
		t.Errorf("Base = %q, want %q", args.Base, "custom:img")
	}
	if args.YAML != "target.yaml" {
		t.Errorf("YAML = %q, want %q", args.YAML, "target.yaml")
	}
}

func TestParseArgsRevertIsABoolSwitch(t *testing.T) {
	args, err := ParseArgs([]string{"--revert", "target.yaml"})
	if err != nil {
		t.Fatalf("ParseArgs: %v", err)
	}
	if !args.Revert {
		t.Errorf("Revert = false, want true")
	}
	if args.YAML != "target.yaml" {
		t.Errorf("YAML = %q, want %q", args.YAML, "target.yaml")
	}
}

func TestParseArgsRevertAfterPositional(t *testing.T) {
	args, err := ParseArgs([]string{"target.yaml", "--revert"})
	if err != nil {
		t.Fatalf("ParseArgs: %v", err)
	}
	if !args.Revert {
		t.Errorf("Revert = false, want true when flag follows positional")
	}
	if args.YAML != "target.yaml" {
		t.Errorf("YAML = %q, want %q", args.YAML, "target.yaml")
	}
}

func TestMainNoAdditionsIsNoopOnProvision(t *testing.T) {
	repo := gitenv.NewRepo(t)
	log, logs := logger()
	fake := fakeworkshop.New(fakeworkshop.WithHostname("dev-box"))

	if err := Run([]string{"workshop.yaml"}, fake, log); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if _, err := os.Stat("workshop.yaml"); err != nil {
		t.Fatalf("workshop.yaml should exist: %v", err)
	}

	exclude := gitenv.ExcludeLines(repo)
	if !slices.Contains(exclude, "/workshop.yaml") {
		t.Errorf("exclude lines should contain /workshop.yaml, got %v", exclude)
	}

	ops := fake.Ops()
	if len(ops) < 2 || ops[0] != "launch" || ops[1] != "info" {
		t.Errorf("ops[:2] = %v, want [launch info]", ops)
	}
	if len(fake.Copies) != 0 {
		t.Errorf("Copies = %v, want empty", fake.Copies)
	}
	if len(fake.Connections) != 0 {
		t.Errorf("Connections = %v, want empty", fake.Connections)
	}

	out := strings.Join(logs(), "\n")
	if !strings.Contains(out, "No additions config found") {
		t.Errorf("log should contain 'No additions config found', got:\n%s", out)
	}
	if !strings.Contains(out, "ssh workshop@") {
		t.Errorf("log should contain 'ssh workshop@', got:\n%s", out)
	}
}

func TestMainFallsBackToIPWhenNoHostname(t *testing.T) {
	gitenv.NewRepo(t)
	log, logs := logger()

	if err := Run([]string{"workshop.yaml"}, fakeworkshop.New(), log); err != nil {
		t.Fatalf("Run: %v", err)
	}

	out := strings.Join(logs(), "\n")
	if !strings.Contains(out, "ssh workshop@10.0.0.5") {
		t.Errorf("log should contain 'ssh workshop@10.0.0.5', got:\n%s", out)
	}
}

func TestMainRevertDoesNotProvision(t *testing.T) {
	repo := gitenv.NewRepo(t)
	setupLog, _ := logger()
	setupFake := fakeworkshop.New(fakeworkshop.WithHostname("dev-box"))
	if err := Run([]string{"workshop.yaml"}, setupFake, setupLog); err != nil {
		t.Fatalf("setup Run: %v", err)
	}
	if !slices.Contains(gitenv.ExcludeLines(repo), "/workshop.yaml") {
		t.Fatalf("setup run should hide workshop.yaml")
	}

	log, logs := logger()
	fake := fakeworkshop.New(fakeworkshop.WithHostname("dev-box"))
	if err := Run([]string{"workshop.yaml", "--revert"}, fake, log); err != nil {
		t.Fatalf("revert Run: %v", err)
	}

	if len(fake.Calls) != 0 {
		t.Errorf("fake.Calls = %v, want empty (backend untouched)", fake.Calls)
	}

	out := strings.Join(logs(), "\n")
	if strings.Contains(out, "ssh workshop@") {
		t.Errorf("revert should not print ssh hint, got:\n%s", out)
	}
	if slices.Contains(gitenv.ExcludeLines(repo), "/workshop.yaml") {
		t.Errorf("workshop.yaml should be unhidden after revert")
	}
}

func TestMainRevertUnhidesAdditionsFileToo(t *testing.T) {
	repo := gitenv.NewRepo(t)
	if err := os.WriteFile("workshop.my.yaml", []byte("base: x\n"), 0o644); err != nil {
		t.Fatalf("write additions: %v", err)
	}

	setupLog, _ := logger()
	setupFake := fakeworkshop.New(fakeworkshop.WithHostname("dev-box"))
	if err := Run([]string{"workshop.yaml"}, setupFake, setupLog); err != nil {
		t.Fatalf("setup Run: %v", err)
	}
	exclude := gitenv.ExcludeLines(repo)
	if !slices.Contains(exclude, "/workshop.yaml") || !slices.Contains(exclude, "/workshop.my.yaml") {
		t.Fatalf("setup should hide both YAML files, got %v", exclude)
	}

	log, _ := logger()
	if err := Run([]string{"workshop.yaml", "--revert"}, fakeworkshop.New(), log); err != nil {
		t.Fatalf("revert Run: %v", err)
	}

	exclude = gitenv.ExcludeLines(repo)
	if slices.Contains(exclude, "/workshop.yaml") {
		t.Errorf("workshop.yaml should be unhidden after revert")
	}
	if slices.Contains(exclude, "/workshop.my.yaml") {
		t.Errorf("workshop.my.yaml should be unhidden after revert")
	}
}

func TestMainHonoursExplicitPath(t *testing.T) {
	gitenv.NewRepo(t)
	log, _ := logger()

	if err := Run([]string{"custom.yaml"}, fakeworkshop.New(fakeworkshop.WithHostname("dev-box")), log); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if _, err := os.Stat("custom.yaml"); err != nil {
		t.Errorf("custom.yaml should exist: %v", err)
	}
	if _, err := os.Stat("workshop.yaml"); !os.IsNotExist(err) {
		t.Errorf("workshop.yaml should not exist")
	}
}

func TestMainWithLocalAdditionsUsesCustomConfig(t *testing.T) {
	repo := gitenv.NewRepo(t)
	additions := "base: alpine@3.20\n" +
		"sdks:\n" +
		"  - name: custom-sdk\n" +
		"    plugs:\n" +
		"      my-plug:\n" +
		"        interface: tunnel\n" +
		"        endpoint: localhost:9000\n" +
		"\n" +
		"provision:\n" +
		"  copy:\n" +
		"    - source: ~/mydata\n" +
		"      target: omp:omp-home\n" +
		"  connect:\n" +
		"    - plug: omp:pi-auth-gateway\n" +
		"      slot: system:pi-auth-gateway\n"
	if err := os.WriteFile("workshop.my.yaml", []byte(additions), 0o644); err != nil {
		t.Fatalf("write additions: %v", err)
	}

	fake := fakeworkshop.New(fakeworkshop.WithHostname("dev-box"))
	log, logs := logger()

	if err := Run([]string{"workshop.yaml"}, fake, log); err != nil {
		t.Fatalf("Run: %v", err)
	}

	out := strings.Join(logs(), "\n")
	if !strings.Contains(out, "Using additions config") {
		t.Errorf("log should contain 'Using additions config', got:\n%s", out)
	}
	if !strings.Contains(out, "workshop.my.yaml") {
		t.Errorf("log should contain 'workshop.my.yaml', got:\n%s", out)
	}

	exclude := gitenv.ExcludeLines(repo)
	if !slices.Contains(exclude, "/workshop.yaml") {
		t.Errorf("workshop.yaml should be excluded, got %v", exclude)
	}
	if !slices.Contains(exclude, "/workshop.my.yaml") {
		t.Errorf("workshop.my.yaml should be excluded, got %v", exclude)
	}

	text, err := os.ReadFile("workshop.yaml")
	if err != nil {
		t.Fatalf("read workshop.yaml: %v", err)
	}
	yaml := string(text)
	if !strings.Contains(yaml, "custom-sdk") {
		t.Errorf("workshop.yaml should contain custom-sdk, got:\n%s", yaml)
	}
	if !strings.Contains(yaml, "base: alpine@3.20") {
		t.Errorf("workshop.yaml should contain alpine base, got:\n%s", yaml)
	}

	// Mirror Python's os.path.expanduser for the source path.
	wantSource := filepath.Join(os.Getenv("HOME"), "mydata")
	wantCopies := [][2]string{{wantSource, "/home/workshop/.omp"}}
	if !reflect.DeepEqual(fake.Copies, wantCopies) {
		t.Errorf("Copies = %v, want %v", fake.Copies, wantCopies)
	}

	wantConnections := [][2]string{{"dev/omp:pi-auth-gateway", "dev/system:pi-auth-gateway"}}
	if !reflect.DeepEqual(fake.Connections, wantConnections) {
		t.Errorf("Connections = %v, want %v", fake.Connections, wantConnections)
	}
}

func TestParseArgsHelp(t *testing.T) {
	_, err := ParseArgs([]string{"--help"})
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp, got %v", err)
	}
}

func TestParseArgsUnknownFlag(t *testing.T) {
	_, err := ParseArgs([]string{"--unknown-flag"})
	if err == nil {
		t.Fatal("expected error for unknown flag")
	}
	if !strings.Contains(err.Error(), "usage:") {
		t.Errorf("error should contain usage, got: %s", err.Error())
	}
}

func TestParseArgsBaseAfterPositional(t *testing.T) {
	args, err := ParseArgs([]string{"target.yaml", "--base", "custom:img"})
	if err != nil {
		t.Fatalf("ParseArgs: %v", err)
	}
	if args.Base != "custom:img" {
		t.Errorf("Base = %q, want custom:img", args.Base)
	}
	if args.YAML != "target.yaml" {
		t.Errorf("YAML = %q, want target.yaml", args.YAML)
	}
}

func TestRunFindYAMLMultipleCandidates(t *testing.T) {
	gitenv.NewTmp(t)
	if err := os.MkdirAll(".workshop", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(".workshop", "one.yaml"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(".workshop", "two.yml"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	log, _ := logger()
	err := Run([]string{}, fakeworkshop.New(), log)
	if err == nil {
		t.Fatal("expected error for multiple .workshop candidates")
	}
}

func TestRunEnsureYAMLError(t *testing.T) {
	gitenv.NewTmp(t)
	if err := os.Mkdir("workshop.yaml", 0o755); err != nil {
		t.Fatal(err)
	}

	log, _ := logger()
	err := Run([]string{}, fakeworkshop.New(), log)
	if err == nil {
		t.Fatal("expected error when workshop.yaml is a directory")
	}
}

func TestRunNilBackendUsesRealWorkshopAndReturnsError(t *testing.T) {
	gitenv.NewTmp(t)
	t.Setenv("PATH", "")

	log, _ := logger()
	err := Run([]string{"workshop.yaml"}, nil, log)
	if err == nil {
		t.Fatal("expected error when real workshop binary is unavailable")
	}
}

func TestRunReturnsParseArgsError(t *testing.T) {
	gitenv.NewTmp(t)
	log, _ := logger()
	err := Run([]string{"--not-a-flag"}, fakeworkshop.New(), log)
	if err == nil {
		t.Fatal("expected error from invalid flag")
	}
}

// newSandboxRepo builds a host repository, chdirs into it, and isolates the
// data and home directories for sandbox commands.
func newSandboxRepo(t *testing.T, defPath string) string {
	t.Helper()
	repo := gitenv.NewRepo(t)
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	if defPath != "" {
		gitenv.CommitFile(t, repo, defPath, "name: dev\nbase: ubuntu@24.04\nsdks:\n")
	}
	return repo
}

func TestBareRunWarnsAboutDeprecation(t *testing.T) {
	t.Run("normal run", func(t *testing.T) {
		newSandboxRepo(t, "workshop.yaml")
		log, logs := logger()
		if err := Run([]string{"workshop.yaml"}, fakeworkshop.New(fakeworkshop.WithHostname("dev-box")), log); err != nil {
			t.Fatalf("Run: %v", err)
		}
		if !slices.ContainsFunc(logs(), func(l string) bool {
			return strings.Contains(l, "deprecated; use 'my-workshop launch' to work in an isolated sandbox instead.")
		}) {
			t.Fatalf("logs should contain the deprecation warning, got %v", logs())
		}
	})

	t.Run("revert run", func(t *testing.T) {
		newSandboxRepo(t, "workshop.yaml")
		log, logs := logger()
		if err := Run([]string{"workshop.yaml", "--revert"}, fakeworkshop.New(), log); err != nil {
			t.Fatalf("Run: %v", err)
		}
		if !slices.ContainsFunc(logs(), func(l string) bool {
			return strings.Contains(l, "deprecated; use 'my-workshop launch' to work in an isolated sandbox instead.")
		}) {
			t.Fatalf("logs should contain the deprecation warning, got %v", logs())
		}
	})

	t.Run("help prints no warning", func(t *testing.T) {
		newSandboxRepo(t, "workshop.yaml")
		log, logs := logger()
		if err := Run([]string{"--help"}, fakeworkshop.New(), log); err != nil {
			t.Fatalf("Run --help: %v", err)
		}
		for _, l := range logs() {
			if strings.Contains(l, "deprecated") {
				t.Fatalf("--help should not warn, got %v", logs())
			}
		}
	})
}

func TestChangesDispatch(t *testing.T) {
	t.Run("no args shows usage", func(t *testing.T) {
		newSandboxRepo(t, "workshop.yaml")
		log, _ := logger()
		err := Run([]string{"changes"}, fakeworkshop.New(), log)
		if err == nil || !strings.Contains(err.Error(), "usage: my-workshop changes") {
			t.Fatalf("error should contain the changes usage, got: %v", err)
		}
	})

	t.Run("help prints usage and succeeds", func(t *testing.T) {
		newSandboxRepo(t, "workshop.yaml")
		log, _ := logger()
		if err := Run([]string{"changes", "--help"}, fakeworkshop.New(), log); err != nil {
			t.Fatalf("changes --help: %v", err)
		}
	})

	t.Run("unknown command", func(t *testing.T) {
		newSandboxRepo(t, "workshop.yaml")
		log, _ := logger()
		err := Run([]string{"changes", "bogus"}, fakeworkshop.New(), log)
		if err == nil || !strings.Contains(err.Error(), `unknown changes command "bogus"`) {
			t.Fatalf("error should report the unknown command, got: %v", err)
		}
	})

	t.Run("too many positionals", func(t *testing.T) {
		newSandboxRepo(t, "workshop.yaml")
		log, _ := logger()
		err := Run([]string{"changes", "pull", "a", "b"}, fakeworkshop.New(), log)
		if err == nil || !strings.Contains(err.Error(), "usage: my-workshop changes pull") {
			t.Fatalf("error should contain the pull usage, got: %v", err)
		}
	})

	t.Run("no args lists push", func(t *testing.T) {
		newSandboxRepo(t, "workshop.yaml")
		log, _ := logger()
		err := Run([]string{"changes"}, fakeworkshop.New(), log)
		if err == nil || !strings.Contains(err.Error(), "push [NAME [REF...]]") {
			t.Fatalf("error should list the push synopsis, got: %v", err)
		}
	})

	t.Run("push help prints usage and succeeds", func(t *testing.T) {
		newSandboxRepo(t, "workshop.yaml")
		log, _ := logger()
		if err := Run([]string{"changes", "push", "--help"}, fakeworkshop.New(), log); err != nil {
			t.Fatalf("changes push --help: %v", err)
		}
	})

	t.Run("no-integrate tombstone", func(t *testing.T) {
		newSandboxRepo(t, "workshop.yaml")
		log, _ := logger()
		err := Run([]string{"changes", "pull", "one", "--no-integrate"}, fakeworkshop.New(), log)
		if err == nil || err.Error() != "'--no-integrate' was replaced by 'my-workshop changes fetch'" {
			t.Fatalf("expected the tombstone, got: %v", err)
		}
	})

	t.Run("force and re-sign conflict", func(t *testing.T) {
		newSandboxRepo(t, "workshop.yaml")
		log, _ := logger()
		err := Run([]string{"changes", "pull", "one", "--force", "--re-sign"}, fakeworkshop.New(), log)
		if err == nil || err.Error() != "--force and --re-sign cannot be used together" {
			t.Fatalf("expected the conflict error, got: %v", err)
		}
	})

	t.Run("re-sign and paths conflict", func(t *testing.T) {
		newSandboxRepo(t, "workshop.yaml")
		log, _ := logger()
		err := Run([]string{"changes", "pull", "one", "--re-sign", "--paths", "foo"}, fakeworkshop.New(), log)
		if err == nil || err.Error() != "--re-sign and --paths cannot be used together" {
			t.Fatalf("expected the conflict error, got: %v", err)
		}
	})

	t.Run("no-fetch and paths conflict", func(t *testing.T) {
		newSandboxRepo(t, "workshop.yaml")
		log, _ := logger()
		err := Run([]string{"changes", "pull", "one", "--no-fetch", "--paths"}, fakeworkshop.New(), log)
		if err == nil || err.Error() != "--no-fetch and --paths cannot be used together" {
			t.Fatalf("expected the conflict error, got: %v", err)
		}
	})
}

func TestGitTombstones(t *testing.T) {
	newSandboxRepo(t, "workshop.yaml")
	for _, tc := range []struct {
		name string
		argv []string
		want string
	}{
		{"bare", []string{"git"}, "'my-workshop git' was replaced by 'my-workshop changes'; use 'changes pull' and 'changes push'"},
		{"fetch", []string{"git", "fetch"}, "'my-workshop git fetch' was replaced by 'my-workshop changes fetch'"},
		{"push", []string{"git", "push", "one"}, "'my-workshop git push' was replaced by 'my-workshop changes push'"},
		{"other", []string{"git", "bogus"}, "'my-workshop git' was replaced by 'my-workshop changes'; use 'changes pull' and 'changes push'"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			log, _ := logger()
			err := Run(tc.argv, fakeworkshop.New(), log)
			if err == nil || err.Error() != tc.want {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestChangesPullEndToEnd(t *testing.T) {
	newSandboxRepo(t, "workshop.yaml")
	gitenv.CommitFile(t, ".", "README.md", "hi\n") // the base needs a parent for the incremental bundle
	fake := fakeworkshop.New(fakeworkshop.WithHostname("dev.box.wp"))

	log, _ := logger()
	if err := Run([]string{"launch"}, fake, log); err != nil {
		t.Fatalf("launch: %v", err)
	}

	p, err := sandbox.OpenProject(".")
	if err != nil {
		t.Fatalf("OpenProject: %v", err)
	}
	tree := p.TreeDir("main")
	if err := os.WriteFile(filepath.Join(tree, "a.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitenv.RunGit(t, tree, "-c", "user.name=Dev", "-c", "user.email=dev@example.com", "add", "--", "a.txt")
	gitenv.RunGit(t, tree, "-c", "user.name=Dev", "-c", "user.email=dev@example.com", "commit", "-m", "a")

	log, logs := logger()
	if err := Run([]string{"changes", "pull"}, fake, log); err != nil {
		t.Fatalf("changes pull: %v", err)
	}
	if !slices.ContainsFunc(logs(), func(l string) bool { return strings.HasPrefix(l, "Fetched sandbox main") }) {
		t.Fatalf("logs should contain the fetch report, got %v", logs())
	}
	treeHead := strings.TrimSpace(gitenv.RunGit(t, tree, "rev-parse", "HEAD"))
	if got := strings.TrimSpace(gitenv.RunGit(t, p.EscrowDir("main"), "rev-parse", "sandbox/main")); got != treeHead {
		t.Fatalf("escrow tip = %q, want tree HEAD %q", got, treeHead)
	}
	if !slices.ContainsFunc(logs(), func(l string) bool { return strings.HasPrefix(l, "Integrated into main: fast-forwarded to ") }) {
		t.Fatalf("logs should contain the integrate line, got %v", logs())
	}
	if got := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "main")); got != treeHead {
		t.Fatalf("host main = %q, want tree HEAD %q", got, treeHead)
	}
}

func TestChangesPullNoFetch(t *testing.T) {
	newSandboxRepo(t, "workshop.yaml")
	gitenv.CommitFile(t, ".", "README.md", "hi\n") // the base needs a parent for the incremental bundle
	fake := fakeworkshop.New(fakeworkshop.WithHostname("dev.box.wp"))

	log, _ := logger()
	if err := Run([]string{"launch"}, fake, log); err != nil {
		t.Fatalf("launch: %v", err)
	}

	p, err := sandbox.OpenProject(".")
	if err != nil {
		t.Fatalf("OpenProject: %v", err)
	}
	tree := p.TreeDir("main")
	commitInTree := func(name, content, msg string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(tree, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		gitenv.RunGit(t, tree, "-c", "user.name=Dev", "-c", "user.email=dev@example.com", "add", "--", name)
		gitenv.RunGit(t, tree, "-c", "user.name=Dev", "-c", "user.email=dev@example.com", "commit", "-m", msg)
	}
	commitInTree("a.txt", "a\n", "a")

	if err := Run([]string{"changes", "fetch", "main"}, fake, log); err != nil {
		t.Fatalf("changes fetch: %v", err)
	}
	firstTip := strings.TrimSpace(gitenv.RunGit(t, tree, "rev-parse", "sandbox/main"))

	// The agent keeps working after the fetch.
	commitInTree("b.txt", "b\n", "b")

	log, logs := logger()
	if err := Run([]string{"changes", "pull", "main", "--no-fetch"}, fake, log); err != nil {
		t.Fatalf("changes pull --no-fetch: %v", err)
	}
	if got := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "main")); got != firstTip {
		t.Fatalf("host main = %q, want the fetched tip %q, not the later commit", got, firstTip)
	}
	if slices.ContainsFunc(logs(), func(l string) bool { return strings.Contains(l, "Bundling") }) {
		t.Fatalf("a --no-fetch pull should not bundle, got %v", logs())
	}
}

func TestChangesFetchPrintsOnlyEscrowPath(t *testing.T) {
	newSandboxRepo(t, "workshop.yaml")
	gitenv.CommitFile(t, ".", "README.md", "hi\n") // the base needs a parent for the incremental bundle
	fake := fakeworkshop.New(fakeworkshop.WithHostname("dev.box.wp"))

	log, _ := logger()
	if err := Run([]string{"launch"}, fake, log); err != nil {
		t.Fatalf("launch: %v", err)
	}

	p, err := sandbox.OpenProject(".")
	if err != nil {
		t.Fatalf("OpenProject: %v", err)
	}
	tree := p.TreeDir("main")
	if err := os.WriteFile(filepath.Join(tree, "a.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitenv.RunGit(t, tree, "-c", "user.name=Dev", "-c", "user.email=dev@example.com", "add", "--", "a.txt")
	gitenv.RunGit(t, tree, "-c", "user.name=Dev", "-c", "user.email=dev@example.com", "commit", "-m", "a")
	tip := strings.TrimSpace(gitenv.RunGit(t, tree, "rev-parse", "sandbox/main"))

	log, logs := logger()
	if err := Run([]string{"changes", "fetch", "main"}, fake, log); err != nil {
		t.Fatalf("changes fetch: %v", err)
	}
	if got := logs(); !reflect.DeepEqual(got, []string{p.EscrowDir("main")}) {
		t.Fatalf("logs = %v, want exactly the escrow path", got)
	}
	if got := strings.TrimSpace(gitenv.RunGit(t, p.EscrowDir("main"), "rev-parse", "sandbox/main")); got != tip {
		t.Fatalf("escrow tip = %q, want tree HEAD %q", got, tip)
	}
}

func TestChangesPushEndToEnd(t *testing.T) {
	newSandboxRepo(t, "workshop.yaml")
	gitenv.CommitFile(t, ".", "README.md", "hi\n") // the base needs a parent for the incremental bundle
	fake := fakeworkshop.New(fakeworkshop.WithHostname("dev.box.wp"))

	log, _ := logger()
	if err := Run([]string{"sandbox", "create", "fix", "--from", "HEAD"}, fake, log); err != nil {
		t.Fatalf("sandbox create: %v", err)
	}

	p, err := sandbox.OpenProject(".")
	if err != nil {
		t.Fatalf("OpenProject: %v", err)
	}
	tree := p.TreeDir("fix")

	gitenv.CommitFile(t, ".", "host.txt", "host\n")
	log, logs := logger()
	if err := Run([]string{"changes", "push", "fix"}, fake, log); err != nil {
		t.Fatalf("changes push: %v", err)
	}
	if !slices.ContainsFunc(logs(), func(l string) bool { return strings.HasPrefix(l, "Pushed to sandbox fix") }) {
		t.Fatalf("logs should contain the push report, got %v", logs())
	}
	hostMain := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "main"))
	if got := strings.TrimSpace(gitenv.RunGit(t, tree, "rev-parse", "refs/remotes/host/main")); got != hostMain {
		t.Fatalf("clone refs/remotes/host/main = %q, want host main %q", got, hostMain)
	}

	gitenv.RunGit(t, ".", "checkout", "-b", "feature")
	gitenv.CommitFile(t, ".", "f.txt", "f\n")
	gitenv.RunGit(t, ".", "checkout", "main")
	log, _ = logger()
	if err := Run([]string{"changes", "push", "fix", "feature", "refs/heads/feature"}, fake, log); err != nil {
		t.Fatalf("changes push feature: %v", err)
	}
	hostFeature := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "feature"))
	if got := strings.TrimSpace(gitenv.RunGit(t, tree, "rev-parse", "refs/remotes/host/feature")); got != hostFeature {
		t.Fatalf("clone refs/remotes/host/feature = %q, want host feature %q", got, hostFeature)
	}
}

func TestChangesPathsAndTombstoneChecks(t *testing.T) {
	t.Run("push --force without --paths is a full push", func(t *testing.T) {
		newSandboxRepo(t, "workshop.yaml")
		gitenv.CommitFile(t, ".", "README.md", "hi\n") // the base needs a parent for the incremental bundle
		fake := fakeworkshop.New(fakeworkshop.WithHostname("dev.box.wp"))
		log, _ := logger()
		if err := Run([]string{"sandbox", "create", "fix"}, fake, log); err != nil {
			t.Fatalf("sandbox create: %v", err)
		}
		gitenv.CommitFile(t, ".", "host.txt", "host\n")
		log, _ = logger()
		if err := Run([]string{"changes", "push", "fix", "--force"}, fake, log); err != nil {
			t.Fatalf("--force without --paths should be a full push: %v", err)
		}
	})

	t.Run("push with branches and --paths", func(t *testing.T) {
		newSandboxRepo(t, "workshop.yaml")
		log, _ := logger()
		err := Run([]string{"changes", "push", "one", "main", "--paths"}, fakeworkshop.New(), log)
		if err == nil || !strings.Contains(err.Error(), "my-workshop changes push [NAME] --paths [--force] [PATH...]") {
			t.Fatalf("error should show the paths push usage, got: %v", err)
		}
	})

	t.Run("pull with two names before --paths", func(t *testing.T) {
		newSandboxRepo(t, "workshop.yaml")
		log, _ := logger()
		err := Run([]string{"changes", "pull", "a", "b", "--paths"}, fakeworkshop.New(), log)
		if err == nil || !strings.Contains(err.Error(), "usage: my-workshop changes pull") {
			t.Fatalf("error should show the pull usage, got: %v", err)
		}
	})

	t.Run("pull --paths with an escaping PATH", func(t *testing.T) {
		newSandboxRepo(t, "workshop.yaml")
		log, _ := logger()
		err := Run([]string{"changes", "pull", "--paths", "../x"}, fakeworkshop.New(), log)
		if err == nil || !strings.Contains(err.Error(), "must be relative to the top level of the repository") {
			t.Fatalf("error should reject the PATH, got: %v", err)
		}
	})

	t.Run("commits-only combines with paths as an error", func(t *testing.T) {
		newSandboxRepo(t, "workshop.yaml")
		log, _ := logger()
		err := Run([]string{"changes", "pull", "--commits-only", "--paths", "docs"}, fakeworkshop.New(), log)
		if err == nil || err.Error() != "--commits-only and --paths cannot be used together" {
			t.Fatalf("expected the conflict error, got: %v", err)
		}
	})

	t.Run("pull --help succeeds", func(t *testing.T) {
		newSandboxRepo(t, "workshop.yaml")
		log, _ := logger()
		if err := Run([]string{"changes", "pull", "--help"}, fakeworkshop.New(), log); err != nil {
			t.Fatalf("changes pull --help: %v", err)
		}
	})
}

func TestUntrackedTombstone(t *testing.T) {
	newSandboxRepo(t, "workshop.yaml")
	log, _ := logger()
	want := "'--untracked' was replaced by working state: 'changes pull' and 'changes push' move staged edits, unstaged edits, and untracked files by default; use '--paths PATH...' to move only named untracked files"
	for _, argv := range [][]string{
		{"changes", "pull", "--untracked"},
		{"changes", "push", "-untracked", "docs"},
	} {
		err := Run(argv, fakeworkshop.New(), log)
		if err == nil || err.Error() != want {
			t.Fatalf("argv %v: error = %v, want %q", argv, err, want)
		}
	}
}

func TestChangesPathsRoundTrip(t *testing.T) {
	newSandboxRepo(t, "workshop.yaml")
	gitenv.CommitFile(t, ".", "README.md", "hi\n")
	fake := fakeworkshop.New(fakeworkshop.WithHostname("dev.box.wp"))

	log, _ := logger()
	if err := Run([]string{"sandbox", "create", "fix"}, fake, log); err != nil {
		t.Fatalf("sandbox create: %v", err)
	}

	writeFileUntracked(t, "epics/e/changes/c/SPEC.md", "host spec\n")
	log, _ = logger()
	if err := Run([]string{"changes", "push", "fix", "--paths", "epics"}, fake, log); err != nil {
		t.Fatalf("changes push --paths: %v", err)
	}
	p, err := sandbox.OpenProject(".")
	if err != nil {
		t.Fatalf("OpenProject: %v", err)
	}
	tree := p.TreeDir("fix")
	if got := readFileUntracked(t, filepath.Join(tree, "epics/e/changes/c/SPEC.md")); got != "host spec\n" {
		t.Fatalf("clone SPEC.md = %q, want host spec", got)
	}

	// The agent edits the spec and adds a plan; fetching without --force
	// refuses as a whole.
	writeFileUntracked(t, "epics/PLAN.md", "agent plan\n")
	if err := os.WriteFile(filepath.Join(tree, "epics/e/changes/c/SPEC.md"), []byte("agent spec\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	log, _ = logger()
	err = Run([]string{"changes", "pull", "fix", "--paths", "epics"}, fake, log)
	if err == nil || !strings.Contains(err.Error(), "exists with different content") {
		t.Fatalf("pull without force should refuse, got: %v", err)
	}

	headBefore := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "HEAD"))
	log, logs := logger()
	if err := Run([]string{"changes", "pull", "fix", "--paths", "--force", "epics"}, fake, log); err != nil {
		t.Fatalf("changes pull --paths --force: %v", err)
	}
	if got := readFileUntracked(t, "epics/e/changes/c/SPEC.md"); got != "agent spec\n" {
		t.Fatalf("host SPEC.md = %q, want agent spec", got)
	}
	if got := readFileUntracked(t, "epics/PLAN.md"); got != "agent plan\n" {
		t.Fatalf("host PLAN.md = %q, want agent plan", got)
	}
	status := gitenv.RunGit(t, ".", "status", "--porcelain")
	if !strings.Contains(status, "?? epics/") {
		t.Fatalf("host status should list ?? epics/, got %q", status)
	}
	if got := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "HEAD")); got != headBefore {
		t.Fatalf("host HEAD changed from %s to %s", headBefore, got)
	}
	if !slices.ContainsFunc(logs(), func(l string) bool { return strings.HasPrefix(l, "Fetched untracked files from sandbox fix") }) {
		t.Fatalf("logs should contain the untracked fetch report, got %v", logs())
	}
}

// writeFileUntracked writes an untracked file in the current repository,
// creating parent directories.
func writeFileUntracked(t *testing.T, rel, content string) {
	t.Helper()
	target := filepath.Join(rel)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// readFileUntracked returns a file's content, failing the test when missing.
func readFileUntracked(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

func TestSandboxDispatch(t *testing.T) {
	t.Run("list in a fresh repo", func(t *testing.T) {
		newSandboxRepo(t, "workshop.yaml")
		log, logs := logger()
		if err := Run([]string{"sandbox", "list"}, fakeworkshop.New(), log); err != nil {
			t.Fatalf("Run sandbox list: %v", err)
		}
		out := strings.Join(logs(), "\n")
		if !strings.Contains(out, "No sandboxes for ") {
			t.Fatalf("logs should contain the empty-list message, got:\n%s", out)
		}
	})

	t.Run("no args shows usage", func(t *testing.T) {
		newSandboxRepo(t, "workshop.yaml")
		log, _ := logger()
		err := Run([]string{"sandbox"}, fakeworkshop.New(), log)
		if err == nil || !strings.Contains(err.Error(), "usage: my-workshop sandbox") {
			t.Fatalf("error should contain the sandbox usage, got: %v", err)
		}
	})

	t.Run("unknown command", func(t *testing.T) {
		newSandboxRepo(t, "workshop.yaml")
		log, _ := logger()
		err := Run([]string{"sandbox", "bogus"}, fakeworkshop.New(), log)
		if err == nil || !strings.Contains(err.Error(), `unknown sandbox command "bogus"`) {
			t.Fatalf("error should report the unknown command, got: %v", err)
		}
	})
}

func TestSandboxEndToEnd(t *testing.T) {
	newSandboxRepo(t, "workshop.yaml")
	fake := fakeworkshop.New(fakeworkshop.WithHostname("dev.box.wp"))

	log, _ := logger()
	if err := Run([]string{"sandbox", "create", "fix", "--from", "HEAD"}, fake, log); err != nil {
		t.Fatalf("sandbox create: %v", err)
	}

	log, logs := logger()
	if err := Run([]string{"sandbox", "list"}, fake, log); err != nil {
		t.Fatalf("sandbox list: %v", err)
	}
	var activeLine string
	for _, l := range logs() {
		if strings.HasPrefix(l, "* fix") {
			activeLine = l
		}
	}
	if activeLine == "" || !strings.Contains(activeLine, "Ready") {
		t.Fatalf("list should mark fix as active and Ready, got %v", logs())
	}

	// The agent has unfetched work in the sandbox, so delete must still
	// refuse without --force.
	p, err := sandbox.OpenProject(".")
	if err != nil {
		t.Fatalf("OpenProject: %v", err)
	}
	tree := p.TreeDir("fix")
	if err := os.WriteFile(filepath.Join(tree, "work.txt"), []byte("w\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitenv.RunGit(t, tree, "-c", "user.name=Dev", "-c", "user.email=dev@example.com", "add", "--", "work.txt")
	gitenv.RunGit(t, tree, "-c", "user.name=Dev", "-c", "user.email=dev@example.com", "commit", "-m", "work")

	log, _ = logger()
	err = Run([]string{"sandbox", "delete", "fix"}, fake, log)
	if err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("delete without force should refuse, got: %v", err)
	}

	log, logs = logger()
	if err := Run([]string{"sandbox", "delete", "fix", "--force"}, fake, log); err != nil {
		t.Fatalf("delete --force: %v", err)
	}
	if !slices.ContainsFunc(logs(), func(l string) bool { return l == `Deleted sandbox "fix".` }) {
		t.Fatalf("logs should contain the deletion confirmation, got %v", logs())
	}

	log, logs = logger()
	if err := Run([]string{"sandbox", "list"}, fake, log); err != nil {
		t.Fatalf("sandbox list after delete: %v", err)
	}
	if !slices.ContainsFunc(logs(), func(l string) bool { return strings.Contains(l, "No sandboxes") }) {
		t.Fatalf("list after delete should be empty, got %v", logs())
	}
}

func TestSandboxArgumentChecks(t *testing.T) {
	t.Run("switch without a name", func(t *testing.T) {
		newSandboxRepo(t, "workshop.yaml")
		log, _ := logger()
		err := Run([]string{"sandbox", "switch"}, fakeworkshop.New(), log)
		if err == nil || !strings.Contains(err.Error(), "usage: my-workshop sandbox switch NAME") {
			t.Fatalf("expected a usage error, got: %v", err)
		}
	})

	t.Run("create with flag before positional", func(t *testing.T) {
		newSandboxRepo(t, "")
		gitenv.CommitFile(t, ".", "README.md", "hi\n") // HEAD must resolve
		log, _ := logger()
		if err := Run([]string{"sandbox", "create", "--base", "img", "name"}, fakeworkshop.New(), log); err != nil {
			t.Fatalf("sandbox create: %v", err)
		}
		assertGeneratedBase(t, "name", "img")
	})

	t.Run("create with flag after positional", func(t *testing.T) {
		newSandboxRepo(t, "")
		gitenv.CommitFile(t, ".", "README.md", "hi\n")
		log, _ := logger()
		if err := Run([]string{"sandbox", "create", "name", "--base", "img"}, fakeworkshop.New(), log); err != nil {
			t.Fatalf("sandbox create: %v", err)
		}
		assertGeneratedBase(t, "name", "img")
	})
}

// assertGeneratedBase checks the generated definition of sandbox name declares
// the expected base image.
func assertGeneratedBase(t *testing.T, name, base string) {
	t.Helper()
	p, err := sandbox.OpenProject(".")
	if err != nil {
		t.Fatalf("OpenProject: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(p.TreeDir(name), "workshop.yaml"))
	if err != nil {
		t.Fatalf("read generated definition: %v", err)
	}
	if !strings.Contains(string(data), "base: "+base+"\n") {
		t.Fatalf("generated definition should use base %q, got:\n%s", base, data)
	}
}

func TestInfoEndToEnd(t *testing.T) {
	newSandboxRepo(t, "workshop.yaml")
	gitenv.CommitFile(t, ".", "README.md", "hi\n") // the base needs a parent for the incremental bundle
	fake := fakeworkshop.New(fakeworkshop.WithHostname("dev.box.wp"))

	log, _ := logger()
	if err := Run([]string{"sandbox", "create", "fix", "--from", "HEAD"}, fake, log); err != nil {
		t.Fatalf("sandbox create: %v", err)
	}

	p, err := sandbox.OpenProject(".")
	if err != nil {
		t.Fatalf("OpenProject: %v", err)
	}
	tree := p.TreeDir("fix")
	if err := os.WriteFile(filepath.Join(tree, "a.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitenv.RunGit(t, tree, "-c", "user.name=Dev", "-c", "user.email=dev@example.com", "add", "--", "a.txt")
	gitenv.RunGit(t, tree, "-c", "user.name=Dev", "-c", "user.email=dev@example.com", "commit", "-m", "a")
	if err := os.WriteFile(filepath.Join(tree, "notes.txt"), []byte("n\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	log, logs := logger()
	if err := Run([]string{"info", "fix"}, fake, log); err != nil {
		t.Fatalf("info: %v", err)
	}
	first := logs()

	short := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "HEAD"))[:7]
	for _, want := range []string{
		"Sandbox fix (active)",
		"  Workshop:     Ready, hostname dev.box.wp",
		"  Definition:   matches the trusted copy",
		"  Base:         " + short + " (base branch main)",
		"  Last fetch:   never",
		"  Working tree:",
		"    Sandbox (1 path not on host):",
		"      ?? notes.txt",
	} {
		if !slices.Contains(first, want) {
			t.Fatalf("status should log %q exactly, got:\n%s", want, strings.Join(first, "\n"))
		}
	}
	if !slices.ContainsFunc(first, func(l string) bool { return strings.HasPrefix(l, "  HEAD:         sandbox/fix at ") }) {
		t.Fatalf("status should log the HEAD line, got:\n%s", strings.Join(first, "\n"))
	}
	if !slices.ContainsFunc(first, func(l string) bool {
		return strings.HasPrefix(l, "    sandbox/fix") && strings.HasSuffix(l, "1 commit not fetched")
	}) {
		t.Fatalf("status should log the sandbox/fix branch row, got:\n%s", strings.Join(first, "\n"))
	}
	for _, want := range []string{
		"  Escrow:       none yet; 'my-workshop changes fetch' creates it",
		"  Next:",
		"    my-workshop changes fetch  (the sandbox has commits that are not in the escrow)",
	} {
		if !slices.Contains(first, want) {
			t.Fatalf("status should log %q exactly, got:\n%s", want, strings.Join(first, "\n"))
		}
	}

	log, logs = logger()
	if err := Run([]string{"info", "fix"}, fake, log); err != nil {
		t.Fatalf("info fix: %v", err)
	}
	if !reflect.DeepEqual(logs(), first) {
		t.Fatalf("info fix should log identical lines:\nfirst:\n%s\nsecond:\n%s",
			strings.Join(first, "\n"), strings.Join(logs(), "\n"))
	}
}

func TestInfoReportsFailedFetchAndStoppedWorkshop(t *testing.T) {
	newSandboxRepo(t, "workshop.yaml")
	gitenv.CommitFile(t, ".", "README.md", "hi\n")
	fake := fakeworkshop.New(fakeworkshop.WithHostname("dev.box.wp"))

	log, _ := logger()
	if err := Run([]string{"sandbox", "create", "fix", "--from", "HEAD"}, fake, log); err != nil {
		t.Fatalf("sandbox create: %v", err)
	}

	p, err := sandbox.OpenProject(".")
	if err != nil {
		t.Fatalf("OpenProject: %v", err)
	}
	tree := p.TreeDir("fix")
	gitenv.RunGit(t, tree, "reset", "--hard", "HEAD~1")
	if err := os.WriteFile(filepath.Join(tree, "x.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitenv.RunGit(t, tree, "-c", "user.name=Dev", "-c", "user.email=dev@example.com", "add", "--", "x.txt")
	gitenv.RunGit(t, tree, "-c", "user.name=Dev", "-c", "user.email=dev@example.com", "commit", "-m", "x")

	log, _ = logger()
	if err := Run([]string{"changes", "pull", "fix"}, fake, log); err == nil {
		t.Fatal("changes pull should fail")
	}

	log, logs := logger()
	if err := Run([]string{"info", "fix"}, fake, log); err != nil {
		t.Fatalf("info: %v", err)
	}
	all := logs()
	i := slices.IndexFunc(all, func(l string) bool {
		return strings.HasPrefix(l, "  Last fetch:   ") && strings.HasSuffix(l, ", failed:")
	})
	if i < 0 {
		t.Fatalf("status should log the failed last fetch, got:\n%s", strings.Join(all, "\n"))
	}
	if i+1 >= len(all) || !strings.HasPrefix(all[i+1], "    ") || !strings.Contains(all[i+1], "do not contain its base commit") {
		t.Fatalf("the line after 'failed:' should record the error, got:\n%s", strings.Join(all, "\n"))
	}
	if !slices.ContainsFunc(all, func(l string) bool { return strings.Contains(l, "does not contain the base") }) {
		t.Fatalf("status should flag the rewritten branch, got:\n%s", strings.Join(all, "\n"))
	}

	fake.Project(tree).State = "Stopped"
	log, logs = logger()
	if err := Run([]string{"info", "fix"}, fake, log); err != nil {
		t.Fatalf("info: %v", err)
	}
	want := "  Git:          not available while the workshop is Stopped; start it with 'workshop start --project " + tree + "'"
	if !slices.Contains(logs(), want) {
		t.Fatalf("info should log the stopped-workshop Git line, got:\n%s", strings.Join(logs(), "\n"))
	}
	if slices.ContainsFunc(logs(), func(l string) bool { return strings.HasPrefix(l, "  HEAD:") }) {
		t.Fatalf("a stopped workshop should have no HEAD line, got:\n%s", strings.Join(logs(), "\n"))
	}
}

func TestFormatStatusEscrow(t *testing.T) {
	base := strings.Repeat("a", 40)
	tip := "e4f5a6b" + strings.Repeat("0", 33)
	report := func(esc *sandbox.EscrowReport, escErr string) sandbox.StatusReport {
		return sandbox.StatusReport{
			Name:        "fix",
			Base:        base,
			Workshop:    "Ready",
			Escrow:      esc,
			EscrowError: escErr,
			Git: &sandbox.GitStatus{
				HeadBranch: "sandbox/fix",
				HeadCommit: base,
				Branches:   []sandbox.BranchStatus{{Name: "sandbox/fix", Tip: base, ContainsBase: true}},
			},
		}
	}
	escrow := func(branches ...sandbox.EscrowBranch) *sandbox.EscrowReport {
		return &sandbox.EscrowReport{Path: "/escrow", QuotedPath: "'/escrow'", Base: base, Branches: branches}
	}
	main := func(count int, integrated bool, commits ...sandbox.EscrowCommit) sandbox.EscrowBranch {
		return sandbox.EscrowBranch{Name: "sandbox/fix", Tip: tip, Count: count, Integrated: integrated, Commits: commits}
	}

	t.Run("absent", func(t *testing.T) {
		lines := formatStatus(report(nil, ""))
		want := "  Escrow:       none yet; 'my-workshop changes fetch' creates it"
		if !slices.Contains(lines, want) {
			t.Fatalf("status should contain %q, got:\n%s", want, strings.Join(lines, "\n"))
		}
		if slices.ContainsFunc(lines, func(l string) bool { return strings.HasPrefix(l, "  Fetched:") }) {
			t.Fatalf("status should not contain a Fetched line, got:\n%s", strings.Join(lines, "\n"))
		}
	})

	t.Run("unreadable", func(t *testing.T) {
		lines := formatStatus(report(escrow(), "boom"))
		want := "  Fetched:      unavailable: boom"
		if !slices.Contains(lines, want) {
			t.Fatalf("status should contain %q, got:\n%s", want, strings.Join(lines, "\n"))
		}
	})

	t.Run("branch and commits", func(t *testing.T) {
		esc := escrow(main(2, false,
			sandbox.EscrowCommit{SHA: tip, Subject: "Fix login redirect", Flags: " [author: Agent <a@x>]", Signature: "N"},
			sandbox.EscrowCommit{SHA: strings.Repeat("b", 40), Subject: "Second", Signature: "N"},
		))
		lines := formatStatus(report(esc, ""))
		for _, want := range []string{
			"    sandbox/fix (e4f5a6b): 2 commits since the base, not integrated",
			"      e4f5a6b Fix login redirect [author: Agent <a@x>] [unsigned]",
			"      unsigned: 'my-workshop changes pull --re-sign' signs these commits as they land",
		} {
			if !slices.Contains(lines, want) {
				t.Fatalf("status should contain %q, got:\n%s", want, strings.Join(lines, "\n"))
			}
		}
	})

	t.Run("signed", func(t *testing.T) {
		esc := escrow(main(1, false,
			sandbox.EscrowCommit{SHA: tip, Subject: "Fix", Signature: "G", Signer: "Test User <test@example.com>"},
		))
		lines := formatStatus(report(esc, ""))
		want := "      e4f5a6b Fix [signed: Test User <test@example.com>]"
		if !slices.Contains(lines, want) {
			t.Fatalf("status should contain %q, got:\n%s", want, strings.Join(lines, "\n"))
		}
		if slices.ContainsFunc(lines, func(l string) bool { return strings.HasPrefix(l, "      unsigned:") }) {
			t.Fatalf("status should not suggest re-signing a signed commit, got:\n%s", strings.Join(lines, "\n"))
		}
	})

	t.Run("capped", func(t *testing.T) {
		commits := make([]sandbox.EscrowCommit, 20)
		for i := range commits {
			commits[i] = sandbox.EscrowCommit{SHA: tip, Subject: "c", Signature: "N"}
		}
		lines := formatStatus(report(escrow(main(21, false, commits...)), ""))
		if !slices.Contains(lines, "      … and 1 more") {
			t.Fatalf("status should cap the commits, got:\n%s", strings.Join(lines, "\n"))
		}
	})

	t.Run("integrated", func(t *testing.T) {
		lines := formatStatus(report(escrow(main(1, true,
			sandbox.EscrowCommit{SHA: tip, Subject: "Fix", Signature: "N"},
		)), ""))
		if !slices.ContainsFunc(lines, func(l string) bool {
			return strings.HasPrefix(l, "    sandbox/fix (") && strings.HasSuffix(l, ", integrated")
		}) {
			t.Fatalf("status should mark the branch integrated, got:\n%s", strings.Join(lines, "\n"))
		}
		if slices.ContainsFunc(lines, func(l string) bool { return strings.Contains(l, "review the fetched commits") }) {
			t.Fatalf("an integrated branch should have no review step, got:\n%s", strings.Join(lines, "\n"))
		}
	})

	t.Run("no longer in sandbox", func(t *testing.T) {
		esc := escrow(sandbox.EscrowBranch{
			Name: "spike", Tip: tip, Count: 1,
			Commits: []sandbox.EscrowCommit{{SHA: tip, Subject: "Try", Signature: "G"}},
		})
		lines := formatStatus(report(esc, ""))
		if !slices.ContainsFunc(lines, func(l string) bool {
			return strings.HasPrefix(l, "    spike (") && strings.HasSuffix(l, ", no longer in the sandbox")
		}) {
			t.Fatalf("status should mark the missing branch, got:\n%s", strings.Join(lines, "\n"))
		}
	})
}

func TestSignatureFlag(t *testing.T) {
	tests := []struct{ code, signer, want string }{
		{"G", "Test User <test@example.com>", "[signed: Test User <test@example.com>]"},
		{"G", "", "[signed]"},
		{"U", "u", "[signed, unknown validity: u]"},
		{"X", "x", "[signed, signature expired: x]"},
		{"Y", "y", "[signed, key expired: y]"},
		{"R", "r", "[signed, key revoked: r]"},
		{"B", "b", "[bad signature]"},
		{"E", "e", "[signature not checked: key or tool missing]"},
		{"N", "n", "[unsigned]"},
		{"Z", "z", "[signature status Z]"},
	}
	for _, tc := range tests {
		if got := signatureFlag(tc.code, tc.signer); got != tc.want {
			t.Errorf("signatureFlag(%q, %q) = %q, want %q", tc.code, tc.signer, got, tc.want)
		}
	}
}

func TestNextSteps(t *testing.T) {
	const fetchStep = "my-workshop changes fetch  (the sandbox has commits that are not in the escrow)"
	base := strings.Repeat("a", 40)
	tip := strings.Repeat("b", 40)
	report := func(git *sandbox.GitStatus, esc *sandbox.EscrowReport) sandbox.StatusReport {
		return sandbox.StatusReport{Name: "fix", Base: base, Git: git, Escrow: esc}
	}
	mainPending := func(hostBranch string) sandbox.StatusReport {
		return sandbox.StatusReport{
			Name:       "fix",
			Base:       base,
			HostBranch: hostBranch,
			Escrow: &sandbox.EscrowReport{
				QuotedPath: "'ESC'",
				Branches:   []sandbox.EscrowBranch{{Name: "sandbox/fix", Tip: tip, Count: 1}},
			},
		}
	}

	t.Run("fetch when a branch with the base has commits", func(t *testing.T) {
		steps := nextSteps(report(&sandbox.GitStatus{
			Branches: []sandbox.BranchStatus{{Name: "sandbox/fix", ContainsBase: true, Unfetched: 1}},
		}, nil))
		if len(steps) != 1 || steps[0] != fetchStep {
			t.Fatalf("nextSteps = %q, want [%q]", steps, fetchStep)
		}
	})

	t.Run("no fetch without a branch containing the base", func(t *testing.T) {
		steps := nextSteps(report(&sandbox.GitStatus{
			Branches: []sandbox.BranchStatus{{Name: "sandbox/fix", ContainsBase: false, Unfetched: 1}},
		}, nil))
		if len(steps) != 0 {
			t.Fatalf("nextSteps = %q, want none", steps)
		}
	})

	t.Run("main pending with host branch", func(t *testing.T) {
		want := []string{
			"my-workshop changes exec git log -p @{upstream}..  (review the fetched commits)",
			"my-workshop changes pull --no-fetch  (integrate the fetched commits into fix-login)",
		}
		if got := nextSteps(mainPending("fix-login")); !reflect.DeepEqual(got, want) {
			t.Fatalf("nextSteps = %q, want %q", got, want)
		}
	})

	t.Run("main pending untied", func(t *testing.T) {
		want := []string{
			"my-workshop changes exec git log -p @{upstream}..  (review the fetched commits)",
			"git fetch 'ESC' sandbox/fix && git merge FETCH_HEAD  (integrate by hand; the sandbox is not tied to a branch)",
		}
		if got := nextSteps(mainPending("")); !reflect.DeepEqual(got, want) {
			t.Fatalf("nextSteps = %q, want %q", got, want)
		}
	})

	t.Run("other branch pending", func(t *testing.T) {
		r := sandbox.StatusReport{Name: "fix", Base: base, Escrow: &sandbox.EscrowReport{
			QuotedPath: "'ESC'",
			Branches: []sandbox.EscrowBranch{
				{Name: "sandbox/fix", Tip: base, Count: 0},
				{Name: "spike", Tip: tip, Count: 1},
			},
		}}
		want := []string{"git fetch 'ESC' spike:spike  (bring in branch spike)"}
		if got := nextSteps(r); !reflect.DeepEqual(got, want) {
			t.Fatalf("nextSteps = %q, want %q", got, want)
		}
	})

	t.Run("nothing pending", func(t *testing.T) {
		r := sandbox.StatusReport{
			Name: "fix", Base: base, Workshop: "Ready",
			Git: &sandbox.GitStatus{Branches: []sandbox.BranchStatus{
				{Name: "sandbox/fix", ContainsBase: true, Unfetched: 0},
			}},
			Escrow: &sandbox.EscrowReport{
				QuotedPath: "'ESC'",
				Branches:   []sandbox.EscrowBranch{{Name: "sandbox/fix", Tip: tip, Count: 1, Integrated: true}},
			},
		}
		if got := nextSteps(r); len(got) != 0 {
			t.Fatalf("nextSteps = %q, want none", got)
		}
		if lines := formatStatus(r); slices.Contains(lines, "  Next:") {
			t.Fatalf("status should not print a Next block, got:\n%s", strings.Join(lines, "\n"))
		}
	})
}

func TestFormatStatusBranchWording(t *testing.T) {
	base := strings.Repeat("a", 40)
	tip := strings.Repeat("b", 40)
	r := sandbox.StatusReport{
		Name: "fix", Base: base, Workshop: "Ready",
		Git: &sandbox.GitStatus{Branches: []sandbox.BranchStatus{
			{Name: "sandbox/fix", Tip: tip, ContainsBase: true, Unfetched: 1},
		}},
	}
	lines := formatStatus(r)
	if !slices.ContainsFunc(lines, func(l string) bool {
		return strings.HasPrefix(l, "    sandbox/fix") && strings.HasSuffix(l, "1 commit not fetched")
	}) {
		t.Fatalf("status should say 1 commit not fetched, got:\n%s", strings.Join(lines, "\n"))
	}
	r.Escrow = &sandbox.EscrowReport{
		Path: "/escrow", QuotedPath: "'/escrow'",
		Branches: []sandbox.EscrowBranch{{Name: "sandbox/fix", Tip: base, Count: 0}},
	}
	lines = formatStatus(r)
	if !slices.ContainsFunc(lines, func(l string) bool {
		return strings.HasPrefix(l, "    sandbox/fix") && strings.HasSuffix(l, "1 commit since the last fetch")
	}) {
		t.Fatalf("status should say 1 commit since the last fetch, got:\n%s", strings.Join(lines, "\n"))
	}
}

func TestInfoAfterFetch(t *testing.T) {
	newSandboxRepo(t, "workshop.yaml")
	gitenv.CommitFile(t, ".", "README.md", "hi\n") // the base needs a parent for the incremental bundle
	fake := fakeworkshop.New(fakeworkshop.WithHostname("dev.box.wp"))

	log, _ := logger()
	if err := Run([]string{"sandbox", "create", "fix", "--from", "HEAD"}, fake, log); err != nil {
		t.Fatalf("sandbox create: %v", err)
	}
	p, err := sandbox.OpenProject(".")
	if err != nil {
		t.Fatalf("OpenProject: %v", err)
	}
	tree := p.TreeDir("fix")
	commit := func(msg string) {
		gitenv.RunGit(t, tree, "-c", "user.name=Dev", "-c", "user.email=dev@example.com",
			"commit", "--allow-empty", "-m", msg)
	}
	commit("a")

	log, _ = logger()
	if err := Run([]string{"changes", "fetch", "fix"}, fake, log); err != nil {
		t.Fatalf("changes fetch: %v", err)
	}
	commit("b")

	log, logs := logger()
	if err := Run([]string{"info", "fix"}, fake, log); err != nil {
		t.Fatalf("info: %v", err)
	}
	all := logs()
	quoted := "'" + p.EscrowDir("fix") + "'"
	for _, want := range []string{
		"  Escrow:       " + p.EscrowDir("fix"),
		"  Fetched:",
	} {
		if !slices.Contains(all, want) {
			t.Fatalf("status should log %q exactly, got:\n%s", want, strings.Join(all, "\n"))
		}
	}
	if !slices.ContainsFunc(all, func(l string) bool {
		return strings.HasPrefix(l, "    sandbox/fix (") && strings.HasSuffix(l, "): 1 commit since the base, not integrated")
	}) {
		t.Fatalf("status should log the fetched branch, got:\n%s", strings.Join(all, "\n"))
	}
	if !slices.ContainsFunc(all, func(l string) bool {
		return strings.Contains(l, " a") && strings.HasSuffix(l, "[unsigned]")
	}) {
		t.Fatalf("status should log the unsigned commit, got:\n%s", strings.Join(all, "\n"))
	}
	if !slices.ContainsFunc(all, func(l string) bool {
		return strings.HasPrefix(l, "    sandbox/fix") && strings.HasSuffix(l, "1 commit since the last fetch")
	}) {
		t.Fatalf("status should log the branch row since the last fetch, got:\n%s", strings.Join(all, "\n"))
	}

	i := slices.Index(all, "  Next:")
	if i < 0 {
		t.Fatalf("status should log a Next block, got:\n%s", strings.Join(all, "\n"))
	}
	want := []string{
		"    my-workshop changes fetch  (the sandbox has commits that are not in the escrow)",
		"    my-workshop changes exec git log -p @{upstream}..  (review the fetched commits)",
		"    git fetch " + quoted + " sandbox/fix && git merge FETCH_HEAD  (integrate by hand; the sandbox is not tied to a branch)",
	}
	if got := all[i+1:]; !reflect.DeepEqual(got, want) {
		t.Fatalf("Next block = %q, want %q", got, want)
	}

	fake.Project(tree).State = "Stopped"
	log, logs = logger()
	if err := Run([]string{"info", "fix"}, fake, log); err != nil {
		t.Fatalf("info with a stopped workshop: %v", err)
	}
	all = logs()
	if !slices.ContainsFunc(all, func(l string) bool {
		return strings.HasPrefix(l, "    sandbox/fix (") && strings.HasSuffix(l, "): 1 commit since the base, not integrated")
	}) {
		t.Fatalf("a stopped workshop should keep the fetched branch, got:\n%s", strings.Join(all, "\n"))
	}
	if slices.Contains(all, "    my-workshop changes fetch  (the sandbox has commits that are not in the escrow)") {
		t.Fatalf("a stopped workshop should not suggest fetching, got:\n%s", strings.Join(all, "\n"))
	}
}

func TestFormatStatusBaseRefLine(t *testing.T) {
	base := strings.Repeat("a", 40)
	for _, tc := range []struct {
		name string
		r    sandbox.StatusReport
		want string
	}{
		{"remote", sandbox.StatusReport{Name: "one", Base: base, BaseRef: "origin/main", BaseRefRemote: true, Workshop: "Missing"}, "  Base:         aaaaaaa (base ref origin/main)"},
		{"branch", sandbox.StatusReport{Name: "one", Base: base, BaseRef: "main", Workshop: "Missing"}, "  Base:         aaaaaaa (base branch main)"},
		{"none", sandbox.StatusReport{Name: "one", Base: base, Workshop: "Missing"}, "  Base:         aaaaaaa (no base ref)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lines := formatStatus(tc.r)
			if !slices.Contains(lines, tc.want) {
				t.Fatalf("status should contain %q, got:\n%s", tc.want, strings.Join(lines, "\n"))
			}
		})
	}

	r := sandbox.StatusReport{
		Name:          "one",
		Base:          base,
		BaseRef:       "origin/main",
		BaseRefRemote: true,
		BaseFromPush:  true,
		Workshop:      "Ready",
		Git: &sandbox.GitStatus{
			HeadBranch: "sandbox/one",
			HeadCommit: base,
			Branches:   []sandbox.BranchStatus{{Name: "sandbox/one", Tip: base}},
		},
	}
	if lines := formatStatus(r); !slices.ContainsFunc(lines, func(l string) bool {
		return strings.Contains(l, "rebase or merge it onto host/origin/main")
	}) {
		t.Fatalf("branch hint should name host/origin/main, got:\n%s", strings.Join(lines, "\n"))
	}
}

func TestFormatStatusSignedTip(t *testing.T) {
	base := strings.Repeat("a", 40)
	signed := strings.Repeat("b", 40)
	for _, tc := range []struct {
		name string
		r    sandbox.StatusReport
		want string
	}{
		{"set", sandbox.StatusReport{Name: "one", Base: base, SignedTip: signed, Workshop: "Missing"}, "  Signed tip:   bbbbbbb"},
		{"empty", sandbox.StatusReport{Name: "one", Base: base, Workshop: "Missing"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lines := formatStatus(tc.r)
			if tc.want != "" {
				if !slices.Contains(lines, tc.want) {
					t.Fatalf("status should contain %q, got:\n%s", tc.want, strings.Join(lines, "\n"))
				}
			} else {
				if slices.ContainsFunc(lines, func(l string) bool { return strings.HasPrefix(l, "  Signed tip:") }) {
					t.Fatalf("status should not contain a signed tip line, got:\n%s", strings.Join(lines, "\n"))
				}
			}
		})
	}
}

func TestInfoArgumentChecks(t *testing.T) {
	t.Run("two names", func(t *testing.T) {
		newSandboxRepo(t, "workshop.yaml")
		log, _ := logger()
		err := Run([]string{"info", "a", "b"}, fakeworkshop.New(), log)
		if err == nil || err.Error() != "usage: my-workshop info [NAME|--all]" {
			t.Fatalf("expected the info usage error, got: %v", err)
		}
	})

	t.Run("--all with a name", func(t *testing.T) {
		newSandboxRepo(t, "workshop.yaml")
		log, _ := logger()
		err := Run([]string{"info", "--all", "a"}, fakeworkshop.New(), log)
		if err == nil || err.Error() != "usage: my-workshop info [NAME|--all]" {
			t.Fatalf("expected the info usage error, got: %v", err)
		}
	})

	t.Run("help succeeds", func(t *testing.T) {
		newSandboxRepo(t, "workshop.yaml")
		log, _ := logger()
		if err := Run([]string{"info", "--help"}, fakeworkshop.New(), log); err != nil {
			t.Fatalf("info --help: %v", err)
		}
	})

	t.Run("status is a tombstone", func(t *testing.T) {
		newSandboxRepo(t, "workshop.yaml")
		log, _ := logger()
		err := Run([]string{"status"}, fakeworkshop.New(), log)
		if err == nil || err.Error() != "'my-workshop status' was replaced by 'my-workshop info'" {
			t.Fatalf("expected the status tombstone, got: %v", err)
		}
	})

	t.Run("sandbox status is a tombstone", func(t *testing.T) {
		newSandboxRepo(t, "workshop.yaml")
		log, _ := logger()
		err := Run([]string{"sandbox", "status"}, fakeworkshop.New(), log)
		if err == nil || err.Error() != "'my-workshop sandbox status' was replaced by 'my-workshop info'" {
			t.Fatalf("expected the sandbox status tombstone, got: %v", err)
		}
	})

	t.Run("no sandbox on a branch prints the projected path", func(t *testing.T) {
		newSandboxRepo(t, "workshop.yaml")
		log, logs := logger()
		if err := Run([]string{"info"}, fakeworkshop.New(), log); err != nil {
			t.Fatalf("info: %v", err)
		}
		p, err := sandbox.OpenProject(".")
		if err != nil {
			t.Fatalf("OpenProject: %v", err)
		}
		want := []string{
			`No workshop for branch "main".`,
			"'my-workshop launch' creates it at " + p.TreeDir("main"),
		}
		if !reflect.DeepEqual(logs(), want) {
			t.Fatalf("info should log %q, got %q", want, logs())
		}
	})
}

func TestListCommand(t *testing.T) {
	t.Run("shows ready workshops", func(t *testing.T) {
		newSandboxRepo(t, "workshop.yaml")
		gitenv.CommitFile(t, ".", "README.md", "hi\n")
		fake := fakeworkshop.New(fakeworkshop.WithHostname("dev.box.wp"))

		log, _ := logger()
		if err := Run([]string{"sandbox", "create", "one"}, fake, log); err != nil {
			t.Fatalf("sandbox create: %v", err)
		}
		if err := Run([]string{"sandbox", "create", "two"}, fake, log); err != nil {
			t.Fatalf("sandbox create: %v", err)
		}
		// Stop "two".
		p, err := sandbox.OpenProject(".")
		if err != nil {
			t.Fatalf("OpenProject: %v", err)
		}
		fake.Project(p.TreeDir("two")).State = "Stopped"

		log, logs := logger()
		if err := Run([]string{"list"}, fake, log); err != nil {
			t.Fatalf("list: %v", err)
		}
		all := logs()
		if !slices.ContainsFunc(all, func(l string) bool {
			return strings.Contains(l, "NAME") && strings.Contains(l, "HOSTNAME")
		}) {
			t.Fatalf("list should print the header, got:\n%s", strings.Join(all, "\n"))
		}
		found := false
		for _, l := range all {
			if strings.HasPrefix(l, "  one") && strings.Contains(l, "dev.box.wp") {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("list should include one with hostname, got:\n%s", strings.Join(all, "\n"))
		}
		for _, l := range all {
			if strings.HasPrefix(l, "  two") {
				t.Fatalf("list should not include stopped two, got:\n%s", strings.Join(all, "\n"))
			}
		}
	})

	t.Run("empty when no workshops running", func(t *testing.T) {
		newSandboxRepo(t, "workshop.yaml")
		fake := fakeworkshop.New()

		log, logs := logger()
		if err := Run([]string{"list"}, fake, log); err != nil {
			t.Fatalf("list: %v", err)
		}
		if !slices.Contains(logs(), "No running workshops.") {
			t.Fatalf("list should say no running workshops, got:\n%s", strings.Join(logs(), "\n"))
		}
	})

	t.Run("verbose includes path column", func(t *testing.T) {
		newSandboxRepo(t, "workshop.yaml")
		gitenv.CommitFile(t, ".", "README.md", "hi\n")
		fake := fakeworkshop.New(fakeworkshop.WithHostname("dev.box.wp"))

		log, _ := logger()
		if err := Run([]string{"sandbox", "create", "one"}, fake, log); err != nil {
			t.Fatalf("sandbox create: %v", err)
		}

		log, logs := logger()
		if err := Run([]string{"list", "--verbose"}, fake, log); err != nil {
			t.Fatalf("list --verbose: %v", err)
		}
		all := logs()
		if !slices.ContainsFunc(all, func(l string) bool {
			return strings.Contains(l, "NAME") && strings.Contains(l, "HOSTNAME") && strings.Contains(l, "PATH")
		}) {
			t.Fatalf("list --verbose should print the three-column header, got:\n%s", strings.Join(all, "\n"))
		}
		p, err := sandbox.OpenProject(".")
		if err != nil {
			t.Fatalf("OpenProject: %v", err)
		}
		found := false
		for _, l := range all {
			if strings.HasPrefix(l, "  one") && strings.Contains(l, p.TreeDir("one")) {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("list --verbose should include the path, got:\n%s", strings.Join(all, "\n"))
		}
	})

	t.Run("-v is an alias for --verbose", func(t *testing.T) {
		newSandboxRepo(t, "workshop.yaml")
		gitenv.CommitFile(t, ".", "README.md", "hi\n")
		fake := fakeworkshop.New(fakeworkshop.WithHostname("dev.box.wp"))

		log, _ := logger()
		if err := Run([]string{"sandbox", "create", "one"}, fake, log); err != nil {
			t.Fatalf("sandbox create: %v", err)
		}

		log, logs := logger()
		if err := Run([]string{"list", "-v"}, fake, log); err != nil {
			t.Fatalf("list -v: %v", err)
		}
		all := logs()
		if !slices.ContainsFunc(all, func(l string) bool {
			return strings.Contains(l, "NAME") && strings.Contains(l, "HOSTNAME") && strings.Contains(l, "PATH")
		}) {
			t.Fatalf("list -v should print the three-column header, got:\n%s", strings.Join(all, "\n"))
		}
	})

	t.Run("--help prints usage", func(t *testing.T) {
		newSandboxRepo(t, "workshop.yaml")
		log, _ := logger()
		if err := Run([]string{"list", "--help"}, fakeworkshop.New(), log); err != nil {
			t.Fatalf("list --help: %v", err)
		}
	})

	t.Run("extra arguments fail", func(t *testing.T) {
		newSandboxRepo(t, "workshop.yaml")
		log, _ := logger()
		err := Run([]string{"list", "extra"}, fakeworkshop.New(), log)
		if err == nil || err.Error() != "usage: my-workshop list [--verbose]" {
			t.Fatalf("expected usage error, got: %v", err)
		}
	})

	t.Run("outside a repository fails", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("XDG_DATA_HOME", t.TempDir())
		t.Setenv("HOME", t.TempDir())
		old, _ := os.Getwd()
		os.Chdir(dir)
		t.Cleanup(func() { os.Chdir(old) })

		log, _ := logger()
		err := Run([]string{"list"}, fakeworkshop.New(), log)
		if err == nil || !strings.Contains(err.Error(), "must be run inside a git repository") {
			t.Fatalf("expected repository error, got: %v", err)
		}
	})
}

func TestChangesExecArguments(t *testing.T) {
	newSandboxRepo(t, "workshop.yaml")
	log, _ := logger()

	err := Run([]string{"changes", "exec"}, fakeworkshop.New(), log)
	if err == nil || err.Error() != "usage: my-workshop changes exec [--force] [NAME --] CMD [ARG...]" {
		t.Fatalf("expected the exec usage error, got: %v", err)
	}

	err = Run([]string{"changes", "exec", "--forse", "true"}, fakeworkshop.New(), log)
	if err == nil || !strings.Contains(err.Error(), "flag provided but not defined: -forse") {
		t.Fatalf("expected the unknown-flag error, got: %v", err)
	}
	if !strings.Contains(err.Error(), "usage: my-workshop changes exec [--force] [NAME --] CMD [ARG...]") {
		t.Fatalf("the flag error should include the usage line, got: %v", err)
	}
}

func TestChangesExecEndToEnd(t *testing.T) {
	newSandboxRepo(t, "workshop.yaml")
	gitenv.CommitFile(t, ".", "README.md", "hi\n") // the base needs a parent for the incremental bundle
	fake := fakeworkshop.New(fakeworkshop.WithHostname("dev.box.wp"))

	log, _ := logger()
	if err := Run([]string{"launch"}, fake, log); err != nil {
		t.Fatalf("launch: %v", err)
	}

	p, err := sandbox.OpenProject(".")
	if err != nil {
		t.Fatalf("OpenProject: %v", err)
	}
	tree := p.TreeDir("main")
	if err := os.WriteFile(filepath.Join(tree, "a.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitenv.RunGit(t, tree, "-c", "user.name=Dev", "-c", "user.email=dev@example.com", "add", "--", "a.txt")
	gitenv.RunGit(t, tree, "-c", "user.name=Dev", "-c", "user.email=dev@example.com", "commit", "-m", "a")

	if err := Run([]string{"changes", "fetch", "main"}, fake, log); err != nil {
		t.Fatalf("changes fetch: %v", err)
	}

	err = Run([]string{"changes", "exec", "sh", "-c", "exit 5"}, fake, log)
	var exitErr *ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("changes exec exit 5: %v, want an *ExitError", err)
	}
	if exitErr.Code != 5 || exitErr.Err != nil {
		t.Fatalf("ExitError = %+v, want code 5 and no Err", exitErr)
	}

	out := filepath.Join(t.TempDir(), "out")
	if err := Run([]string{"changes", "exec", "main", "--", "sh", "-c", `pwd > "$0"`, out}, fake, log); err != nil {
		t.Fatalf("changes exec with a name: %v", err)
	}
	escrow, err := filepath.EvalSymlinks(p.EscrowDir("main"))
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.TrimSpace(string(data)), escrow; got != want {
		t.Fatalf("pwd = %q, want the escrow %q", got, want)
	}

	if err := Run([]string{"changes", "exec", "git", "log", "-1", "--format=%H"}, fake, log); err != nil {
		t.Fatalf("changes exec git log: %v", err)
	}
}
