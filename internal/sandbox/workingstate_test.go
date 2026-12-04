package sandbox

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bjornt/my-workshop/internal/testsupport/fakeworkshop"
	"github.com/bjornt/my-workshop/internal/testsupport/gitenv"
)

// applyPatchForTest checks and applies one patch the way pullState does,
// returning the report files and the already-applied flag.
func applyPatchForTest(t *testing.T, repo, patch string, staged bool) (files []string, already bool, err error) {
	t.Helper()
	res, problems, err := checkHostPatch(repo, patch, staged)
	if err != nil {
		return nil, false, err
	}
	if problems != nil {
		return nil, false, refusal("working state:", problems, "Nothing was written.", false)
	}
	if err := applyHostPatch(repo, patch, staged, res.already); err != nil {
		return nil, false, err
	}
	return res.files, res.already, nil
}

// createPatch builds a minimal patch that creates one regular file.
func createPatch(path, content string) string {
	return "diff --git a/" + path + " b/" + path + "\n" +
		"new file mode 100644\n" +
		"--- /dev/null\n" +
		"+++ b/" + path + "\n" +
		"@@ -0,0 +1 @@\n" +
		"+" + content + "\n"
}

// createModePatch builds a minimal patch that creates one entry of the given
// mode.
func createModePatch(mode, path, content string) string {
	return "diff --git a/" + path + " b/" + path + "\n" +
		"new file mode " + mode + "\n" +
		"--- /dev/null\n" +
		"+++ b/" + path + "\n" +
		"@@ -0,0 +1 @@\n" +
		"+" + content + "\n"
}

