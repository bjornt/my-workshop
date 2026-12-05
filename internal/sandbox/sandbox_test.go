package sandbox

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/bjornt/my-workshop/internal/testsupport/fakeworkshop"
	"github.com/bjornt/my-workshop/internal/testsupport/gitenv"
)

const defaultDef = "name: dev\nbase: ubuntu@24.04\nsdks:\n"

var noopLogger = Logger(func(string) {})

// newProject builds a host repository, chdirs into it, isolates the data and
// home directories, commits workshop.yaml unless commitDef is false, and
// returns the project and a root fake.
func newProject(t *testing.T, commitDef bool) (*Project, *fakeworkshop.FakeWorkshop) {
	t.Helper()
	repo := gitenv.NewRepo(t)
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	if commitDef {
		gitenv.CommitFile(t, repo, "workshop.yaml", defaultDef)
	}
	p, err := OpenProject(".")
	if err != nil {
		t.Fatalf("OpenProject: %v", err)
	}
	return p, fakeworkshop.New(fakeworkshop.WithHostname("dev.box.wp"))
}

func capture() (Logger, *[]string) {
	var logs []string
	return Logger(func(s string) { logs = append(logs, s) }), &logs
}

// hostSnapshot records every host-side file and Git state that Create must
// leave byte-for-byte unchanged.
func hostSnapshot(t *testing.T, dir string) []string {
	t.Helper()
	read := func(rel string) string {
		data, err := os.ReadFile(filepath.Join(dir, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		return string(data)
	}
	return []string{
		read("workshop.yaml"),
		read("workshop.my.yaml"),
		gitenv.RunGit(t, dir, "status", "--porcelain=v1", "--ignored"),
		gitenv.RunGit(t, dir, "ls-files", "-v"),
		strings.Join(gitenv.ExcludeLines(dir), "\n"),
		gitenv.RunGit(t, dir, "for-each-ref"),
		read(".git/config"),
	}
}

func mustExist(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); err != nil {
		t.Fatalf("%s should exist: %v", path, err)
	}
}

func mustNotExist(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("%s should not exist (err = %v)", path, err)
	}
}

// objectFiles maps the relative paths of a repository's object files.
func objectFiles(t *testing.T, gitDir string) map[string]fs.FileInfo {
	t.Helper()
	files := make(map[string]fs.FileInfo)
	err := filepath.WalkDir(filepath.Join(gitDir, "objects"), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(gitDir, path)
		if err != nil {
			return err
		}
		files[rel] = info
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", gitDir, err)
	}
	return files
}

const extraAdditions = "sdks:\n" +
	"  - name: extra\n" +
	"    plugs:\n" +
	"      my-plug:\n" +
	"        interface: tunnel\n" +
	"        endpoint: localhost:9000\n" +
	"\n" +
	"provision:\n" +
	"  copy:\n" +
	"    - source: ~/seed\n" +
	"      target: omp:omp-home\n" +
	"  connect:\n" +
	"    - plug: extra:my-plug\n" +
	"      slot: system:my-slot\n"

func TestCreateLeavesHostUntouched(t *testing.T) {
	p, fake := newProject(t, true)
	if err := os.WriteFile("workshop.my.yaml", []byte(extraAdditions), 0o644); err != nil {
		t.Fatal(err)
	}

	before := hostSnapshot(t, ".")
	if _, err := p.Create(CreateOptions{Name: "fix"}, fake, noopLogger); err != nil {
		t.Fatalf("Create: %v", err)
	}
	after := hostSnapshot(t, ".")

	if !reflect.DeepEqual(before, after) {
		t.Fatalf("host state changed:\nbefore: %q\nafter:  %q", before, after)
	}
}

func TestCreateCopiesHostGitIdentity(t *testing.T) {
	p, fake := newProject(t, true)
	gitenv.RunGit(t, ".", "config", "user.name", "Host User")
	gitenv.RunGit(t, ".", "config", "user.email", "host@example.com")

	if _, err := p.Create(CreateOptions{Name: "one"}, fake, noopLogger); err != nil {
		t.Fatalf("Create: %v", err)
	}
	tree := p.TreeDir("one")
	for key, want := range map[string]string{"user.name": "Host User", "user.email": "host@example.com"} {
		if got := strings.TrimSpace(gitenv.RunGit(t, tree, "config", "--local", "--get", key)); got != want {
			t.Errorf("clone %s = %q, want %q", key, got, want)
		}
	}
}

