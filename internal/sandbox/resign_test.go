package sandbox

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bjornt/my-workshop/internal/testsupport/fakeworkshop"
	"github.com/bjornt/my-workshop/internal/testsupport/gitenv"
	"github.com/bjornt/my-workshop/internal/testsupport/gpgenv"
)

// resignProject sets up a host repository and sandbox for re-sign tests.
func resignProject(t *testing.T) (*Project, *fakeworkshop.FakeWorkshop, string) {
	t.Helper()
	p, fake := newProject(t, true)
	gitenv.CommitFile(t, ".", "README.md", "hi")
	if _, err := p.Create(CreateOptions{Name: "one", HostBranch: "main"}, fake, noopLogger); err != nil {
		t.Fatalf("Create: %v", err)
	}
	gpgenv.NewKey(t, p.Repo)
	return p, fake, p.TreeDir("one")
}

func TestReSignRound1(t *testing.T) {
	p, fake, tree := resignProject(t)

	agentCommit(t, tree, "a.txt", "hello", "Add a")
	agentCommit(t, tree, "b.txt", "world", "Add b")

	st, err := p.load("one")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	base := st.Base
	sandboxTip := strings.TrimSpace(gitenv.RunGit(t, tree, "rev-parse", "sandbox/one"))

	log, logs := capture()
	if err := p.Pull("one", PullOptions{ReSign: true}, fake, log); err != nil {
		t.Fatalf("Pull --re-sign: %v", err)
	}

	signedTip := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "main"))
	if signedTip == base {
		t.Fatalf("signed tip should not be the base")
	}
	if signedTip == sandboxTip {
		t.Fatalf("signed tip should not be the sandbox tip")
	}

	// Verify signature.
	if err := exec.Command("git", "-C", ".", "verify-commit", signedTip).Run(); err != nil {
		t.Fatalf("git verify-commit failed: %v", err)
	}

	// Verify tree.
	tree1 := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", signedTip+"^{tree}"))
	tree2 := strings.TrimSpace(gitenv.RunGit(t, tree, "rev-parse", sandboxTip+"^{tree}"))
	if tree1 != tree2 {
		t.Fatalf("tree mismatch: %s != %s", tree1, tree2)
	}

	// Verify author and committer.
	author := strings.TrimSpace(gitenv.RunGit(t, ".", "log", "-1", "--format=%an <%ae>", signedTip))
	wantAuthor := "Dev <dev@example.com>"
	if author != wantAuthor {
		t.Fatalf("author = %q, want %q", author, wantAuthor)
	}
	committer := strings.TrimSpace(gitenv.RunGit(t, ".", "log", "-1", "--format=%cn <%ce>", signedTip))
	wantCommitter := "Test User <test@example.com>"
	if committer != wantCommitter {
		t.Fatalf("committer = %q, want %q", committer, wantCommitter)
	}

	// Verify state.
	st2, err := p.load("one")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if st2.SignedTip != signedTip {
		t.Fatalf("signed_tip = %q, want %q", st2.SignedTip, signedTip)
	}
	if st2.SignedFrom != sandboxTip {
		t.Fatalf("signed_from = %q, want the sandbox tip %q", st2.SignedFrom, sandboxTip)
	}
	// Recording must not clobber the fetch's freshly recorded tips and
	// last-fetch outcome.
	if st2.Fetched["sandbox/one"] != sandboxTip {
		t.Fatalf("fetched tip = %q, want %q", st2.Fetched["sandbox/one"], sandboxTip)
	}
	if st2.LastFetch == nil {
		t.Fatal("last fetch should be recorded")
	}

	// Verify scratch ref gone.
	cmd := exec.Command("git", "-C", ".", "rev-parse", "refs/heads/my-workshop/re-sign-one")
	if err := cmd.Run(); err == nil {
		t.Fatalf("scratch ref should be gone")
	}

	// Verify logs.
	wantLog := fmt.Sprintf("Re-signed 2 commits onto %s (author preserved; committer and signature yours)", shortSHA(base))
	if !slices.Contains(*logs, wantLog) {
		t.Fatalf("logs should contain %q, got:\n%s", wantLog, strings.Join(*logs, "\n"))
	}
	wantIntegrate := fmt.Sprintf("Integrated into main: reset to %s with --re-sign (was %s)", shortSHA(signedTip), shortSHA(base))
	if !slices.Contains(*logs, wantIntegrate) {
		t.Fatalf("logs should contain %q, got:\n%s", wantIntegrate, strings.Join(*logs, "\n"))
	}
	wantUndo := fmt.Sprintf("undo with: git reset --hard %s", shortSHA(base))
	if !slices.Contains(*logs, wantUndo) {
		t.Fatalf("logs should contain %q, got:\n%s", wantUndo, strings.Join(*logs, "\n"))
	}
}

