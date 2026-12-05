package sandbox

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bjornt/my-workshop/internal/testsupport/fakeworkshop"
	"github.com/bjornt/my-workshop/internal/testsupport/gitenv"
)

func TestEscrowCopiesHostGitIdentity(t *testing.T) {
	p, fake := newProject(t, true)
	gitenv.RunGit(t, ".", "config", "user.name", "Host User")
	gitenv.RunGit(t, ".", "config", "user.email", "host@example.com")
	if _, err := p.Create(CreateOptions{Name: "one"}, fake, noopLogger); err != nil {
		t.Fatalf("Create: %v", err)
	}
	base := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "HEAD"))
	esc, err := p.ensureEscrow("one", base)
	if err != nil {
		t.Fatalf("ensureEscrow: %v", err)
	}
	for key, want := range map[string]string{"user.name": "Host User", "user.email": "host@example.com"} {
		if got := strings.TrimSpace(gitenv.RunGit(t, esc, "config", "--local", "--get", key)); got != want {
			t.Errorf("escrow %s = %q, want %q", key, got, want)
		}
	}
}

// TestEscrowObtainsMovedBase covers the base refresh: after a push moves the
// base two commits ahead, the escrow lacks the new base and its parent, and the
// next fetch obtains it from the host repository before transferring.
func TestEscrowObtainsMovedBase(t *testing.T) {
	p, fake, tree := fetchProject(t)
	agentCommit(t, tree, "a.txt", "a\n", "a")
	if err := p.Fetch("one", fake, noopLogger); err != nil {
		t.Fatalf("first fetch: %v", err)
	}

	// Move the base two commits ahead, so the new base's parent is also
	// missing from the escrow.
	gitenv.CommitFile(t, ".", "host1.txt", "1\n")
	gitenv.CommitFile(t, ".", "host2.txt", "2\n")
	if err := p.Push("one", nil, PushOptions{}, fake, noopLogger); err != nil {
		t.Fatalf("Push: %v", err)
	}
	agent(t, tree, "merge", "host/main", "-m", "merge host")

	if err := p.Fetch("one", fake, noopLogger); err != nil {
		t.Fatalf("second fetch: %v", err)
	}
	st, err := p.load("one")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if got := strings.TrimSpace(gitenv.RunGit(t, p.EscrowDir("one"), "rev-parse", "@{upstream}")); got != st.Base {
		t.Fatalf("escrow @{upstream} = %q, want the new base %q", got, st.Base)
	}
}