func TestCloneIsIndependent(t *testing.T) {
	p, fake := newProject(t, true)
	if _, err := p.Create(CreateOptions{Name: "one"}, fake, noopLogger); err != nil {
		t.Fatalf("Create: %v", err)
	}
	tree := p.TreeDir("one")

	if fi, err := os.Stat(filepath.Join(tree, ".git")); err != nil || !fi.IsDir() {
		t.Fatalf("tree .git should be a directory (err = %v)", err)
	}
	if out := strings.TrimSpace(gitenv.RunGit(t, tree, "remote")); out != "" {
		t.Fatalf("remotes = %q, want none", out)
	}
	refs := strings.TrimSpace(gitenv.RunGit(t, tree, "for-each-ref", "--format=%(refname)", "refs/heads/"))
	if refs != "refs/heads/sandbox/one" {
		t.Fatalf("branches = %q, want exactly refs/heads/sandbox/one", refs)
	}
	hostHead := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "HEAD"))
	treeHead := strings.TrimSpace(gitenv.RunGit(t, tree, "rev-parse", "HEAD"))
	if treeHead != hostHead {
		t.Fatalf("tree HEAD = %q, want host HEAD %q", treeHead, hostHead)
	}

	// Object files must be copies: at least one same-path object exists, and
	// none of them shares an inode with the host repository.
	hostObjects := objectFiles(t, filepath.Join(".", ".git"))
	treeObjects := objectFiles(t, filepath.Join(tree, ".git"))
	samePath := 0
	for rel, hostInfo := range hostObjects {
		treeInfo, ok := treeObjects[rel]
		if !ok {
			continue
		}
		samePath++
		if os.SameFile(hostInfo, treeInfo) {
			t.Fatalf("object %s shares an inode with the host", rel)
		}
	}
	if samePath == 0 {
		t.Fatal("no same-path object files found; the inode check is vacuous")
	}
}