func TestReSignRound2(t *testing.T) {
	p, fake, tree := resignProject(t)

	agentCommit(t, tree, "a.txt", "hello", "Add a")
	if err := p.Pull("one", PullOptions{ReSign: true}, fake, noopLogger); err != nil {
		t.Fatalf("first Pull --re-sign: %v", err)
	}

	st1, err := p.load("one")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	signedTip1 := st1.SignedTip

	// Move the base with a push.
	gitenv.CommitFile(t, ".", "host.txt", "host")
	if err := p.Push("one", nil, PushOptions{}, fake, noopLogger); err != nil {
		t.Fatalf("Push: %v", err)
	}

	st2, err := p.load("one")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	newBase := st2.Base
	if newBase == signedTip1 {
		t.Fatalf("base should have moved")
	}

	// Rewrite and extend the sandbox chain.
	agent(t, tree, "reset", "--hard", "host/main")
	agentCommit(t, tree, "b.txt", "world", "Add b")

	// Pull --re-sign with the branch at the previous signed tip.
	log, logs := capture()
	if err := p.Pull("one", PullOptions{ReSign: true}, fake, log); err != nil {
		t.Fatalf("second Pull --re-sign: %v", err)
	}

	st3, err := p.load("one")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	signedTip2 := st3.SignedTip
	if signedTip2 == signedTip1 {
		t.Fatalf("signed tip should be new")
	}
	if signedTip2 == newBase {
		t.Fatalf("signed tip should not be the base")
	}

	// Verify trees.
	sandboxTip := strings.TrimSpace(gitenv.RunGit(t, tree, "rev-parse", "sandbox/one"))
	tree1 := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", signedTip2+"^{tree}"))
	tree2 := strings.TrimSpace(gitenv.RunGit(t, tree, "rev-parse", sandboxTip+"^{tree}"))
	if tree1 != tree2 {
		t.Fatalf("tree mismatch: %s != %s", tree1, tree2)
	}

	// Check logs.
	wantLog := fmt.Sprintf("Re-signed 1 commit onto %s", shortSHA(newBase))
	if !slices.ContainsFunc(*logs, func(l string) bool { return strings.HasPrefix(l, wantLog) }) {
		t.Fatalf("logs should contain %q, got:\n%s", wantLog, strings.Join(*logs, "\n"))
	}
}

func TestReSignGuardRefusal(t *testing.T) {
	p, fake, tree := resignProject(t)

	agentCommit(t, tree, "a.txt", "hello", "Add a")
	if err := p.Pull("one", PullOptions{ReSign: true}, fake, noopLogger); err != nil {
		t.Fatalf("Pull --re-sign: %v", err)
	}

	st, _ := p.load("one")

	// Add an own commit to the host branch.
	agentCommit(t, ".", "own.txt", "own", "Own commit")
	ownTip := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "main"))

	// Add a commit to the sandbox.
	agentCommit(t, tree, "b.txt", "world", "Add b")

	err := p.Pull("one", PullOptions{ReSign: true}, fake, noopLogger)
	if err == nil {
		t.Fatalf("expected refusal")
	}
	tip := strings.TrimSpace(gitenv.RunGit(t, p.EscrowDir("one"), "rev-parse", "sandbox/one"))
	want := fmt.Sprintf("refusing to re-sign branch \"main\": its tip %s is neither the sandbox's base nor the recorded signed tip, so moving it could discard your own commits; re-sign by hand:\n  git checkout -B re-sign %s\n  git rebase -S --force-rebase --onto %s %s re-sign\n  git checkout main && git reset --hard re-sign", shortSHA(ownTip), shortSHA(tip), shortSHA(st.Base), shortSHA(st.Base))
	if err.Error() != want {
		t.Fatalf("error = %q, want %q", err.Error(), want)
	}

	// Verify branch, signed_tip, HEAD unchanged.
	if tip := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "main")); tip != ownTip {
		t.Fatalf("branch tip = %q, want %q", tip, ownTip)
	}
	st2, _ := p.load("one")
	if st2.SignedTip != st.SignedTip {
		t.Fatalf("signed_tip changed")
	}
}