// TestEscrowRunsNoHostHooks plants post-checkout and reference-transaction
// hooks in the user's global Git config and verifies a fetch never runs them.
// A fetch moves no host ref and checks nothing out in the host, so a hook that
// fired could only have run for a my-workshop-owned repository.
func TestEscrowRunsNoHostHooks(t *testing.T) {
	p, fake, tree := fetchProject(t)
	agentCommit(t, tree, "a.txt", "a\n", "a")

	// newProject isolates HOME, but gitenv.NewRepo points GIT_CONFIG_GLOBAL
	// at its own file, which is where a host hook would have to be declared.
	global := os.Getenv("GIT_CONFIG_GLOBAL")
	if global == "" {
		t.Skip("GIT_CONFIG_GLOBAL is not set")
	}
	sentinel := filepath.Join(t.TempDir(), "sentinel")
	script := "#!/bin/sh\n[ -n \"$" + fakeworkshop.FakeExecEnv + "\" ] || echo \"$0\" >> " + sentinel + "\nexit 0\n"
	hooks := t.TempDir()
	for _, hook := range []string{"post-checkout", "reference-transaction"} {
		if err := os.WriteFile(filepath.Join(hooks, hook), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(global, []byte("[core]\n\thooksPath = "+hooks+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := p.Fetch("one", fake, noopLogger); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if _, err := os.Lstat(sentinel); !os.IsNotExist(err) {
		t.Fatalf("a host hook ran during the fetch (err = %v)", err)
	}
}

// TestEscrowWithoutMainBranch covers the note and the detached checkout when
// the sandbox has no sandbox/NAME branch.
func TestEscrowWithoutMainBranch(t *testing.T) {
	p, fake, tree := fetchProject(t)
	agent(t, tree, "checkout", "-b", "other")
	agentCommit(t, tree, "o.txt", "o\n", "other work")
	agent(t, tree, "branch", "-D", "sandbox/one")

	log, logs := capture()
	if err := p.Fetch("one", fake, log); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if !slices.ContainsFunc(*logs, func(l string) bool { return strings.Contains(l, "The escrow is checked out at the base") }) {
		t.Fatalf("logs should note the detached checkout, got:\n%s", strings.Join(*logs, "\n"))
	}
	esc := p.EscrowDir("one")
	if got := strings.TrimSpace(gitenv.RunGit(t, esc, "rev-parse", "--abbrev-ref", "HEAD")); got != "HEAD" {
		t.Fatalf("escrow HEAD = %q, want detached HEAD", got)
	}
	st, err := p.load("one")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if got := strings.TrimSpace(gitenv.RunGit(t, esc, "rev-parse", "HEAD")); got != st.Base {
		t.Fatalf("escrow HEAD commit = %q, want the base %q", got, st.Base)
	}
}

// TestEscrowRecreatedAfterPartialLeftover verifies a leftover directory is
// cleared and the escrow rebuilt on the next fetch.
func TestEscrowRecreatedAfterPartialLeftover(t *testing.T) {
	p, fake, tree := fetchProject(t)
	if err := os.MkdirAll(p.EscrowDir("one"), 0o755); err != nil {
		t.Fatal(err)
	}
	agentCommit(t, tree, "a.txt", "a\n", "a")

	if err := p.Fetch("one", fake, noopLogger); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if got := strings.TrimSpace(gitenv.RunGit(t, p.EscrowDir("one"), "rev-parse", "--verify", "refs/heads/sandbox/one")); got == "" {
		t.Fatal("the escrow should hold sandbox/one after the fetch")
	}
}

// TestFetchCapturesWorkingStateInEscrow verifies the fetch applies the
// sandbox's staged, unstaged, and untracked work to the escrow under the
// pull's rules, reports it, and records the raw capture for the pull.
func TestFetchCapturesWorkingStateInEscrow(t *testing.T) {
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

	before := hostRefs(t)
	log, logs := capture()
	if err := p.Fetch("one", fake, log); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if got := hostRefs(t); got != before {
		t.Fatalf("host refs and status changed:\n%s", got)
	}
	esc := p.EscrowDir("one")
	status := gitenv.RunGit(t, esc, "status", "--porcelain")
	for _, want := range []string{"M  staged.txt", " M unstaged.txt", "?? notes.md"} {
		if !strings.Contains(status, want) {
			t.Fatalf("escrow status should contain %q, got %q", want, status)
		}
	}
	if got, want := gitenv.RunGit(t, esc, "diff", "--cached"), gitenv.RunGit(t, tree, "diff", "--cached"); got != want {
		t.Fatalf("escrow diff --cached = %q, want the sandbox's %q", got, want)
	}
	if got, want := gitenv.RunGit(t, esc, "diff"), gitenv.RunGit(t, tree, "diff"); got != want {
		t.Fatalf("escrow diff = %q, want the sandbox's %q", got, want)
	}
	for _, want := range []string{"Working state of sandbox one in the escrow:", "  staged.txt: staged", "  unstaged.txt: unstaged", "  notes.md: untracked"} {
		if logLine(*logs, want) == "" {
			t.Fatalf("logs should contain %q, got:\n%s", want, strings.Join(*logs, "\n"))
		}
	}
	snap, err := p.loadWorkingState("one")
	if err != nil {
		t.Fatalf("loadWorkingState: %v", err)
	}
	if snap.Staged == "" || snap.Unstaged == "" || snap.Untracked == "" {
		t.Fatalf("the recorded snapshot must be complete, got %+v", snap)
	}
	if _, err := os.Stat(snap.Untracked); err != nil {
		t.Fatalf("the recorded bundle is missing: %v", err)
	}
}

// TestFetchWithoutWorkingStateAddsNoLines verifies a sandbox with no
// uncommitted work adds no working-state lines to the fetch report and
// records an empty snapshot.
func TestFetchWithoutWorkingStateAddsNoLines(t *testing.T) {
	p, fake, _ := workingProject(t)
	log, logs := capture()
	if err := p.Fetch("one", fake, log); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if logLine(*logs, "Working state of sandbox") != "" {
		t.Fatalf("logs should have no working-state lines, got:\n%s", strings.Join(*logs, "\n"))
	}
	if got := gitenv.RunGit(t, p.EscrowDir("one"), "status", "--porcelain"); got != "" {
		t.Fatalf("escrow status = %q, want it empty", got)
	}
	snap, err := p.loadWorkingState("one")
	if err != nil {
		t.Fatalf("loadWorkingState: %v", err)
	}
	if !snap.empty() {
		t.Fatalf("snapshot = %+v, want it empty", snap)
	}
}

// TestFetchLeavesUntrackedSymlinkOutOfEscrow verifies an untracked symbolic
// link refuses the whole untracked half, the fetch still succeeds, and
// nothing untracked is copied into the escrow.
func TestFetchLeavesUntrackedSymlinkOutOfEscrow(t *testing.T) {
	p, fake, tree := workingProject(t)
	if err := os.Symlink("/etc/hostname", filepath.Join(tree, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tree, "notes.md"), []byte("agent notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	log, logs := capture()
	if err := p.Fetch("one", fake, log); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	for _, name := range []string{"link", "notes.md"} {
		if _, err := os.Lstat(filepath.Join(p.EscrowDir("one"), name)); !os.IsNotExist(err) {
			t.Fatalf("%s should not exist in the escrow (err %v)", name, err)
		}
	}
	if logLine(*logs, "  untracked files were not copied into the escrow:") == "" {
		t.Fatalf("logs should report the refused untracked half, got:\n%s", strings.Join(*logs, "\n"))
	}
	if logLine(*logs, "link: is a symbolic link") == "" {
		t.Fatalf("logs should name the refusal, got:\n%s", strings.Join(*logs, "\n"))
	}
}

// TestFetchReportsPatchNotApplicableInEscrow verifies a staged patch that
// does not apply to the escrow's branch is reported and leaves the escrow at
// the fetched commits with a clean working tree.
func TestFetchReportsPatchNotApplicableInEscrow(t *testing.T) {
	p, fake, tree := workingProject(t)
	agent(t, tree, "checkout", "-b", "other")
	agentCommit(t, tree, "staged.txt", "other\n", "other")
	if err := os.WriteFile(filepath.Join(tree, "staged.txt"), []byte("other edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	log, logs := capture()
	if err := p.Fetch("one", fake, log); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	for _, want := range []string{
		"Working state of sandbox one was not applied in the escrow:",
		"'my-workshop changes pull' checks it again against your repository.",
	} {
		if logLine(*logs, want) == "" {
			t.Fatalf("logs should contain %q, got:\n%s", want, strings.Join(*logs, "\n"))
		}
	}
	if got := gitenv.RunGit(t, p.EscrowDir("one"), "status", "--porcelain"); got != "" {
		t.Fatalf("escrow status = %q, want it empty", got)
	}
}

// TestFetchReplacesWorkingState verifies every fetch replaces the previous
// working state: work that vanished from the sandbox vanishes from the
// escrow and the record.
func TestFetchReplacesWorkingState(t *testing.T) {
	p, fake, tree := workingProject(t)
	if err := os.WriteFile(filepath.Join(tree, "unstaged.txt"), []byte("agent unstaged\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := p.Fetch("one", fake, noopLogger); err != nil {
		t.Fatalf("first fetch: %v", err)
	}
	agent(t, tree, "checkout", "--", "unstaged.txt")
	if err := p.Fetch("one", fake, noopLogger); err != nil {
		t.Fatalf("second fetch: %v", err)
	}
	if got := gitenv.RunGit(t, p.EscrowDir("one"), "status", "--porcelain"); got != "" {
		t.Fatalf("escrow status = %q, want it empty", got)
	}
	snap, err := p.loadWorkingState("one")
	if err != nil {
		t.Fatalf("loadWorkingState: %v", err)
	}
	if !snap.empty() {
		t.Fatalf("snapshot = %+v, want it empty", snap)
	}
}

// TestRecordedStateIgnoresEscrowEdits verifies the pull's working-state step
// applies the record, not the escrow's contents, so edits made while
// reviewing cannot land.
func TestRecordedStateIgnoresEscrowEdits(t *testing.T) {
	p, fake, tree := workingProject(t)
	if err := os.WriteFile(filepath.Join(tree, "unstaged.txt"), []byte("agent unstaged\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := p.Fetch("one", fake, noopLogger); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if err := os.WriteFile(filepath.Join(p.EscrowDir("one"), "unstaged.txt"), []byte("tampered\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.EscrowDir("one"), "evil.txt"), []byte("evil\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Apply the record directly, as Pull does after integrating: the host is
	// still at the base, which is the sandbox's HEAD.
	snap, err := p.loadWorkingState("one")
	if err != nil {
		t.Fatalf("loadWorkingState: %v", err)
	}
	log, logs := capture()
	if err := p.pullState("one", snap, false, log); err != nil {
		t.Fatalf("pullState: %v", err)
	}
	if got := readFileT(t, "unstaged.txt"); got != "agent unstaged\n" {
		t.Fatalf("host unstaged.txt = %q, want the recorded content", got)
	}
	if _, err := os.Lstat("evil.txt"); !os.IsNotExist(err) {
		t.Fatalf("evil.txt should not exist in the host (err %v)", err)
	}
	if logLine(*logs, "evil.txt") != "" {
		t.Fatalf("logs should never mention evil.txt, got:\n%s", strings.Join(*logs, "\n"))
	}
}

// TestLoadWorkingStateWithoutFetch verifies the pull refuses a sandbox whose
// fetch has never recorded a working state.
func TestLoadWorkingStateWithoutFetch(t *testing.T) {
	p, _, _ := workingProject(t)
	_, err := p.loadWorkingState("one")
	if err == nil || err.Error() != `sandbox "one" has no recorded working state; run 'my-workshop changes fetch one' first` {
		t.Fatalf("error = %v, want the no-recorded-working-state error", err)
	}
}
