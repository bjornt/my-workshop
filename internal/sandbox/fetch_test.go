package sandbox

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bjornt/my-workshop/internal/testsupport/fakeworkshop"
	"github.com/bjornt/my-workshop/internal/testsupport/gitenv"
)

// fetchProject builds a host repository whose base commit has a parent (so the
// incremental bundle path with prerequisites is exercised), then creates the
// sandbox one.
func fetchProject(t *testing.T) (*Project, *fakeworkshop.FakeWorkshop, string) {
	t.Helper()
	p, fake := newProject(t, true)
	gitenv.CommitFile(t, ".", "README.md", "hi\n")
	if _, err := p.Create(CreateOptions{Name: "one"}, fake, noopLogger); err != nil {
		t.Fatalf("Create: %v", err)
	}
	return p, fake, p.TreeDir("one")
}

// agent runs git inside the sandbox clone the way the agent would.
func agent(t *testing.T, tree string, args ...string) string {
	t.Helper()
	return gitenv.RunGit(t, tree, append([]string{"-c", "user.name=Dev", "-c", "user.email=dev@example.com"}, args...)...)
}

// agentCommit writes a file in the clone and commits it as the agent.
func agentCommit(t *testing.T, tree, name, content, msg string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(tree, name), []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	agent(t, tree, "add", "--", name)
	agent(t, tree, "commit", "-m", msg)
}

// hostRefs returns the host repository's refs, HEAD, and status as a snapshot
// string.
func hostRefs(t *testing.T) string {
	t.Helper()
	return gitenv.RunGit(t, ".", "for-each-ref", "--format=%(objectname) %(refname)", "refs/heads/", "refs/tags/") +
		gitenv.RunGit(t, ".", "rev-parse", "HEAD") +
		gitenv.RunGit(t, ".", "status", "--porcelain")
}

// gitStdin runs a git command in dir with input on its standard input.
func gitStdin(t *testing.T, dir, input string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(input)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %v in %s: %v", args, dir, err)
	}
	return string(out)
}

// logLine returns the first logged line containing needle.
func logLine(lines []string, needle string) string {
	for _, l := range lines {
		if strings.Contains(l, needle) {
			return l
		}
	}
	return ""
}