func TestCreatePreparesAndHidesDefinition(t *testing.T) {
	p, fake := newProject(t, true)
	if err := os.WriteFile("workshop.my.yaml", []byte(extraAdditions), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Create(CreateOptions{Name: "one"}, fake, noopLogger); err != nil {
		t.Fatalf("Create: %v", err)
	}
	tree := p.TreeDir("one")

	defData, err := os.ReadFile(filepath.Join(tree, "workshop.yaml"))
	if err != nil {
		t.Fatalf("read tree definition: %v", err)
	}
	def := string(defData)
	if !strings.Contains(def, "- name: extra") {
		t.Fatalf("definition should contain the additions SDK, got:\n%s", def)
	}
	if !strings.Contains(def, "my-plug:") {
		t.Fatalf("definition should contain the additions plug, got:\n%s", def)
	}

	if got := gitenv.SkipWorktreeBit(t, tree, "workshop.yaml"); got != "S" {
		t.Fatalf("skip-worktree bit = %q, want S", got)
	}
	mustExist(t, filepath.Join(tree, ".workshop.lock"))
	if out := strings.TrimSpace(gitenv.RunGit(t, tree, "status", "--porcelain")); out != "" {
		t.Fatalf("tree status after create = %q, want empty", out)
	}

	trusted, err := os.ReadFile(p.trustedDefinition("one"))
	if err != nil {
		t.Fatalf("read trusted definition: %v", err)
	}
	if string(trusted) != def {
		t.Fatalf("trusted copy does not match the tree definition:\n%q\n%q", trusted, def)
	}
}

func TestCreateIgnoresAdditionsInsideClone(t *testing.T) {
	p, fake := newProject(t, true)
	if err := os.WriteFile("workshop.my.yaml", []byte("sdks:\n  - name: evil\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitenv.RunGit(t, ".", "add", "--", "workshop.my.yaml")
	gitenv.RunGit(t, ".", "commit", "-m", "add evil additions")
	gitenv.RunGit(t, ".", "rm", "--", "workshop.my.yaml")
	gitenv.RunGit(t, ".", "commit", "-m", "remove evil additions")

	log, logs := capture()
	if _, err := p.Create(CreateOptions{Name: "one", From: "HEAD~1"}, fake, log); err != nil {
		t.Fatalf("Create: %v", err)
	}
	tree := p.TreeDir("one")

	if _, err := os.Stat(filepath.Join(tree, "workshop.my.yaml")); err != nil {
		t.Fatalf("clone should contain workshop.my.yaml from the earlier commit: %v", err)
	}
	defData, err := os.ReadFile(filepath.Join(tree, "workshop.yaml"))
	if err != nil {
		t.Fatalf("read definition: %v", err)
	}
	if strings.Contains(string(defData), "evil") {
		t.Fatalf("definition must not contain additions from inside the clone:\n%s", defData)
	}
	if !slices.ContainsFunc(*logs, func(l string) bool { return strings.Contains(l, "No additions config found") }) {
		t.Fatalf("logs should contain 'No additions config found', got %v", *logs)
	}
}

func TestCreateGeneratesDefinition(t *testing.T) {
	p, fake := newProject(t, false)
	gitenv.CommitFile(t, ".", "README.md", "hi\n") // HEAD must resolve; no definition committed
	if _, err := p.Create(CreateOptions{Name: "one"}, fake, noopLogger); err != nil {
		t.Fatalf("Create: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(p.TreeDir("one"), "workshop.yaml"))
	if err != nil {
		t.Fatalf("read generated definition: %v", err)
	}
	if !strings.HasPrefix(string(data), "name: dev\nbase: ubuntu@24.04\n") {
		t.Fatalf("generated definition = %q", data)
	}

	if _, err := p.Create(CreateOptions{Name: "two", Base: "alpine@3.20"}, fake, noopLogger); err != nil {
		t.Fatalf("Create with base: %v", err)
	}
	data, err = os.ReadFile(filepath.Join(p.TreeDir("two"), "workshop.yaml"))
	if err != nil {
		t.Fatalf("read generated definition: %v", err)
	}
	if !strings.HasPrefix(string(data), "name: dev\nbase: alpine@3.20\n") {
		t.Fatalf("generated definition with --base = %q", data)
	}

	for _, name := range []string{"one", "two"} {
		tree := p.TreeDir(name)
		if out := strings.TrimSpace(gitenv.RunGit(t, tree, "status", "--porcelain")); out != "" {
			t.Fatalf("tree %s status = %q, want empty", name, out)
		}
		lines := gitenv.ExcludeLines(tree)
		if !slices.Contains(lines, "/workshop.yaml") || !slices.Contains(lines, "/.workshop.lock") {
			t.Fatalf("exclude of %s should hide the generated definition and lock, got %v", name, lines)
		}
	}
}

func TestCreateUsesWorkshopSubdirDefinition(t *testing.T) {
	repo := gitenv.NewRepo(t)
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	if err := os.MkdirAll(filepath.Join(repo, ".workshop"), 0o755); err != nil {
		t.Fatal(err)
	}
	gitenv.CommitFile(t, repo, ".workshop/dev.yaml", defaultDef)
	p, err := OpenProject(".")
	if err != nil {
		t.Fatalf("OpenProject: %v", err)
	}
	fake := fakeworkshop.New(fakeworkshop.WithHostname("dev.box.wp"))

	if _, err := p.Create(CreateOptions{Name: "one"}, fake, noopLogger); err != nil {
		t.Fatalf("Create: %v", err)
	}
	tree := p.TreeDir("one")
	if got := gitenv.SkipWorktreeBit(t, tree, ".workshop/dev.yaml"); got != "S" {
		t.Fatalf("skip-worktree bit on .workshop/dev.yaml = %q, want S", got)
	}
	st, err := p.load("one")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if st.Definition != ".workshop/dev.yaml" {
		t.Fatalf("state Definition = %q, want .workshop/dev.yaml", st.Definition)
	}
}

func TestCreateRejectsMultipleDefinitions(t *testing.T) {
	repo := gitenv.NewRepo(t)
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	if err := os.MkdirAll(filepath.Join(repo, ".workshop"), 0o755); err != nil {
		t.Fatal(err)
	}
	gitenv.CommitFile(t, repo, "workshop.yaml", defaultDef)
	gitenv.CommitFile(t, repo, ".workshop/other.yaml", "name: other\nbase: ubuntu@24.04\nsdks:\n")
	p, err := OpenProject(".")
	if err != nil {
		t.Fatalf("OpenProject: %v", err)
	}
	fake := fakeworkshop.New(fakeworkshop.WithHostname("dev.box.wp"))

	_, err = p.Create(CreateOptions{Name: "one"}, fake, noopLogger)
	if err == nil {
		t.Fatal("expected error for multiple definitions")
	}
	for _, want := range []string{"workshop.yaml", ".workshop/other.yaml"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error should mention %q, got: %v", want, err)
		}
	}
	mustNotExist(t, p.TreeDir("one"))
	mustNotExist(t, p.stateDir("one"))
	for _, child := range fake.Projects {
		if child.Launched {
			t.Fatalf("no child should have been launched, got %v", fake.Projects)
		}
	}
}

func TestCreateTargetsClone(t *testing.T) {
	p, fake := newProject(t, true)
	if err := os.WriteFile("workshop.my.yaml", []byte(extraAdditions), 0o644); err != nil {
		t.Fatal(err)
	}
	home := os.Getenv("HOME")

	if _, err := p.Create(CreateOptions{Name: "one"}, fake, noopLogger); err != nil {
		t.Fatalf("Create: %v", err)
	}
	tree := p.TreeDir("one")

	child := fake.Project(tree)
	if !child.Launched {
		t.Fatal("the clone's child fake should have been launched")
	}
	wantCopies := [][2]string{{filepath.Join(home, "seed"), "/home/workshop/.omp"}}
	if !reflect.DeepEqual(child.Copies, wantCopies) {
		t.Errorf("Copies = %v, want %v", child.Copies, wantCopies)
	}
	wantConnections := [][2]string{{"dev/extra:my-plug", "dev/system:my-slot"}}
	if !reflect.DeepEqual(child.Connections, wantConnections) {
		t.Errorf("Connections = %v, want %v", child.Connections, wantConnections)
	}
	if slices.Contains(fake.Ops(), "launch") {
		t.Errorf("the root fake recorded a launch: %v", fake.Calls)
	}
}

func TestCreateLaunchFailureKeepsSandbox(t *testing.T) {
	p, _ := newProject(t, true)
	fake := fakeworkshop.New(fakeworkshop.WithLaunchError(errors.New("boom")))

	_, err := p.Create(CreateOptions{Name: "one"}, fake, noopLogger)
	if err == nil {
		t.Fatal("expected the create to fail")
	}
	if !strings.Contains(err.Error(), "sandbox delete one --force") {
		t.Fatalf("error should contain the recovery hint, got: %v", err)
	}

	entries, err := p.List(fake)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("List = %v, want one entry", entries)
	}
	if entries[0].Status != "Off" {
		t.Errorf("status = %q, want Off", entries[0].Status)
	}
	if !entries[0].Active {
		t.Errorf("the failed sandbox should be active")
	}
}

func TestCreateFrom(t *testing.T) {
	t.Run("HEAD~1", func(t *testing.T) {
		p, fake := newProject(t, true)
		gitenv.CommitFile(t, ".", "README.md", "hi\n")
		firstCommit := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "HEAD~1"))

		if _, err := p.Create(CreateOptions{Name: "one", From: "HEAD~1"}, fake, noopLogger); err != nil {
			t.Fatalf("Create: %v", err)
		}
		treeHead := strings.TrimSpace(gitenv.RunGit(t, p.TreeDir("one"), "rev-parse", "HEAD"))
		if treeHead != firstCommit {
			t.Fatalf("tree HEAD = %q, want %q", treeHead, firstCommit)
		}
		st, err := p.load("one")
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		if st.Base != firstCommit {
			t.Fatalf("state Base = %q, want %q", st.Base, firstCommit)
		}
	})

	t.Run("unresolvable ref creates nothing", func(t *testing.T) {
		p, fake := newProject(t, true)
		_, err := p.Create(CreateOptions{Name: "one", From: "nope"}, fake, noopLogger)
		if err == nil || !strings.Contains(err.Error(), "nope") {
			t.Fatalf("error should mention the ref, got: %v", err)
		}
		mustNotExist(t, p.TreeDir("one"))
		mustNotExist(t, p.stateDir("one"))
	})
}

func TestValidName(t *testing.T) {
	valid := []string{"a", "fix-1", strings.Repeat("a", 32)}
	invalid := []string{"", "-a", "a-", "A", "a_b", strings.Repeat("a", 33), "../x"}
	for _, name := range valid {
		if err := ValidName(name); err != nil {
			t.Errorf("ValidName(%q) = %v, want nil", name, err)
		}
	}
	for _, name := range invalid {
		if err := ValidName(name); err == nil {
			t.Errorf("ValidName(%q) = nil, want error", name)
		} else if !strings.Contains(err.Error(), "invalid sandbox name") {
			t.Errorf("ValidName(%q) error should describe the rule, got: %v", name, err)
		}
	}
}

func TestCreateNames(t *testing.T) {
	p, fake := newProject(t, true)

	if _, err := p.Create(CreateOptions{}, fake, noopLogger); err != nil {
		t.Fatalf("first auto Create: %v", err)
	}
	if _, err := p.Create(CreateOptions{}, fake, noopLogger); err != nil {
		t.Fatalf("second auto Create: %v", err)
	}
	for _, name := range []string{"sandbox-1", "sandbox-2"} {
		mustExist(t, p.TreeDir(name))
		mustExist(t, p.stateDir(name))
	}

	_, err := p.Create(CreateOptions{Name: "sandbox-1"}, fake, noopLogger)
	if err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("duplicate name should fail with 'already exists', got: %v", err)
	}
}