func TestReSignMergeRefusal(t *testing.T) {
	p, fake, tree := resignProject(t)

	agentCommit(t, tree, "a.txt", "hello", "Add a")
	agentCommit(t, tree, "b.txt", "world", "Add b")

	// Create a merge commit in the sandbox.
	agent(t, tree, "checkout", "-b", "branch1")
	agentCommit(t, tree, "c.txt", "branch1", "Add c")
	agent(t, tree, "checkout", "sandbox/one")
	agentCommit(t, tree, "d.txt", "main", "Add d")
	agent(t, tree, "merge", "--no-ff", "branch1", "-m", "merge")

	st, _ := p.load("one")
	err := p.Pull("one", PullOptions{ReSign: true}, fake, noopLogger)
	if err == nil {
		t.Fatalf("expected refusal")
	}
	tip := strings.TrimSpace(gitenv.RunGit(t, p.EscrowDir("one"), "rev-parse", "sandbox/one"))
	want := fmt.Sprintf("refusing to re-sign: the chain %s..%s contains merge commits; re-sign by hand:\n  git checkout -B re-sign %s\n  git rebase -S --force-rebase --rebase-merges --onto %s %s re-sign\n  git checkout main && git reset --hard re-sign", shortSHA(st.Base), shortSHA(tip), shortSHA(tip), shortSHA(st.Base), shortSHA(st.Base))
	if err.Error() != want {
		t.Fatalf("error = %q, want %q", err.Error(), want)
	}
}

func TestReSignEmptyChain(t *testing.T) {
	p, fake, tree := resignProject(t)

	agentCommit(t, tree, "a.txt", "hello", "Add a")
	if err := p.Pull("one", PullOptions{ReSign: true}, fake, noopLogger); err != nil {
		t.Fatalf("Pull --re-sign: %v", err)
	}

	st, _ := p.load("one")
	signedTip := st.SignedTip

	// Empty the chain.
	agent(t, tree, "reset", "--hard", st.Base)

	log, logs := capture()
	if err := p.Pull("one", PullOptions{ReSign: true}, fake, log); err != nil {
		t.Fatalf("Pull --re-sign: %v", err)
	}

	// Verify reset to base.
	if tip := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "main")); tip != st.Base {
		t.Fatalf("branch tip = %q, want %q", tip, st.Base)
	}
	st2, _ := p.load("one")
	if st2.SignedTip != "" {
		t.Fatalf("signed_tip should be cleared")
	}
	if st2.SignedFrom != "" {
		t.Fatalf("signed_from should be cleared, got %q", st2.SignedFrom)
	}
	wantUndo := fmt.Sprintf("undo with: git reset --hard %s", shortSHA(signedTip))
	if !slices.Contains(*logs, wantUndo) {
		t.Fatalf("logs should contain %q, got:\n%s", wantUndo, strings.Join(*logs, "\n"))
	}
}

func TestReSignNonIdempotence(t *testing.T) {
	p, fake, tree := resignProject(t)

	agentCommit(t, tree, "a.txt", "hello", "Add a")
	if err := p.Pull("one", PullOptions{ReSign: true}, fake, noopLogger); err != nil {
		t.Fatalf("Pull --re-sign: %v", err)
	}

	st, _ := p.load("one")
	signedTip1 := st.SignedTip

	time.Sleep(1 * time.Second)
	if err := p.Pull("one", PullOptions{ReSign: true}, fake, noopLogger); err != nil {
		t.Fatalf("Pull --re-sign: %v", err)
	}

	st2, _ := p.load("one")
	signedTip2 := st2.SignedTip
	if signedTip2 == signedTip1 {
		t.Fatalf("signed tip should be new")
	}
}