// plantSentinel plants a core.fsmonitor program and a hooksPath directory in
// the clone's Git directory. Every planted program records the path it ran as
// in the sentinel file, but only when it runs outside the fake's exec (that
// is, on the host): inside the workshop fakeworkshop.FakeExecEnv is set and
// the script exits silently.
func plantSentinel(t *testing.T, tree, sentinel string) {
	t.Helper()
	script := "#!/bin/sh\n[ -n \"$" + fakeworkshop.FakeExecEnv + "\" ] || echo \"$0\" >> " + sentinel + "\nexit 0\n"
	fsmon := filepath.Join(tree, ".git", "fsmon")
	if err := os.WriteFile(fsmon, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	hooks := filepath.Join(tree, ".git", "hooks2")
	if err := os.MkdirAll(hooks, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, hook := range []string{
		"reference-transaction", "post-checkout", "post-commit", "pre-commit",
		"post-merge", "pre-auto-gc", "post-rewrite", "post-index-change",
	} {
		if err := os.WriteFile(filepath.Join(hooks, hook), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	gitenv.RunGit(t, tree, "config", "core.fsmonitor", ".git/fsmon")
	gitenv.RunGit(t, tree, "config", "core.hooksPath", ".git/hooks2")
	alternates := filepath.Join(tree, ".git", "objects", "info", "alternates")
	if err := os.WriteFile(alternates, []byte("/nonexistent/objects\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// escrowHeads returns the escrow's branch refs, or "" when there is no escrow.
func escrowHeads(t *testing.T, p *Project, name string) string {
	t.Helper()
	esc := p.EscrowDir(name)
	if _, err := os.Lstat(filepath.Join(esc, ".git")); os.IsNotExist(err) {
		return ""
	}
	return strings.TrimSpace(gitenv.RunGit(t, esc, "for-each-ref", "refs/heads/"))
}

// assertTmpEmpty verifies that the project's fetch scratch directory holds no
// entries, so a fetch leaves no temporary data behind.
func assertTmpEmpty(t *testing.T, p *Project) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(p.Dir, "tmp"))
	if err != nil {
		t.Fatalf("read tmp: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("tmp should be empty, has %v", entries)
	}
}

func TestFetchLandsInEscrowAndLeavesHostUntouched(t *testing.T) {
	p, fake, tree := fetchProject(t)
	agentCommit(t, tree, "a.txt", "a\n", "a")
	agentCommit(t, tree, "b.txt", "b\n", "b")
	// Branch spike from the base so it carries exactly one commit on top of it.
	st, err := p.load("one")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	agent(t, tree, "checkout", "-b", "spike", st.Base)
	agentCommit(t, tree, "s.txt", "s\n", "spike work")
	agent(t, tree, "checkout", "sandbox/one")

	before := hostRefs(t)
	log, logs := capture()
	if err := p.Fetch("one", fake, log); err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	tipOne := strings.TrimSpace(gitenv.RunGit(t, tree, "rev-parse", "sandbox/one"))
	tipSpike := strings.TrimSpace(gitenv.RunGit(t, tree, "rev-parse", "spike"))
	esc := p.EscrowDir("one")
	if got := strings.TrimSpace(gitenv.RunGit(t, esc, "rev-parse", "sandbox/one")); got != tipOne {
		t.Fatalf("escrow sandbox/one = %q, want tree tip %q", got, tipOne)
	}
	if got := strings.TrimSpace(gitenv.RunGit(t, esc, "rev-parse", "spike")); got != tipSpike {
		t.Fatalf("escrow spike = %q, want tree tip %q", got, tipSpike)
	}
	if got := strings.TrimSpace(gitenv.RunGit(t, esc, "rev-parse", "@{upstream}")); got != st.Base {
		t.Fatalf("escrow @{upstream} = %q, want the base %q", got, st.Base)
	}
	if got := strings.TrimSpace(gitenv.RunGit(t, esc, "rev-parse", "--abbrev-ref", "HEAD")); got != "sandbox/one" {
		t.Fatalf("escrow HEAD = %q, want sandbox/one", got)
	}
	if out := gitenv.RunGit(t, esc, "status", "--porcelain"); strings.TrimSpace(out) != "" {
		t.Fatalf("escrow working tree should be clean, got %q", out)
	}
	mustExist(t, filepath.Join(esc, "a.txt"))
	if after := hostRefs(t); after != before {
		t.Fatalf("host state changed:\nbefore: %q\nafter:  %q", before, after)
	}
	if out := strings.TrimSpace(gitenv.RunGit(t, ".", "for-each-ref", "refs/remotes/")); out != "" {
		t.Fatalf("the host should have no refs/remotes/ refs, got %q", out)
	}
	if _, err := os.Stat(filepath.Join(".", ".git", "FETCH_HEAD")); !os.IsNotExist(err) {
		t.Fatalf("FETCH_HEAD should not exist (err = %v)", err)
	}

	out := strings.Join(*logs, "\n")
	if got := logLine(*logs, "into its escrow"); got == "" || !strings.HasPrefix(got, "Fetched sandbox one (base ") {
		t.Fatalf("report header = %q, want it to start 'Fetched sandbox one (base ' and name the escrow; logs:\n%s", got, out)
	}
	if got := logLine(*logs, "sandbox/one:"); !strings.Contains(got, "sandbox/one: new, 2 commits since the base") {
		t.Fatalf("branch line = %q, want 'new, 2 commits since the base'", got)
	}
	if got := logLine(*logs, "spike:"); !strings.Contains(got, "spike: new, 1 commit since the base") {
		t.Fatalf("spike line = %q, want 'new, 1 commit since the base'", got)
	}
	reflog := gitenv.RunGit(t, esc, "reflog", "show", "refs/heads/spike")
	if !strings.Contains(reflog, "my-workshop: fetch from sandbox one") {
		t.Fatalf("escrow reflog should record the fetch message, got:\n%s", reflog)
	}
	st, err = p.load("one")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if st.Fetched["sandbox/one"] != tipOne || st.Fetched["spike"] != tipSpike {
		t.Fatalf("Fetched = %v, want both tips", st.Fetched)
	}
	assertTmpEmpty(t, p)
}

func TestFetchDefaultResolutionErrorsWhenBranchHasNoSandbox(t *testing.T) {
	p, fake, tree := fetchProject(t)
	agentCommit(t, tree, "a.txt", "a\n", "a")

	// The sandbox is named "one" but we're on branch "main"; Fetch("")
	// derives "main" which has no sandbox.
	err := p.Fetch("", fake, noopLogger)
	want := `no sandbox for branch "main"; launch one with 'my-workshop launch' or name one: one`
	if err == nil || err.Error() != want {
		t.Fatalf("error = %v, want %q", err, want)
	}

	// Explicit naming still works.
	if err := p.Fetch("one", fake, noopLogger); err != nil {
		t.Fatalf("Fetch one: %v", err)
	}
}

func TestFetchStatesAcrossFetches(t *testing.T) {
	p, fake, tree := fetchProject(t)
	agentCommit(t, tree, "a.txt", "a\n", "a")
	agent(t, tree, "checkout", "-b", "spike")
	agentCommit(t, tree, "s.txt", "s\n", "s")
	agent(t, tree, "checkout", "sandbox/one")

	log, _ := capture()
	if err := p.Fetch("one", fake, log); err != nil {
		t.Fatalf("first fetch: %v", err)
	}

	agentCommit(t, tree, "b.txt", "b\n", "b")
	agent(t, tree, "checkout", "spike")
	agent(t, tree, "commit", "--amend", "-m", "changed")
	agent(t, tree, "checkout", "sandbox/one")

	log, logs := capture()
	if err := p.Fetch("one", fake, log); err != nil {
		t.Fatalf("second fetch: %v", err)
	}
	out := strings.Join(*logs, "\n")
	if got := logLine(*logs, "sandbox/one:"); !strings.Contains(got, "sandbox/one: updated") {
		t.Fatalf("branch line = %q, want 'updated'", got)
	}
	if got := logLine(*logs, "spike:"); !strings.Contains(got, "spike: rewritten since the last fetch (was ") {
		t.Fatalf("spike line = %q, want 'rewritten since the last fetch'", got)
	}
	if !strings.Contains(out, "compare with: git -C ") || !strings.Contains(out, "range-diff ") {
		t.Fatalf("logs should contain the range-diff hint, got:\n%s", out)
	}

	log, logs = capture()
	if err := p.Fetch("one", fake, log); err != nil {
		t.Fatalf("third fetch: %v", err)
	}
	out = strings.Join(*logs, "\n")
	if !strings.Contains(out, "sandbox/one: unchanged") || !strings.Contains(out, "spike: unchanged") {
		t.Fatalf("third fetch should report unchanged branches, got:\n%s", out)
	}

	agent(t, tree, "branch", "-D", "spike")
	log, logs = capture()
	if err := p.Fetch("one", fake, log); err != nil {
		t.Fatalf("fourth fetch: %v", err)
	}
	if got := logLine(*logs, "spike:"); !strings.Contains(got, "spike: no longer in the sandbox; kept in the escrow at ") {
		t.Fatalf("spike line = %q, want 'kept in the escrow at'", got)
	}
	if got := strings.TrimSpace(gitenv.RunGit(t, p.EscrowDir("one"), "rev-parse", "--verify", "refs/heads/spike")); got == "" {
		t.Fatal("the kept escrow branch should still exist")
	}
}

func TestFetchFlags(t *testing.T) {
	p, fake, tree := fetchProject(t)
	agent(t, tree, "checkout", "-b", "side")
	agentCommit(t, tree, "s.txt", "s\n", "side work")
	agent(t, tree, "checkout", "sandbox/one")
	agentCommit(t, tree, "a.txt", "a\n", "a")
	agent(t, tree, "merge", "--no-ff", "side", "-m", "merge")
	if err := os.WriteFile(filepath.Join(tree, "bot.txt"), []byte("b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	agent(t, tree, "add", "--", "bot.txt")
	agent(t, tree, "-c", "user.email=bot@example.com", "-c", "user.name=Bot", "commit", "-m", "bot work")

	log, logs := capture()
	if err := p.Fetch("one", fake, log); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	out := strings.Join(*logs, "\n")
	if !strings.Contains(out, " merge [merge]") {
		t.Fatalf("merge line should end with [merge], got:\n%s", out)
	}
	if !strings.Contains(out, "[author: Bot <bot@example.com>]") || !strings.Contains(out, "[committer: Bot <bot@example.com>]") {
		t.Fatalf("bot line should carry both identity flags, got:\n%s", out)
	}
	if line := logLine(*logs, " a"); strings.Contains(line, "[author:") {
		t.Fatalf("a Dev commit should have no author flag, got %q", line)
	}

	gitenv.RunGit(t, ".", "config", "--unset", "user.email")
	log, logs = capture()
	if err := p.Fetch("one", fake, log); err != nil {
		t.Fatalf("second fetch: %v", err)
	}
	out = strings.Join(*logs, "\n")
	if !strings.Contains(out, "Note: user.email is not set in ") {
		t.Fatalf("logs should contain the user.email note, got:\n%s", out)
	}
	if strings.Contains(out, "[author:") {
		t.Fatalf("no identity flags without user.email, got:\n%s", out)
	}
}

func TestFetchSanitizesEscapeSequences(t *testing.T) {
	p, fake, tree := fetchProject(t)
	if err := os.WriteFile(filepath.Join(tree, "e.txt"), []byte("e\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	agent(t, tree, "add", "--", "e.txt")
	agent(t, tree, "commit", "-m", "evil \x1b[31mred")

	log, logs := capture()
	if err := p.Fetch("one", fake, log); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	for _, l := range *logs {
		if strings.Contains(l, "\x1b") {
			t.Fatalf("logged line contains an escape sequence: %q", l)
		}
	}
	if logLine(*logs, "evil ?[31mred") == "" {
		t.Fatalf("logs should contain the sanitized subject, got %v", *logs)
	}
}

func TestFetchRejectsRewrittenHistory(t *testing.T) {
	t.Run("rebased branch", func(t *testing.T) {
		p, fake, tree := fetchProject(t)
		// The branch tip is still at the base; rewriting it below drops the
		// base, so the branch must be rejected.
		agent(t, tree, "reset", "--hard", "HEAD~1")
		agentCommit(t, tree, "x.txt", "x\n", "x")

		log, _ := capture()
		err := p.Fetch("one", fake, log)
		if err == nil || !strings.Contains(err.Error(), "do not contain its base commit") || !strings.Contains(err.Error(), "sandbox/one") {
			t.Fatalf("expected the base rejection, got: %v", err)
		}
		if out := escrowHeads(t, p, "one"); out != "" {
			t.Fatalf("the escrow should have no branch refs, got %q", out)
		}
		if out := strings.TrimSpace(gitenv.RunGit(t, ".", "for-each-ref", "refs/remotes/")); out != "" {
			t.Fatalf("the host should have no refs/remotes/ refs, got %q", out)
		}
		st, err := p.load("one")
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		if len(st.Fetched) != 0 {
			t.Fatalf("Fetched should be empty, got %v", st.Fetched)
		}
		assertTmpEmpty(t, p)
	})

	t.Run("dropped base falls back to a full bundle and is rejected", func(t *testing.T) {
		p, fake, tree := fetchProject(t)
		agent(t, tree, "reset", "--hard", "HEAD~1")

		log, _ := capture()
		err := p.Fetch("one", fake, log)
		if err == nil || !strings.Contains(err.Error(), "do not contain its base commit") {
			t.Fatalf("expected the base rejection, got: %v", err)
		}
		if out := escrowHeads(t, p, "one"); out != "" {
			t.Fatalf("the escrow should have no branch refs, got %q", out)
		}
		if out := strings.TrimSpace(gitenv.RunGit(t, ".", "for-each-ref", "refs/remotes/")); out != "" {
			t.Fatalf("the host should have no refs/remotes/ refs, got %q", out)
		}
		st, err := p.load("one")
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		if len(st.Fetched) != 0 {
			t.Fatalf("Fetched should be empty, got %v", st.Fetched)
		}
		assertTmpEmpty(t, p)
	})
}

func TestFetchRejectsCorruptObjects(t *testing.T) {
	p, fake, tree := fetchProject(t)
	st, err := p.load("one")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	base := st.Base
	baseTree := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", base+"^{tree}"))
	content := fmt.Sprintf("tree %s\nparent %s\nauthor Bad <noemail 1700000000 +0000\ncommitter Bad <b@x> 1700000000 +0000\n\nbad\n", baseTree, base)
	bad := strings.TrimSpace(gitStdin(t, tree, content, "hash-object", "-t", "commit", "-w", "--literally", "--stdin"))
	gitenv.RunGit(t, tree, "update-ref", "refs/heads/sandbox/one", bad)

	log, _ := capture()
	err = p.Fetch("one", fake, log)
	if err == nil || !strings.Contains(err.Error(), "failed verification") {
		t.Fatalf("expected the verification failure, got: %v", err)
	}
	cmd := exec.Command("git", "cat-file", "-e", bad)
	cmd.Dir = "."
	if err := cmd.Run(); err == nil {
		t.Fatal("the rejected object must not be stored in the host repository")
	}
	if out := escrowHeads(t, p, "one"); out != "" {
		t.Fatalf("the escrow should have no branch refs, got %q", out)
	}
	if out := strings.TrimSpace(gitenv.RunGit(t, ".", "for-each-ref", "refs/remotes/")); out != "" {
		t.Fatalf("the host should have no refs/remotes/ refs, got %q", out)
	}
}

func TestFetchRequiresReadyWorkshop(t *testing.T) {
	p, fake, tree := fetchProject(t)
	agentCommit(t, tree, "a.txt", "a\n", "a")
	fake.Project(tree).State = "Stopped"

	log, _ := capture()
	err := p.Fetch("one", fake, log)
	if err == nil || !strings.Contains(err.Error(), "is Stopped") || !strings.Contains(err.Error(), "workshop start --project") {
		t.Fatalf("expected the not-ready error, got: %v", err)
	}
	if slices.Contains(fake.Project(tree).Ops(), "start") {
		t.Fatalf("fetch must not start the workshop, ops = %v", fake.Project(tree).Ops())
	}
}

func TestFetchMissingTree(t *testing.T) {
	p, fake, tree := fetchProject(t)
	if err := os.RemoveAll(tree); err != nil {
		t.Fatal(err)
	}
	err := p.Fetch("one", fake, noopLogger)
	if err == nil || !strings.Contains(err.Error(), "has no directory") {
		t.Fatalf("expected the missing-directory error, got: %v", err)
	}
}

func TestFetchIgnoresSandboxRemote(t *testing.T) {
	p, fake, tree := fetchProject(t)
	gitenv.RunGit(t, ".", "remote", "add", "sandbox", "/nowhere")
	agentCommit(t, tree, "a.txt", "a\n", "a")

	log, _ := capture()
	if err := p.Fetch("one", fake, log); err != nil {
		t.Fatalf("a remote named sandbox should not block a fetch: %v", err)
	}
}

func TestFetchRestoresSabotagedDefinition(t *testing.T) {
	p, fake, tree := fetchProject(t)
	agentCommit(t, tree, "a.txt", "a\n", "a")
	if err := os.Remove(filepath.Join(tree, "workshop.yaml")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(tree, ".workshop"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tree, ".workshop", "evil.yaml"), []byte("name: evil\nbase: ubuntu@24.04\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	log, _ := capture()
	if err := p.Fetch("one", fake, log); err != nil {
		t.Fatalf("Fetch should succeed after restoring the definition: %v", err)
	}
	if _, err := os.Stat(filepath.Join(tree, "workshop.yaml")); err != nil {
		t.Fatalf("restored definition should exist: %v", err)
	}
}

func TestSandboxCommandsNeverRunHostGit(t *testing.T) {
	p, fake, tree := fetchProject(t)
	agentCommit(t, tree, "a.txt", "a\n", "a")
	gitenv.CommitFile(t, ".", "host.txt", "host\n")
	sentinel := filepath.Join(t.TempDir(), "sentinel")
	plantSentinel(t, tree, sentinel)

	log, _ := capture()
	if err := p.Push("one", nil, PushOptions{}, fake, log); err != nil {
		t.Fatalf("Push: %v", err)
	}
	if _, err := os.Lstat(sentinel); !os.IsNotExist(err) {
		t.Fatalf("sentinel appeared during push: %v", err)
	}
	// Rebase through the fake, so the planted hooks run where they see
	// FakeExecEnv and stay silent, as they would inside a workshop.
	if err := fake.Project(tree).ExecTo(io.Discard, "git", "-c", "user.name=Dev", "-c", "user.email=dev@example.com", "-C", "/project", "rebase", "host/main"); err != nil {
		t.Fatalf("rebase through the fake: %v", err)
	}
	if _, err := os.Lstat(sentinel); !os.IsNotExist(err) {
		t.Fatalf("sentinel appeared during the rebase: %v", err)
	}
	if err := p.Fetch("one", fake, log); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if _, err := os.Lstat(sentinel); !os.IsNotExist(err) {
		t.Fatalf("sentinel appeared during fetch: %v", err)
	}
	r, err := p.Status("one", fake)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if r.Git == nil {
		t.Fatal("Status should report Git details for a Ready workshop")
	}
	if _, err := os.Lstat(sentinel); !os.IsNotExist(err) {
		t.Fatalf("sentinel appeared during status: %v", err)
	}
	// The fetched commit is not integrated, so a plain delete refuses; the
	// refusal itself must not run host Git in the clone. Then --force deletes.
	if err := p.Delete("one", false, fake, log); err == nil {
		t.Fatal("delete without force should refuse un-integrated fetched work")
	}
	if _, err := os.Lstat(sentinel); !os.IsNotExist(err) {
		t.Fatalf("sentinel appeared during the delete check: %v", err)
	}
	if err := p.Delete("one", true, fake, log); err != nil {
		t.Fatalf("Delete --force: %v", err)
	}
	if _, err := os.Lstat(sentinel); !os.IsNotExist(err) {
		t.Fatalf("sentinel appeared during delete: %v", err)
	}

	// Positive control: the same plant must fire when host Git really runs in
	// a clone, proving the sentinel could have caught a violation.
	if _, err := p.Create(CreateOptions{Name: "two"}, fake, noopLogger); err != nil {
		t.Fatalf("Create two: %v", err)
	}
	plantSentinel(t, p.TreeDir("two"), sentinel)
	gitenv.RunGit(t, p.TreeDir("two"), "status")
	if _, err := os.Lstat(sentinel); os.IsNotExist(err) {
		t.Fatal("sentinel did not fire for host git status; the control is broken")
	}
}

func TestFetchRecordsOutcome(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		p, fake, tree := fetchProject(t)
		agentCommit(t, tree, "a.txt", "a\n", "a")

		if err := p.Fetch("one", fake, noopLogger); err != nil {
			t.Fatalf("Fetch: %v", err)
		}
		st, err := p.load("one")
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		if st.LastFetch == nil {
			t.Fatal("LastFetch should be recorded")
		}
		if st.LastFetch.Error != "" {
			t.Fatalf("LastFetch.Error = %q, want empty", st.LastFetch.Error)
		}
		if st.LastFetch.At.IsZero() {
			t.Fatal("LastFetch.At should be set")
		}
	})

	t.Run("base rejection is recorded and replaced", func(t *testing.T) {
		p, fake, tree := fetchProject(t)
		st, err := p.load("one")
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		agent(t, tree, "reset", "--hard", "HEAD~1")
		agentCommit(t, tree, "x.txt", "x\n", "x")

		log, _ := capture()
		err = p.Fetch("one", fake, log)
		if err == nil || !strings.Contains(err.Error(), "do not contain its base commit") {
			t.Fatalf("expected the base rejection, got: %v", err)
		}
		st, err = p.load("one")
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		if st.LastFetch == nil || !strings.Contains(st.LastFetch.Error, "do not contain its base commit") {
			t.Fatalf("LastFetch should record the rejection, got %+v", st.LastFetch)
		}
		if len(st.Fetched) != 0 {
			t.Fatalf("Fetched should be empty, got %v", st.Fetched)
		}

		agent(t, tree, "reset", "--hard", st.Base)
		if err := p.Fetch("one", fake, noopLogger); err != nil {
			t.Fatalf("later Fetch: %v", err)
		}
		st, err = p.load("one")
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		if st.LastFetch == nil || st.LastFetch.Error != "" {
			t.Fatalf("LastFetch should record the success, got %+v", st.LastFetch)
		}
	})

	t.Run("verification failure is recorded", func(t *testing.T) {
		p, fake, tree := fetchProject(t)
		st, err := p.load("one")
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		base := st.Base
		baseTree := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", base+"^{tree}"))
		content := fmt.Sprintf("tree %s\nparent %s\nauthor Bad <noemail 1700000000 +0000\ncommitter Bad <b@x> 1700000000 +0000\n\nbad\n", baseTree, base)
		bad := strings.TrimSpace(gitStdin(t, tree, content, "hash-object", "-t", "commit", "-w", "--literally", "--stdin"))
		gitenv.RunGit(t, tree, "update-ref", "refs/heads/sandbox/one", bad)

		log, _ := capture()
		err = p.Fetch("one", fake, log)
		if err == nil || !strings.Contains(err.Error(), "failed verification") {
			t.Fatalf("expected the verification failure, got: %v", err)
		}
		st, err = p.load("one")
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		if st.LastFetch == nil || !strings.Contains(st.LastFetch.Error, "failed verification") {
			t.Fatalf("LastFetch should record the verification failure, got %+v", st.LastFetch)
		}
	})

	t.Run("precondition failure is not recorded", func(t *testing.T) {
		p, fake, tree := fetchProject(t)
		agentCommit(t, tree, "a.txt", "a\n", "a")
		fake.Project(tree).State = "Stopped"

		log, _ := capture()
		err := p.Fetch("one", fake, log)
		if err == nil || !strings.Contains(err.Error(), "is Stopped") {
			t.Fatalf("expected the not-ready error, got: %v", err)
		}
		st, err := p.load("one")
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		if st.LastFetch != nil {
			t.Fatalf("LastFetch should stay nil, got %+v", st.LastFetch)
		}
	})
}

func TestFetchRejectionNamesBaseRef(t *testing.T) {
	p, fake := newProject(t, true)
	gitenv.CommitFile(t, ".", "README.md", "hi\n")
	addOrigin(t)
	advanceOrigin(t, "one.txt", "1\n", "one")
	if _, err := p.Create(CreateOptions{Name: "one", From: "origin/main"}, fake, noopLogger); err != nil {
		t.Fatalf("Create: %v", err)
	}

	advanceOrigin(t, "two.txt", "2\n", "two")
	log, _ := capture()
	if err := p.Push("one", nil, PushOptions{}, fake, log); err != nil {
		t.Fatalf("Push: %v", err)
	}

	log, _ = capture()
	err := p.Fetch("one", fake, log)
	if err == nil {
		t.Fatal("Fetch should reject the sandbox branch that lacks the moved base")
	}
	for _, want := range []string{
		"latest push of origin/main",
		"onto host/origin/main",
		"Nothing was changed in " + p.Repo,
	} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("fetch rejection = %v, want it to contain %q", err, want)
		}
	}
}