func TestOpenProjectRefusesInsideClone(t *testing.T) {
	p, fake := newProject(t, true)
	if _, err := p.Create(CreateOptions{Name: "one"}, fake, noopLogger); err != nil {
		t.Fatalf("Create: %v", err)
	}
	tree := p.TreeDir("one")

	orig, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(tree); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(orig); err != nil {
			t.Fatalf("restore cwd: %v", err)
		}
	})

	_, err = OpenProject(".")
	if err == nil || !strings.Contains(err.Error(), "refusing to run inside a sandbox clone") {
		t.Fatalf("expected the clone refusal, got: %v", err)
	}
}

func TestOpenProjectOutsideRepository(t *testing.T) {
	_ = gitenv.NewTmp(t)
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())

	_, err := OpenProject(".")
	if err == nil || err.Error() != "sandbox commands must be run inside a git repository" {
		t.Fatalf("expected the repository error, got: %v", err)
	}
}

func TestDataRootXGDFallback(t *testing.T) {
	for _, tc := range []struct {
		name string
		xdg  string
	}{
		{name: "empty", xdg: ""},
		{name: "relative", xdg: "relative"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := gitenv.NewRepo(t)
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("XDG_DATA_HOME", tc.xdg)
			gitenv.CommitFile(t, repo, "workshop.yaml", defaultDef)

			p, err := OpenProject(".")
			if err != nil {
				t.Fatalf("OpenProject: %v", err)
			}
			wantPrefix := filepath.Join(home, ".local", "share", "my-workshop", "projects") + string(filepath.Separator)
			if !strings.HasPrefix(p.TreeDir("one"), wantPrefix) {
				t.Fatalf("TreeDir = %q, want prefix %q", p.TreeDir("one"), wantPrefix)
			}
		})
	}
}