func TestReSignSigningFailure(t *testing.T) {
	p, fake, tree := resignProject(t)

	agentCommit(t, tree, "a.txt", "hello", "Add a")

	st, _ := p.load("one")

	// Get the key fingerprint, then delete the secret key.
	cmd := exec.Command("gpg", "--list-keys", "--with-colons")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("gpg list failed: %v", err)
	}
	var fingerprint string
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(line, "fpr:") {
			fields := strings.Split(line, ":")
			fingerprint = fields[9]
			break
		}
	}
	if fingerprint == "" {
		t.Fatalf("could not find fingerprint")
	}
	cmd = exec.Command("gpg", "--batch", "--yes", "--delete-secret-and-public-key", fingerprint)
	if err := cmd.Run(); err != nil {
		t.Fatalf("gpg delete failed: %v", err)
	}

	err = p.Pull("one", PullOptions{ReSign: true}, fake, noopLogger)
	if err == nil {
		t.Fatalf("expected error")
	}

	// Verify HEAD back on branch.
	if tip := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "main")); tip != st.Base {
		t.Fatalf("branch tip = %q, want %q", tip, st.Base)
	}

	// Verify scratch ref gone.
	cmd = exec.Command("git", "-C", ".", "rev-parse", "refs/heads/my-workshop/re-sign-one")
	if err := cmd.Run(); err == nil {
		t.Fatalf("scratch ref should be gone")
	}
}

func TestReSignDirtyTree(t *testing.T) {
	p, fake, tree := resignProject(t)

	agentCommit(t, tree, "a.txt", "hello", "Add a")

	st, _ := p.load("one")

	// Make the host tree dirty.
	if err := os.WriteFile(filepath.Join(".", "README.md"), []byte("dirty"), 0o644); err != nil {
		t.Fatal(err)
	}

	err := p.Pull("one", PullOptions{ReSign: true}, fake, noopLogger)
	if err == nil {
		t.Fatalf("expected error")
	}

	// Verify branch untouched.
	if tip := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "main")); tip != st.Base {
		t.Fatalf("branch tip = %q, want %q", tip, st.Base)
	}
}

func TestReSignUndo(t *testing.T) {
	p, fake, tree := resignProject(t)

	agentCommit(t, tree, "a.txt", "hello", "Add a")

	st, _ := p.load("one")
	base := st.Base

	log, logs := capture()
	if err := p.Pull("one", PullOptions{ReSign: true}, fake, log); err != nil {
		t.Fatalf("Pull --re-sign: %v", err)
	}

	wantUndo := fmt.Sprintf("undo with: git reset --hard %s", shortSHA(base))
	if !slices.Contains(*logs, wantUndo) {
		t.Fatalf("logs should contain %q, got:\n%s", wantUndo, strings.Join(*logs, "\n"))
	}

	// Run undo.
	if err := exec.Command("git", "-C", ".", "reset", "--hard", base).Run(); err != nil {
		t.Fatalf("undo failed: %v", err)
	}

	if tip := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "main")); tip != base {
		t.Fatalf("branch tip = %q, want %q", tip, base)
	}
}