func readFileT(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

func TestCheckHostPatchEnforcement(t *testing.T) {
	tests := []struct {
		name  string
		patch string
		want  string
	}{
		{"traversal", createPatch("../escape", "x"), "is not a safe path"},
		{"dotgit", createPatch(".git/config", "x"), "is not a safe path"},
		{"symlink", createModePatch("120000", "link", "/etc/hostname"), "is a symbolic link"},
		{"gitlink", createModePatch("160000", "sub", "Subproject commit 0000000000000000000000000000000000000001"), "is a submodule or nested repository"},
		{"definition", createPatch("notes/workshop.my.yaml", "x"), "is a Workshop definition or additions file"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			repo := gitenv.NewRepo(t)
			gitenv.CommitFile(t, repo, "keep", "k\n")
			_, _, err := applyPatchForTest(t, repo, tc.patch, false)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

func TestCheckHostPatchAcceptsRegularEdits(t *testing.T) {
	t.Run("create", func(t *testing.T) {
		repo := gitenv.NewRepo(t)
		gitenv.CommitFile(t, repo, "keep", "k\n")
		files, already, err := applyPatchForTest(t, repo, createPatch("new.txt", "hello"), false)
		if err != nil || already || len(files) != 1 || files[0] != "new.txt" {
			t.Fatalf("files=%v already=%v err=%v, want new.txt applied", files, already, err)
		}
		if got := readFileT(t, filepath.Join(repo, "new.txt")); got != "hello\n" {
			t.Fatalf("new.txt = %q", got)
		}
	})

	t.Run("rename", func(t *testing.T) {
		repo := gitenv.NewRepo(t)
		gitenv.CommitFile(t, repo, "a.txt", "x\n")
		patch := "diff --git a/a.txt b/b.txt\nsimilarity index 100%\nrename from a.txt\nrename to b.txt\n"
		files, already, err := applyPatchForTest(t, repo, patch, false)
		if err != nil || already || len(files) != 1 || files[0] != "b.txt" {
			t.Fatalf("files=%v already=%v err=%v, want b.txt", files, already, err)
		}
		if _, err := os.Lstat(filepath.Join(repo, "a.txt")); !os.IsNotExist(err) {
			t.Fatal("a.txt should be gone")
		}
		if got := readFileT(t, filepath.Join(repo, "b.txt")); got != "x\n" {
			t.Fatalf("b.txt = %q", got)
		}
	})

	t.Run("mode change", func(t *testing.T) {
		repo := gitenv.NewRepo(t)
		gitenv.CommitFile(t, repo, "c.txt", "x\n")
		patch := "diff --git a/c.txt b/c.txt\nold mode 100644\nnew mode 100755\n"
		if _, _, err := applyPatchForTest(t, repo, patch, false); err != nil {
			t.Fatalf("mode change should apply: %v", err)
		}
		fi, err := os.Lstat(filepath.Join(repo, "c.txt"))
		if err != nil || fi.Mode()&0o111 == 0 {
			t.Fatalf("c.txt should be executable: %v", err)
		}
	})

	t.Run("utf8 and spaces path", func(t *testing.T) {
		repo := gitenv.NewRepo(t)
		gitenv.CommitFile(t, repo, "keep", "k\n")
		path := "caf\u00e9 weird name.txt"
		if _, _, err := applyPatchForTest(t, repo, createPatch(path, "cafe"), false); err != nil {
			t.Fatalf("create %q: %v", path, err)
		}
		if got := readFileT(t, filepath.Join(repo, path)); got != "cafe\n" {
			t.Fatalf("content = %q", got)
		}
	})
}

func TestCheckHostPatchAlreadyAppliedAndBinary(t *testing.T) {
	t.Run("already applied", func(t *testing.T) {
		repo := gitenv.NewRepo(t)
		gitenv.CommitFile(t, repo, "f.txt", "aaa\nbbb\n")
		changed := "aaa\nCCC\n"
		if err := os.WriteFile(filepath.Join(repo, "f.txt"), []byte(changed), 0o644); err != nil {
			t.Fatal(err)
		}
		gitenv.RunGit(t, repo, "add", "--", "f.txt")
		patch := gitenv.RunGit(t, repo, "diff", "--cached", "--binary")
		if _, _, err := applyPatchForTest(t, repo, patch, true); err != nil {
			t.Fatalf("first apply: %v", err)
		}
		_, already, err := applyPatchForTest(t, repo, patch, true)
		if err != nil || !already {
			t.Fatalf("already=%v err=%v, want already applied", already, err)
		}
		if got := readFileT(t, filepath.Join(repo, "f.txt")); got != changed {
			t.Fatalf("f.txt = %q", got)
		}
	})

	t.Run("binary round-trip", func(t *testing.T) {
		repo := gitenv.NewRepo(t)
		gitenv.CommitFile(t, repo, "keep", "k\n")
		blob := []byte{0x00, 0x01, 0x02, 0xff, 0x10, 0x00, '\n', '\r', 0x7f}
		if err := os.WriteFile(filepath.Join(repo, "bin.dat"), blob, 0o644); err != nil {
			t.Fatal(err)
		}
		gitenv.RunGit(t, repo, "add", "--", "bin.dat")
		patch := gitenv.RunGit(t, repo, "diff", "--cached", "--binary")
		gitenv.RunGit(t, repo, "reset", "-q")
		if err := os.Remove(filepath.Join(repo, "bin.dat")); err != nil {
			t.Fatal(err)
		}
		if _, _, err := applyPatchForTest(t, repo, patch, true); err != nil {
			t.Fatalf("binary apply: %v", err)
		}
		got, err := os.ReadFile(filepath.Join(repo, "bin.dat"))
		if err != nil || !bytes.Equal(got, blob) {
			t.Fatalf("bin.dat = %v (err %v), want %v", got, err, blob)
		}
		if out := gitenv.RunGit(t, repo, "status", "--porcelain"); !strings.Contains(out, "A  bin.dat") {
			t.Fatalf("bin.dat should be staged, got %q", out)
		}
	})
}

// workingProject builds a host repository with two tracked files, then creates
// sandbox one tied to main, so both directions of the working-state transfer
// have tracked paths to edit.
func workingProject(t *testing.T) (*Project, *fakeworkshop.FakeWorkshop, string) {
	t.Helper()
	ps, fake := newProject(t, true)
	gitenv.CommitFile(t, ".", "staged.txt", "one\n")
	gitenv.CommitFile(t, ".", "unstaged.txt", "two\n")
	if _, err := ps.Create(CreateOptions{Name: "one", HostBranch: "main"}, fake, noopLogger); err != nil {
		t.Fatalf("Create: %v", err)
	}
	return ps, fake, ps.TreeDir("one")
}

func TestPullWorkingStateByKind(t *testing.T) {
	p, fake, tree := workingProject(t)
	if err := os.WriteFile(filepath.Join(tree, "staged.txt"), []byte("agent staged\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	agent(t, tree, "add", "--", "staged.txt")
	if err := os.WriteFile(filepath.Join(tree, "unstaged.txt"), []byte("agent unstaged\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tree, "notes.md"), []byte("agent notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	log, logs := capture()
	if err := p.Pull("one", PullOptions{}, fake, log); err != nil {
		t.Fatalf("Pull: %v", err)
	}

	status := gitenv.RunGit(t, ".", "status", "--porcelain")
	for _, want := range []string{"M  staged.txt", " M unstaged.txt", "?? notes.md"} {
		if !strings.Contains(status, want) {
			t.Fatalf("status should contain %q, got %q", want, status)
		}
	}
	if got := readFileT(t, "staged.txt"); got != "agent staged\n" {
		t.Fatalf("host staged.txt = %q", got)
	}
	if got := readFileT(t, "unstaged.txt"); got != "agent unstaged\n" {
		t.Fatalf("host unstaged.txt = %q", got)
	}
	if got := readFileT(t, "notes.md"); got != "agent notes\n" {
		t.Fatalf("host notes.md = %q", got)
	}
	if logLine(*logs, "Working state from sandbox one:") == "" {
		t.Fatalf("logs should have the working-state header, got:\n%s", strings.Join(*logs, "\n"))
	}
	for _, want := range []string{"staged.txt: applied (staged)", "unstaged.txt: applied (unstaged)", "notes.md: new"} {
		if logLine(*logs, want) == "" {
			t.Fatalf("logs should contain %q, got:\n%s", want, strings.Join(*logs, "\n"))
		}
	}
}

func TestPullWorkingStateEmpty(t *testing.T) {
	p, fake, _ := workingProject(t)
	log, logs := capture()
	if err := p.Pull("one", PullOptions{}, fake, log); err != nil {
		t.Fatalf("Pull: %v", err)
	}
	if logLine(*logs, "No working-tree state in sandbox one.") == "" {
		t.Fatalf("logs should report the empty state, got:\n%s", strings.Join(*logs, "\n"))
	}
}

func TestPullWorkingStateCommitsOnly(t *testing.T) {
	p, fake, tree := workingProject(t)
	if err := os.WriteFile(filepath.Join(tree, "staged.txt"), []byte("agent staged\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	agent(t, tree, "add", "--", "staged.txt")

	log, logs := capture()
	if err := p.Pull("one", PullOptions{CommitsOnly: true}, fake, log); err != nil {
		t.Fatalf("Pull: %v", err)
	}
	if logLine(*logs, "Working state from sandbox one:") != "" || logLine(*logs, "No working-tree state") != "" {
		t.Fatalf("--commits-only must not print working-state lines, got:\n%s", strings.Join(*logs, "\n"))
	}
	if out := gitenv.RunGit(t, ".", "status", "--porcelain"); strings.Contains(out, "staged.txt") {
		t.Fatalf("--commits-only must not copy working state, got %q", out)
	}
}

func TestPullWorkingStateSkippedWhenNotIntegrated(t *testing.T) {
	p, fake, tree := workingProject(t)
	if err := os.WriteFile(filepath.Join(tree, "staged.txt"), []byte("agent staged\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	agent(t, tree, "add", "--", "staged.txt")

	gitenv.RunGit(t, ".", "checkout", "--detach")
	log, logs := capture()
	if err := p.Pull("one", PullOptions{}, fake, log); err != nil {
		t.Fatalf("Pull: %v", err)
	}
	if logLine(*logs, "working-tree state not pulled: your branch is not at the sandbox's tip") == "" {
		t.Fatalf("logs should report the skipped state, got:\n%s", strings.Join(*logs, "\n"))
	}
	if out := gitenv.RunGit(t, ".", "status", "--porcelain"); strings.Contains(out, "staged.txt") {
		t.Fatalf("a skipped integrate must not copy working state, got %q", out)
	}
}

func TestPullWorkingStateMismatchRefusesWithUndo(t *testing.T) {
	p, fake, tree := workingProject(t)
	agentCommit(t, tree, "new.md", "new\n", "new file")
	if err := os.WriteFile(filepath.Join(tree, "unstaged.txt"), []byte("agent unstaged\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("unstaged.txt", []byte("host local\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	tip := strings.TrimSpace(gitenv.RunGit(t, tree, "rev-parse", "sandbox/one"))
	log, logs := capture()
	err := p.Pull("one", PullOptions{}, fake, log)
	if err == nil {
		t.Fatal("expected the working-state step to refuse")
	}
	for _, want := range []string{`working state from sandbox "one" was not pulled:`, "unstaged.txt: patch does not apply", "Nothing was written to " + p.Repo + "."} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error should contain %q, got: %v", want, err)
		}
	}
	if got := readFileT(t, "unstaged.txt"); got != "host local\n" {
		t.Fatalf("unstaged.txt = %q, want the host edit untouched", got)
	}
	if got := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "main")); got != tip {
		t.Fatalf("main = %q, want the fetched tip %q", got, tip)
	}
	if last := (*logs)[len(*logs)-1]; !strings.HasPrefix(last, "undo with: git reset --hard") {
		t.Fatalf("the undo line must be last, got:\n%s", strings.Join(*logs, "\n"))
	}
}

func TestPullWorkingStateRetryConvergesWithForce(t *testing.T) {
	p, fake, tree := workingProject(t)
	if err := os.WriteFile(filepath.Join(tree, "staged.txt"), []byte("agent staged\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	agent(t, tree, "add", "--", "staged.txt")
	if err := os.WriteFile(filepath.Join(tree, "note.md"), []byte("agent note\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("note.md", []byte("host note\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	log, logs := capture()
	err := p.Pull("one", PullOptions{}, fake, log)
	if err == nil || !strings.Contains(err.Error(), "note.md: exists with different content") {
		t.Fatalf("first pull should refuse the differing note, got: %v", err)
	}
	if logLine(*logs, "staged.txt: applied (staged)") == "" {
		t.Fatalf("the staged patch should have been applied before the untracked refusal, got:\n%s", strings.Join(*logs, "\n"))
	}

	log, logs = capture()
	if err := p.Pull("one", PullOptions{Force: true}, fake, log); err != nil {
		t.Fatalf("retry with --force: %v", err)
	}
	if logLine(*logs, "staged.txt: already applied (staged)") == "" {
		t.Fatalf("the staged patch should be reported already applied, got:\n%s", strings.Join(*logs, "\n"))
	}
	if logLine(*logs, "note.md: overwritten") == "" {
		t.Fatalf("the untracked note should be overwritten, got:\n%s", strings.Join(*logs, "\n"))
	}
	if got := readFileT(t, "note.md"); got != "agent note\n" {
		t.Fatalf("note.md = %q", got)
	}
}

func TestPullWorkingStateRecordsNothingBeyondFetch(t *testing.T) {
	p, fake, tree := workingProject(t)
	if err := os.WriteFile(filepath.Join(tree, "staged.txt"), []byte("agent staged\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	agent(t, tree, "add", "--", "staged.txt")

	before, err := p.load("one")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if err := p.Pull("one", PullOptions{}, fake, noopLogger); err != nil {
		t.Fatalf("Pull: %v", err)
	}
	after, err := p.load("one")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	// The fetch records the branch tip and its own LastFetch; nothing about
	// the working-state transfer may change anything else.
	if after.Base != before.Base || after.HostBranch != before.HostBranch ||
		after.Definition != before.Definition || after.Branch != before.Branch ||
		after.BaseRef != before.BaseRef || after.SignedTip != before.SignedTip ||
		!sameStringMap(after.Pushed, before.Pushed) {
		t.Fatalf("state changed beyond the fetch outcome:\nbefore %+v\nafter  %+v", before, after)
	}
}

func sameStringMap(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func TestPushWorkingStateByKind(t *testing.T) {
	p, fake, tree := workingProject(t)
	if err := os.WriteFile("staged.txt", []byte("host staged\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitenv.RunGit(t, ".", "add", "--", "staged.txt")
	if err := os.WriteFile("unstaged.txt", []byte("host unstaged\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("notes.md", []byte("host notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	log, logs := capture()
	if err := p.Push("one", nil, PushOptions{}, fake, log); err != nil {
		t.Fatalf("Push: %v", err)
	}

	status := gitenv.RunGit(t, tree, "status", "--porcelain")
	for _, want := range []string{"M  staged.txt", " M unstaged.txt", "?? notes.md"} {
		if !strings.Contains(status, want) {
			t.Fatalf("sandbox status should contain %q, got %q", want, status)
		}
	}
	if got := readFileT(t, filepath.Join(tree, "staged.txt")); got != "host staged\n" {
		t.Fatalf("sandbox staged.txt = %q", got)
	}
	if got := readFileT(t, filepath.Join(tree, "notes.md")); got != "host notes\n" {
		t.Fatalf("sandbox notes.md = %q", got)
	}
	// The host's working state is untouched by the push.
	hostStatus := gitenv.RunGit(t, ".", "status", "--porcelain")
	for _, want := range []string{"M  staged.txt", " M unstaged.txt", "?? notes.md"} {
		if !strings.Contains(hostStatus, want) {
			t.Fatalf("host status should contain %q, got %q", want, hostStatus)
		}
	}
	if logLine(*logs, "warning: pushing every untracked, non-ignored file to sandbox one;") == "" {
		t.Fatalf("the unscoped untracked selection should warn, got:\n%s", strings.Join(*logs, "\n"))
	}
}

// A bare push resolves the sandbox by default; every report line, including
// the working-state step's, must name the resolved sandbox.
func TestPushDefaultResolutionNamesSandbox(t *testing.T) {
	p, fake, _ := workingProject(t)
	if err := os.WriteFile("notes.md", []byte("host notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	log, logs := capture()
	if err := p.Push("one", nil, PushOptions{}, fake, log); err != nil {
		t.Fatalf("Push: %v", err)
	}
	for _, l := range *logs {
		if strings.Contains(l, `sandbox ""`) || strings.Contains(l, "sandbox ;") || strings.Contains(l, "sandbox :") {
			t.Fatalf("a report line does not name the resolved sandbox: %q\nall:\n%s", l, strings.Join(*logs, "\n"))
		}
	}
	if logLine(*logs, "warning: pushing every untracked, non-ignored file to sandbox one;") == "" {
		t.Fatalf("the warning should name the resolved sandbox, got:\n%s", strings.Join(*logs, "\n"))
	}
	if logLine(*logs, "Pushed untracked files to sandbox one:") == "" {
		t.Fatalf("the untracked report should name the resolved sandbox, got:\n%s", strings.Join(*logs, "\n"))
	}
}

func TestPushWorkingStateEmptySendsNothing(t *testing.T) {
	p, fake, tree := workingProject(t)
	child := fake.Project(tree)

	log, _ := capture()
	if err := p.Push("one", nil, PushOptions{}, fake, log); err != nil {
		t.Fatalf("Push: %v", err)
	}
	execCount := 0
	for _, op := range child.Ops() {
		if op == "exec" {
			execCount++
		}
	}
	if execCount != 1 {
		t.Fatalf("the empty working state should contact no workshop beyond the commit push, ops = %v", child.Ops())
	}
}

func TestPushWorkingStateMismatchLeavesSandboxUntouched(t *testing.T) {
	p, fake, tree := workingProject(t)
	agentCommit(t, tree, "staged.txt", "agent version\n", "agent change")
	if err := os.WriteFile("staged.txt", []byte("host staged\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitenv.RunGit(t, ".", "add", "--", "staged.txt")
	if err := os.WriteFile("notes.md", []byte("host notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	err := p.Push("one", nil, PushOptions{}, fake, noopLogger)
	if err == nil {
		t.Fatal("expected the working-state step to refuse")
	}
	for _, want := range []string{`working state was not pushed to sandbox "one":`, "staged.txt: patch does not apply", "Nothing was written in the sandbox."} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error should contain %q, got: %v", want, err)
		}
	}
	if got := readFileT(t, filepath.Join(tree, "staged.txt")); got != "agent version\n" {
		t.Fatalf("sandbox staged.txt = %q, want the agent version untouched", got)
	}
	if _, err := os.Lstat(filepath.Join(tree, "notes.md")); !os.IsNotExist(err) {
		t.Fatal("the untracked half must be skipped after a mismatch refusal")
	}
}

func TestPushWorkingStateBinaryRoundTrip(t *testing.T) {
	p, fake, tree := workingProject(t)
	blob := []byte{0x00, 0x01, 0x02, 0xff, 0x10, 0x00, '\n', '\r', 0x7f}
	if err := os.WriteFile("blob.bin", blob, 0o644); err != nil {
		t.Fatal(err)
	}
	gitenv.RunGit(t, ".", "add", "--", "blob.bin")

	if err := p.Push("one", nil, PushOptions{}, fake, noopLogger); err != nil {
		t.Fatalf("Push: %v", err)
	}
	status := gitenv.RunGit(t, tree, "status", "--porcelain")
	if !strings.Contains(status, "A  blob.bin") {
		t.Fatalf("sandbox should have blob.bin staged, got %q", status)
	}
	got, err := os.ReadFile(filepath.Join(tree, "blob.bin"))
	if err != nil || !bytes.Equal(got, blob) {
		t.Fatalf("sandbox blob.bin = %v (err %v), want %v", got, err, blob)
	}
}