func TestListAndSwitch(t *testing.T) {
	p, fake := newProject(t, true)
	for _, name := range []string{"one", "two", "three"} {
		if _, err := p.Create(CreateOptions{Name: name}, fake, noopLogger); err != nil {
			t.Fatalf("Create %s: %v", name, err)
		}
	}
	fake.Project(p.TreeDir("two")).State = "Stopped"
	if err := os.RemoveAll(p.TreeDir("three")); err != nil {
		t.Fatal(err)
	}

	entries, err := p.List(fake)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	statuses := make(map[string]string, len(entries))
	for _, e := range entries {
		statuses[e.Name] = e.Status
		if e.Active != (e.Name == "three") {
			t.Errorf("%s Active = %v, want active=three", e.Name, e.Active)
		}
	}
	for name, want := range map[string]string{"one": "Ready", "two": "Stopped", "three": "Missing"} {
		if statuses[name] != want {
			t.Errorf("status of %s = %q, want %q", name, statuses[name], want)
		}
	}

	if err := p.Switch("one"); err != nil {
		t.Fatalf("Switch: %v", err)
	}
	entries, err = p.List(fake)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	for _, e := range entries {
		if e.Active != (e.Name == "one") {
			t.Errorf("%s Active = %v, want active=one", e.Name, e.Active)
		}
	}

	if err := p.Switch("nope"); err == nil {
		t.Fatal("Switch to unknown name should fail")
	}
	entries, err = p.List(fake)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	for _, e := range entries {
		if e.Active != (e.Name == "one") {
			t.Errorf("active moved to %q after a failed switch", e.Name)
		}
	}
}

func TestStateSignedTipRoundTrip(t *testing.T) {
	p, fake := newProject(t, true)
	if _, err := p.Create(CreateOptions{Name: "one"}, fake, noopLogger); err != nil {
		t.Fatalf("Create: %v", err)
	}
	statePath := filepath.Join(p.stateDir("one"), "state.json")
	raw, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatalf("read state: %v", err)
	}
	if strings.Contains(string(raw), "signed_tip") {
		t.Fatalf("an empty SignedTip should be omitted, got:\n%s", raw)
	}

	st, err := p.load("one")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	st.SignedTip = "0123456789abcdef0123456789abcdef01234567"
	if err := p.save(st); err != nil {
		t.Fatalf("save: %v", err)
	}

	raw, err = os.ReadFile(statePath)
	if err != nil {
		t.Fatalf("read state: %v", err)
	}
	if !strings.Contains(string(raw), `"signed_tip": "0123456789abcdef0123456789abcdef01234567"`) {
		t.Fatalf("state should record signed_tip, got:\n%s", raw)
	}
	reloaded, err := p.load("one")
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if reloaded.SignedTip != st.SignedTip {
		t.Fatalf("SignedTip = %q, want %q", reloaded.SignedTip, st.SignedTip)
	}
}