func TestReSignCompositionWorkingState(t *testing.T) {
	p, fake, tree := resignProject(t)

	agentCommit(t, tree, "a.txt", "hello", "Add a")

	// Set up staged, unstaged, and untracked state in the sandbox.
	if err := os.WriteFile(filepath.Join(tree, "staged.txt"), []byte("staged"), 0o644); err != nil {
		t.Fatal(err)
	}
	agent(t, tree, "add", "staged.txt")
	if err := os.WriteFile(filepath.Join(tree, "unstaged.txt"), []byte("unstaged"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tree, "untracked.txt"), []byte("untracked"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Pull --re-sign with working state.
	if err := p.Pull("one", PullOptions{ReSign: true}, fake, noopLogger); err != nil {
		t.Fatalf("Pull --re-sign: %v", err)
	}

	// Verify staged stays staged.
	status := gitenv.RunGit(t, ".", "status", "--porcelain")
	if !strings.Contains(status, "A  staged.txt") {
		t.Fatalf("staged.txt should be staged, got:\n%s", status)
	}
}

func TestReSignCompositionCommitsOnly(t *testing.T) {
	p, fake, tree := resignProject(t)

	agentCommit(t, tree, "a.txt", "hello", "Add a")

	// Set up staged, unstaged, and untracked state in the sandbox.
	if err := os.WriteFile(filepath.Join(tree, "staged.txt"), []byte("staged"), 0o644); err != nil {
		t.Fatal(err)
	}
	agent(t, tree, "add", "staged.txt")
	if err := os.WriteFile(filepath.Join(tree, "unstaged.txt"), []byte("unstaged"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tree, "untracked.txt"), []byte("untracked"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Pull --re-sign --commits-only.
	if err := p.Pull("one", PullOptions{ReSign: true, CommitsOnly: true}, fake, noopLogger); err != nil {
		t.Fatalf("Pull --re-sign --commits-only: %v", err)
	}

	// Verify working state not pulled.
	if _, err := os.Stat(filepath.Join(".", "staged.txt")); err == nil {
		t.Fatalf("staged.txt should not be in host")
	}
}

// assertNoFetch proves a preflight failure happened before the fetch: the
// state records no last fetch and the escrow was never created.
func assertNoFetch(t *testing.T, p *Project, name string) {
	t.Helper()
	st, err := p.load(name)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if st.LastFetch != nil {
		t.Fatalf("LastFetch should be nil after a preflight failure, got: %+v", st.LastFetch)
	}
	if _, err := os.Lstat(p.EscrowDir(name)); !os.IsNotExist(err) {
		t.Fatalf("the escrow should not exist after a preflight failure (err = %v)", err)
	}
}

func TestReSignPreflightErrors(t *testing.T) {
	t.Run("missing key", func(t *testing.T) {
		p, fake, _ := resignProject(t)
		gitenv.RunGit(t, p.Repo, "config", "--unset", "user.signingkey")
		log, _ := capture()
		err := p.Pull("one", PullOptions{ReSign: true}, fake, log)
		want := "re-signing needs a signing key: set user.signingkey (and commit.gpgsign if you want your own commits signed)"
		if err == nil || err.Error() != want {
			t.Fatalf("expected the key error, got: %v", err)
		}
		assertNoFetch(t, p, "one")
	})

	t.Run("detached HEAD", func(t *testing.T) {
		p, fake, _ := resignProject(t)
		gitenv.RunGit(t, p.Repo, "checkout", "--detach")
		log, _ := capture()
		err := p.Pull("one", PullOptions{ReSign: true}, fake, log)
		want := "--re-sign needs the sandbox's branch checked out: HEAD is detached"
		if err == nil || err.Error() != want {
			t.Fatalf("expected the detached error, got: %v", err)
		}
		assertNoFetch(t, p, "one")
	})

	t.Run("untied sandbox", func(t *testing.T) {
		p, fake := newProject(t, true)
		if _, err := p.Create(CreateOptions{Name: "one"}, fake, noopLogger); err != nil {
			t.Fatalf("Create: %v", err)
		}
		gpgenv.NewKey(t, p.Repo)
		log, _ := capture()
		err := p.Pull("one", PullOptions{ReSign: true}, fake, log)
		want := `--re-sign integrates into the sandbox's branch: sandbox "one" is not tied to a branch; pull without --re-sign and integrate by hand`
		if err == nil || err.Error() != want {
			t.Fatalf("expected the untied error, got: %v", err)
		}
		assertNoFetch(t, p, "one")
	})

	t.Run("wrong branch", func(t *testing.T) {
		p, fake := newProject(t, true)
		if _, err := p.Create(CreateOptions{Name: "one", HostBranch: "fix-login"}, fake, noopLogger); err != nil {
			t.Fatalf("Create: %v", err)
		}
		gpgenv.NewKey(t, p.Repo)
		log, _ := capture()
		err := p.Pull("one", PullOptions{ReSign: true}, fake, log)
		want := `--re-sign integrates into the sandbox's branch: sandbox "one" belongs to branch "fix-login", not "main"; run it from that branch or pull without --re-sign`
		if err == nil || err.Error() != want {
			t.Fatalf("expected the wrong-branch error, got: %v", err)
		}
		assertNoFetch(t, p, "one")
	})
}