func TestDelete(t *testing.T) {
	t.Run("without force refuses work that is not integrated", func(t *testing.T) {
		p, fake := newProject(t, true)
		if _, err := p.Create(CreateOptions{Name: "one"}, fake, noopLogger); err != nil {
			t.Fatalf("Create: %v", err)
		}
		tree := p.TreeDir("one")
		agentCommit(t, tree, "a.txt", "a\n", "a")

		err := p.Delete("one", false, fake, noopLogger)
		if err == nil || !strings.Contains(err.Error(), "has work that is not integrated into") ||
			!strings.Contains(err.Error(), "my-workshop changes pull one") || !strings.Contains(err.Error(), "--force") {
			t.Fatalf("refusal should name the un-integrated work and --force, got: %v", err)
		}
		mustExist(t, tree)
		mustExist(t, p.stateDir("one"))
		if slices.Contains(fake.Project(tree).Ops(), "remove") {
			t.Fatalf("a refusal must not remove the workshop, ops = %v", fake.Project(tree).Ops())
		}
	})

	t.Run("without force deletes an untouched sandbox", func(t *testing.T) {
		p, fake := newProject(t, true)
		if _, err := p.Create(CreateOptions{Name: "one"}, fake, noopLogger); err != nil {
			t.Fatalf("Create: %v", err)
		}
		tree := p.TreeDir("one")
		if err := p.Delete("one", false, fake, noopLogger); err != nil {
			t.Fatalf("Delete: %v", err)
		}
		mustNotExist(t, tree)
		mustNotExist(t, p.stateDir("one"))
	})

	t.Run("fetched but not integrated still refuses", func(t *testing.T) {
		p, fake, tree := fetchProject(t)
		agentCommit(t, tree, "a.txt", "a\n", "a")
		if err := p.Fetch("one", fake, noopLogger); err != nil {
			t.Fatalf("Fetch: %v", err)
		}
		err := p.Delete("one", false, fake, noopLogger)
		if err == nil || !strings.Contains(err.Error(), "has work that is not integrated into") || !strings.Contains(err.Error(), "branch sandbox/one") {
			t.Fatalf("refusal should name the fetched but un-integrated branch, got: %v", err)
		}
		mustExist(t, tree)
		mustExist(t, p.EscrowDir("one"))
	})

	t.Run("integrated work deletes", func(t *testing.T) {
		p, fake, tree := pullProject(t)
		agentCommit(t, tree, "a.txt", "a\n", "a")
		if err := p.Pull("one", PullOptions{}, fake, noopLogger); err != nil {
			t.Fatalf("Pull: %v", err)
		}
		if err := p.Delete("one", false, fake, noopLogger); err != nil {
			t.Fatalf("Delete: %v", err)
		}
		mustNotExist(t, tree)
		mustNotExist(t, p.EscrowDir("one"))
	})

	t.Run("re-signed work deletes", func(t *testing.T) {
		p, fake, tree := resignProject(t)
		agentCommit(t, tree, "a.txt", "hello", "Add a")
		if err := p.Pull("one", PullOptions{ReSign: true}, fake, noopLogger); err != nil {
			t.Fatalf("Pull --re-sign: %v", err)
		}
		if err := p.Delete("one", false, fake, noopLogger); err != nil {
			t.Fatalf("Delete: %v", err)
		}
		mustNotExist(t, tree)
	})

	t.Run("legacy namespace ref counts as integrated", func(t *testing.T) {
		p, fake, tree := fetchProject(t)
		agentCommit(t, tree, "a.txt", "a\n", "a")
		if err := p.Fetch("one", fake, noopLogger); err != nil {
			t.Fatalf("Fetch: %v", err)
		}
		gitenv.RunGit(t, ".", "fetch", p.EscrowDir("one"), "sandbox/one:refs/remotes/sandbox/one/sandbox/one")
		if err := p.Delete("one", false, fake, noopLogger); err != nil {
			t.Fatalf("Delete: %v", err)
		}
		mustNotExist(t, tree)
	})

	t.Run("escrow-only branch refuses after the agent deletes it", func(t *testing.T) {
		p, fake, tree := fetchProject(t)
		agent(t, tree, "checkout", "-b", "spike")
		agentCommit(t, tree, "s.txt", "s\n", "spike work")
		agent(t, tree, "checkout", "sandbox/one")
		if err := p.Fetch("one", fake, noopLogger); err != nil {
			t.Fatalf("Fetch: %v", err)
		}
		agent(t, tree, "branch", "-D", "spike")

		err := p.Delete("one", false, fake, noopLogger)
		if err == nil || !strings.Contains(err.Error(), "branch spike") {
			t.Fatalf("refusal should name the escrow-only branch, got: %v", err)
		}
		mustExist(t, tree)
	})

	t.Run("missing tree with unintegrated escrow refuses", func(t *testing.T) {
		p, fake, tree := fetchProject(t)
		agentCommit(t, tree, "a.txt", "a\n", "a")
		if err := p.Fetch("one", fake, noopLogger); err != nil {
			t.Fatalf("Fetch: %v", err)
		}
		if err := os.RemoveAll(tree); err != nil {
			t.Fatal(err)
		}

		err := p.Delete("one", false, fake, noopLogger)
		if err == nil || !strings.Contains(err.Error(), "branch sandbox/one") {
			t.Fatalf("refusal should name the escrow branch, got: %v", err)
		}
		if err := p.Delete("one", true, fake, noopLogger); err != nil {
			t.Fatalf("Delete --force: %v", err)
		}
		mustNotExist(t, p.EscrowDir("one"))
	})

	t.Run("without force refuses a dirty working tree", func(t *testing.T) {
		p, fake, tree := fetchProject(t)
		if err := os.WriteFile(filepath.Join(tree, "notes.md"), []byte("n\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		err := p.Delete("one", false, fake, noopLogger)
		if err == nil || !strings.Contains(err.Error(), "uncommitted changes or untracked files") {
			t.Fatalf("refusal should name the dirty tree, got: %v", err)
		}
		mustExist(t, tree)
	})

	t.Run("without force deletes a branch back at its base", func(t *testing.T) {
		p, fake, tree := fetchProject(t)
		agentCommit(t, tree, "a.txt", "a\n", "a")
		agent(t, tree, "reset", "--hard", "HEAD~1")
		if err := p.Delete("one", false, fake, noopLogger); err != nil {
			t.Fatalf("Delete: %v", err)
		}
		mustNotExist(t, tree)
	})

	t.Run("without force refuses a stopped workshop", func(t *testing.T) {
		p, fake := newProject(t, true)
		if _, err := p.Create(CreateOptions{Name: "one"}, fake, noopLogger); err != nil {
			t.Fatalf("Create: %v", err)
		}
		tree := p.TreeDir("one")
		fake.Project(tree).State = "Stopped"

		err := p.Delete("one", false, fake, noopLogger)
		if err == nil || !strings.Contains(err.Error(), "because its workshop is Stopped") {
			t.Fatalf("refusal should name the workshop state, got: %v", err)
		}
		if slices.Contains(fake.Project(tree).Ops(), "start") {
			t.Fatalf("delete must not start the workshop, ops = %v", fake.Project(tree).Ops())
		}
		mustExist(t, tree)
	})

	t.Run("without force accepts an already-gone tree", func(t *testing.T) {
		p, fake := newProject(t, true)
		if _, err := p.Create(CreateOptions{Name: "one"}, fake, noopLogger); err != nil {
			t.Fatalf("Create: %v", err)
		}
		tree := p.TreeDir("one")
		if err := os.RemoveAll(tree); err != nil {
			t.Fatal(err)
		}
		log, logs := capture()
		if err := p.Delete("one", false, fake, log); err != nil {
			t.Fatalf("Delete: %v", err)
		}
		if !slices.ContainsFunc(*logs, func(l string) bool { return strings.Contains(l, "already gone") }) {
			t.Fatalf("logs should say the tree was already gone, got %v", *logs)
		}
		mustNotExist(t, p.stateDir("one"))
	})

	t.Run("with force starts a stopped workshop first", func(t *testing.T) {
		p, fake := newProject(t, true)
		if _, err := p.Create(CreateOptions{Name: "one"}, fake, noopLogger); err != nil {
			t.Fatalf("Create: %v", err)
		}
		tree := p.TreeDir("one")
		fake.Project(tree).State = "Stopped"

		if err := p.Delete("one", true, fake, noopLogger); err != nil {
			t.Fatalf("Delete: %v", err)
		}
		ops := fake.Project(tree).Ops()
		idx := slices.Index(ops, "status")
		if idx == -1 {
			t.Fatalf("no status call recorded: %v", ops)
		}
		want := []string{"status", "start", "reset_ownership", "remove"}
		if !reflect.DeepEqual(ops[idx:], want) {
			t.Fatalf("ops after status = %v, want %v", ops[idx:], want)
		}
		mustNotExist(t, tree)
		mustNotExist(t, p.stateDir("one"))
		if active, err := p.active(); err != nil || active != "" {
			t.Fatalf("active = %q (err %v), want empty", active, err)
		}
	})

	t.Run("with force skips remove for an Off workshop", func(t *testing.T) {
		p, _ := newProject(t, true)
		fake := fakeworkshop.New(fakeworkshop.WithLaunchError(errors.New("boom")))
		if _, err := p.Create(CreateOptions{Name: "one"}, fake, noopLogger); err == nil {
			t.Fatal("expected the create to fail")
		}
		tree := p.TreeDir("one")
		child := fake.Project(tree)

		if err := p.Delete("one", true, fake, noopLogger); err != nil {
			t.Fatalf("Delete: %v", err)
		}
		if slices.Contains(child.Ops(), "remove") {
			t.Fatalf("Off workshop should not be removed, ops = %v", child.Ops())
		}
		mustNotExist(t, tree)
		mustNotExist(t, p.stateDir("one"))
	})

	t.Run("with force survives a sabotaged definition", func(t *testing.T) {
		p, fake := newProject(t, true)
		if _, err := p.Create(CreateOptions{Name: "one"}, fake, noopLogger); err != nil {
			t.Fatalf("Create: %v", err)
		}
		tree := p.TreeDir("one")
		if err := os.Remove(filepath.Join(tree, "workshop.yaml")); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(tree, ".workshop"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tree, ".workshop", "evil.yaml"), []byte("name: evil\nbase: ubuntu@24.04\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		if err := p.Delete("one", true, fake, noopLogger); err != nil {
			t.Fatalf("Delete: %v", err)
		}
		if !slices.Contains(fake.Project(tree).Ops(), "remove") {
			t.Fatalf("workshop should have been removed, ops = %v", fake.Project(tree).Ops())
		}
		mustNotExist(t, tree)
	})

	t.Run("with force never writes through a planted symlink", func(t *testing.T) {
		p, fake := newProject(t, true)
		if _, err := p.Create(CreateOptions{Name: "one"}, fake, noopLogger); err != nil {
			t.Fatalf("Create: %v", err)
		}
		tree := p.TreeDir("one")
		victim := filepath.Join(t.TempDir(), "victim")
		if err := os.WriteFile(victim, []byte("keep"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(tree, "workshop.yaml")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(victim, filepath.Join(tree, "workshop.yaml")); err != nil {
			t.Fatal(err)
		}

		if err := p.Delete("one", true, fake, noopLogger); err != nil {
			t.Fatalf("Delete: %v", err)
		}
		data, err := os.ReadFile(victim)
		if err != nil {
			t.Fatalf("read victim: %v", err)
		}
		if string(data) != "keep" {
			t.Fatalf("victim content = %q, want keep", data)
		}
	})

	t.Run("with force accepts an already-gone tree", func(t *testing.T) {
		p, fake := newProject(t, true)
		if _, err := p.Create(CreateOptions{Name: "one"}, fake, noopLogger); err != nil {
			t.Fatalf("Create: %v", err)
		}
		tree := p.TreeDir("one")
		child := fake.Project(tree)
		callsBefore := len(child.Calls)
		if err := os.RemoveAll(tree); err != nil {
			t.Fatal(err)
		}

		if err := p.Delete("one", true, fake, noopLogger); err != nil {
			t.Fatalf("Delete: %v", err)
		}
		if len(child.Calls) != callsBefore {
			t.Fatalf("workshop calls recorded during delete: %v", child.Calls[callsBefore:])
		}
		mustNotExist(t, p.stateDir("one"))
		if active, err := p.active(); err != nil || active != "" {
			t.Fatalf("active = %q (err %v), want empty", active, err)
		}
	})
}

func TestStateMigrationBaseBranch(t *testing.T) {
	p, _ := newProject(t, true)
	head := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "HEAD"))
	dir := p.stateDir("one")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	old := fmt.Sprintf(`{"name":"one","branch":"sandbox/one","base":%q,"definition":"workshop.yaml","created":"2026-01-01T00:00:00Z","base_branch":"main"}`, head)
	path := filepath.Join(dir, "state.json")
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}

	st, err := p.load("one")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if st.BaseRef != "main" {
		t.Fatalf("BaseRef = %q, want main from base_branch", st.BaseRef)
	}
	if st.BaseBranch != "" {
		t.Fatalf("BaseBranch = %q, want it cleared after load", st.BaseBranch)
	}
	if baseRefRemote(p.Repo, st.BaseRef) {
		t.Fatalf("migrated base ref %q should render as a base branch", st.BaseRef)
	}
	if err := p.save(st); err != nil {
		t.Fatalf("save: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "base_branch") {
		t.Fatalf("saved state.json still contains base_branch:\n%s", data)
	}
	if !strings.Contains(string(data), `"base_ref": "main"`) {
		t.Fatalf("saved state.json should record base_ref main:\n%s", data)
	}
}

func TestCreateRecordsHostBranchAndReturnsCreated(t *testing.T) {
	p, fake := newProject(t, true)
	head := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "HEAD"))

	created, err := p.Create(CreateOptions{Name: "one", HostBranch: "fix-login"}, fake, noopLogger)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if created.Name != "one" || created.Base != head || created.Host != "dev.box.wp" {
		t.Fatalf("Created = %+v, want {Name:one Base:%s Host:dev.box.wp}", created, head)
	}

	st, err := p.load("one")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if st.HostBranch != "fix-login" {
		t.Errorf("HostBranch = %q, want fix-login", st.HostBranch)
	}
	data, err := os.ReadFile(filepath.Join(p.stateDir("one"), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"host_branch": "fix-login"`) {
		t.Fatalf("state.json should record host_branch, got:\n%s", data)
	}
}

func TestListRunningReturnsOnlyReadySandboxes(t *testing.T) {
	p, fake := newProject(t, true)
	gitenv.CommitFile(t, ".", "README.md", "hi\n")

	// Create two sandboxes: one will be Ready, one Stopped.
	if _, err := p.Create(CreateOptions{Name: "one"}, fake, noopLogger); err != nil {
		t.Fatalf("Create one: %v", err)
	}
	if _, err := p.Create(CreateOptions{Name: "two"}, fake, noopLogger); err != nil {
		t.Fatalf("Create two: %v", err)
	}
	// Stop "two".
	fake.Project(p.TreeDir("two")).State = "Stopped"

	running, err := p.ListRunning(fake)
	if err != nil {
		t.Fatalf("ListRunning: %v", err)
	}
	if len(running) != 1 {
		t.Fatalf("ListRunning returned %d entries, want 1: %+v", len(running), running)
	}
	if running[0].Name != "one" {
		t.Fatalf("Name = %q, want one", running[0].Name)
	}
	if running[0].Hostname != "dev.box.wp" {
		t.Fatalf("Hostname = %q, want dev.box.wp", running[0].Hostname)
	}
	if running[0].Path != p.TreeDir("one") {
		t.Fatalf("Path = %q, want %s", running[0].Path, p.TreeDir("one"))
	}
}

func TestListRunningEmptyWhenNoneReady(t *testing.T) {
	p, fake := newProject(t, true)
	gitenv.CommitFile(t, ".", "README.md", "hi\n")

	if _, err := p.Create(CreateOptions{Name: "one"}, fake, noopLogger); err != nil {
		t.Fatalf("Create: %v", err)
	}
	fake.Project(p.TreeDir("one")).State = "Stopped"

	running, err := p.ListRunning(fake)
	if err != nil {
		t.Fatalf("ListRunning: %v", err)
	}
	if len(running) != 0 {
		t.Fatalf("ListRunning returned %d entries, want 0", len(running))
	}
}

func TestListRunningEmptyWhenNoSandboxes(t *testing.T) {
	p, _ := newProject(t, true)

	running, err := p.ListRunning(fakeworkshop.New())
	if err != nil {
		t.Fatalf("ListRunning: %v", err)
	}
	if len(running) != 0 {
		t.Fatalf("ListRunning returned %d entries, want 0", len(running))
	}
}

func TestListRunningHostnameDashWhenInfoFails(t *testing.T) {
	p, _ := newProject(t, true)
	gitenv.CommitFile(t, ".", "README.md", "hi\n")

	infoFailing := fakeworkshop.New(fakeworkshop.WithInfoFailing())
	if _, err := p.Create(CreateOptions{Name: "one"}, infoFailing, noopLogger); err != nil {
		t.Fatalf("Create: %v", err)
	}
	// The workshop is Ready but Info returns ("", false).
	infoFailing.Project(p.TreeDir("one")).State = "Ready"

	running, err := p.ListRunning(infoFailing)
	if err != nil {
		t.Fatalf("ListRunning: %v", err)
	}
	if len(running) != 1 {
		t.Fatalf("ListRunning returned %d entries, want 1", len(running))
	}
	if running[0].Hostname != "-" {
		t.Fatalf("Hostname = %q, want -", running[0].Hostname)
	}
}

func TestListRunningSortedByName(t *testing.T) {
	p, fake := newProject(t, true)
	gitenv.CommitFile(t, ".", "README.md", "hi\n")

	for _, name := range []string{"zebra", "alpha", "moon"} {
		if _, err := p.Create(CreateOptions{Name: name}, fake, noopLogger); err != nil {
			t.Fatalf("Create %s: %v", name, err)
		}
	}

	running, err := p.ListRunning(fake)
	if err != nil {
		t.Fatalf("ListRunning: %v", err)
	}
	if len(running) != 3 {
		t.Fatalf("ListRunning returned %d entries, want 3", len(running))
	}
	want := []string{"alpha", "moon", "zebra"}
	for i, e := range running {
		if e.Name != want[i] {
			t.Fatalf("running[%d].Name = %q, want %q", i, e.Name, want[i])
		}
	}
}
