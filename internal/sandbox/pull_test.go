package sandbox

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bjornt/my-workshop/internal/testsupport/fakeworkshop"
	"github.com/bjornt/my-workshop/internal/testsupport/gitenv"
)

// pullProject builds a host repository whose base commit has a parent, then
// creates sandbox one tied to the current branch main, so integrate applies.
func pullProject(t *testing.T) (*Project, *fakeworkshop.FakeWorkshop, string) {
	t.Helper()
	p, fake := newProject(t, true)
	gitenv.CommitFile(t, ".", "README.md", "hi\n")
	if _, err := p.Create(CreateOptions{Name: "one", HostBranch: "main"}, fake, noopLogger); err != nil {
		t.Fatalf("Create: %v", err)
	}
	return p, fake, p.TreeDir("one")
}

func TestPullFastForwards(t *testing.T) {
	p, fake, tree := pullProject(t)
	agentCommit(t, tree, "a.txt", "a\n", "a")
	agentCommit(t, tree, "b.txt", "b\n", "b")

	st, err := p.load("one")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	base := st.Base
	tip := strings.TrimSpace(gitenv.RunGit(t, tree, "rev-parse", "sandbox/one"))

	log, logs := capture()
	if err := p.Pull("one", PullOptions{}, fake, log); err != nil {
		t.Fatalf("Pull: %v", err)
	}

	if got := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "main")); got != tip {
		t.Fatalf("main = %q, want the sandbox tip %q", got, tip)
	}
	if got := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "main@{1}")); got != base {
		t.Fatalf("main@{1} = %q, want the previous tip %q", got, base)
	}
	if _, err := os.Stat(filepath.Join(".", "a.txt")); err != nil {
		t.Fatalf("the working tree should hold the agent's files: %v", err)
	}
	want := fmt.Sprintf("Integrated into main: fast-forwarded to %s (2 commits)", shortSHA(tip))
	if !slices.Contains(*logs, want) {
		t.Fatalf("logs should contain %q, got:\n%s", want, strings.Join(*logs, "\n"))
	}
	undo := fmt.Sprintf("undo with: git reset --hard %s", shortSHA(base))
	if !slices.Contains(*logs, undo) {
		t.Fatalf("logs should contain %q, got:\n%s", undo, strings.Join(*logs, "\n"))
	}
}

func TestPullCountsOneCommitSingular(t *testing.T) {
	p, fake, tree := pullProject(t)
	agentCommit(t, tree, "a.txt", "a\n", "a")

	log, logs := capture()
	if err := p.Pull("one", PullOptions{}, fake, log); err != nil {
		t.Fatalf("Pull: %v", err)
	}
	if !slices.ContainsFunc(*logs, func(l string) bool { return strings.HasSuffix(l, "(1 commit)") }) {
		t.Fatalf("logs should use the singular commit count, got:\n%s", strings.Join(*logs, "\n"))
	}
}

func TestPullSecondRunIsUpToDate(t *testing.T) {
	p, fake, tree := pullProject(t)
	agentCommit(t, tree, "a.txt", "a\n", "a")
	if err := p.Pull("one", PullOptions{}, fake, noopLogger); err != nil {
		t.Fatalf("first Pull: %v", err)
	}

	log, logs := capture()
	if err := p.Pull("one", PullOptions{}, fake, log); err != nil {
		t.Fatalf("second Pull: %v", err)
	}
	if !slices.Contains(*logs, "Integrated into main: already up to date") {
		t.Fatalf("second pull should report up to date, got:\n%s", strings.Join(*logs, "\n"))
	}
	if slices.ContainsFunc(*logs, func(l string) bool { return strings.HasPrefix(l, "undo with:") }) {
		t.Fatalf("an up-to-date pull should print no undo line, got:\n%s", strings.Join(*logs, "\n"))
	}
}

func TestPullDivergedRefuses(t *testing.T) {
	p, fake, tree := pullProject(t)
	agentCommit(t, tree, "a.txt", "a\n", "a")
	if err := p.Pull("one", PullOptions{}, fake, noopLogger); err != nil {
		t.Fatalf("first Pull: %v", err)
	}

	agentCommit(t, tree, "b.txt", "b\n", "b")    // the agent commits again
	gitenv.CommitFile(t, ".", "user.txt", "u\n") // so does the user

	userTip := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "main"))
	tip := strings.TrimSpace(gitenv.RunGit(t, tree, "rev-parse", "sandbox/one"))

	log, logs := capture()
	err := p.Pull("one", PullOptions{}, fake, log)
	want := "your branch has commits the sandbox does not; integrate by hand (git merge sandbox/one/sandbox/one) or discard your commits and take the sandbox's chain with 'my-workshop changes pull --force'"
	if err == nil || err.Error() != want {
		t.Fatalf("error = %v, want %q", err, want)
	}
	if got := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "main")); got != userTip {
		t.Fatalf("main moved to %q, want it left at %q", got, userTip)
	}
	if got := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "refs/remotes/sandbox/one/sandbox/one")); got != tip {
		t.Fatalf("namespace ref = %q, want the fetched tip %q", got, tip)
	}
	if !slices.ContainsFunc(*logs, func(l string) bool { return strings.HasPrefix(l, "Fetched sandbox one") }) {
		t.Fatalf("the fetch report should still be printed, got:\n%s", strings.Join(*logs, "\n"))
	}
}

func TestPullForceResetsRewrittenChain(t *testing.T) {
	p, fake, tree := pullProject(t)
	agentCommit(t, tree, "a.txt", "a\n", "a")
	if err := p.Pull("one", PullOptions{}, fake, noopLogger); err != nil {
		t.Fatalf("first Pull: %v", err)
	}
	st, err := p.load("one")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	base := st.Base
	oldTip := st.Fetched["sandbox/one"]

	// The agent rewrites its chain: reset to the base and commit something else.
	agent(t, tree, "reset", "--hard", base)
	agentCommit(t, tree, "c.txt", "c\n", "c")
	newTip := strings.TrimSpace(gitenv.RunGit(t, tree, "rev-parse", "sandbox/one"))

	log, logs := capture()
	if err := p.Pull("one", PullOptions{Force: true}, fake, log); err != nil {
		t.Fatalf("Pull --force: %v", err)
	}
	if got := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "main")); got != newTip {
		t.Fatalf("main = %q, want the rewritten tip %q", got, newTip)
	}
	want := fmt.Sprintf("Integrated into main: reset to %s with --force (was %s)", shortSHA(newTip), shortSHA(oldTip))
	if !slices.Contains(*logs, want) {
		t.Fatalf("logs should contain %q, got:\n%s", want, strings.Join(*logs, "\n"))
	}
	if !slices.Contains(*logs, fmt.Sprintf("undo with: git reset --hard %s", shortSHA(oldTip))) {
		t.Fatalf("logs should contain the undo line to the old tip, got:\n%s", strings.Join(*logs, "\n"))
	}
}

func TestPullForceRefusesOwnCommits(t *testing.T) {
	p, fake, tree := pullProject(t)
	agentCommit(t, tree, "a.txt", "a\n", "a")
	if err := p.Pull("one", PullOptions{}, fake, noopLogger); err != nil {
		t.Fatalf("first Pull: %v", err)
	}

	agentCommit(t, tree, "b.txt", "b\n", "b")    // the agent moves its tip
	gitenv.CommitFile(t, ".", "user.txt", "u\n") // the user commits too

	userTip := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "main"))
	log, _ := capture()
	err := p.Pull("one", PullOptions{Force: true}, fake, log)
	want := fmt.Sprintf("refusing to reset branch \"main\": its tip %s is neither the sandbox's base, a fetched tip, nor the recorded signed tip, so resetting could discard your own commits; integrate by hand with 'git merge sandbox/one/sandbox/one'", shortSHA(userTip))
	if err == nil || err.Error() != want {
		t.Fatalf("error = %v, want %q", err, want)
	}
	if got := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "main")); got != userTip {
		t.Fatalf("a refused reset moved main to %q, want %q", got, userTip)
	}
}

// TestIntegrateForceGuardMembers covers the base and signed-tip members of the
// --force guard, which are otherwise shadowed by the fast-forward check when
// the fetch's base rule holds.
func TestIntegrateForceGuardMembers(t *testing.T) {
	p, _, _ := pullProject(t)
	st, err := p.load("one")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	base := st.Base
	if cur := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "HEAD")); cur != base {
		t.Fatalf("HEAD = %q, want the base %q", cur, base)
	}

	// An unrelated tip the fast-forward check must reject, so the guard decides.
	treeSHA := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "HEAD^{tree}"))
	tip := strings.TrimSpace(gitenv.RunGit(t, ".", "commit-tree", treeSHA, "-m", "orphan"))
	gitenv.RunGit(t, ".", "update-ref", "refs/remotes/sandbox/one/sandbox/one", tip)

	t.Run("base", func(t *testing.T) {
		log, logs := capture()
		if _, err := p.integrate("one", st, PullOptions{Force: true}, log); err != nil {
			t.Fatalf("integrate: %v", err)
		}
		if got := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "main")); got != tip {
			t.Fatalf("main = %q, want the reset tip %q", got, tip)
		}
		if !slices.ContainsFunc(*logs, func(l string) bool { return strings.HasPrefix(l, "Integrated into main: reset to ") }) {
			t.Fatalf("logs should contain the reset line, got:\n%s", strings.Join(*logs, "\n"))
		}
	})

	t.Run("signed tip", func(t *testing.T) {
		gitenv.RunGit(t, ".", "reset", "--hard", base)
		signed := State{Name: "one", HostBranch: "main", Base: strings.Repeat("0", 40), SignedTip: base}
		if _, err := p.integrate("one", signed, PullOptions{Force: true}, noopLogger); err != nil {
			t.Fatalf("integrate: %v", err)
		}
		if got := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "main")); got != tip {
			t.Fatalf("main = %q, want the reset tip %q", got, tip)
		}
	})
}

func TestPullCrossBranchFetchesOnly(t *testing.T) {
	p, fake := newProject(t, true)
	gitenv.CommitFile(t, ".", "README.md", "hi\n")
	if _, err := p.Create(CreateOptions{Name: "one", HostBranch: "fix-login"}, fake, noopLogger); err != nil {
		t.Fatalf("Create: %v", err)
	}
	tree := p.TreeDir("one")
	agentCommit(t, tree, "a.txt", "a\n", "a")
	before := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "main"))

	log, logs := capture()
	if err := p.Pull("one", PullOptions{}, fake, log); err != nil {
		t.Fatalf("Pull: %v", err)
	}
	if !slices.ContainsFunc(*logs, func(l string) bool { return strings.HasPrefix(l, "Fetched sandbox one") }) {
		t.Fatalf("the fetch report should be printed, got:\n%s", strings.Join(*logs, "\n"))
	}
	want := "integrate skipped: sandbox \"one\" belongs to branch \"fix-login\", not \"main\"; integrate by hand with 'git merge sandbox/one/sandbox/one'"
	if !slices.Contains(*logs, want) {
		t.Fatalf("logs should contain %q, got:\n%s", want, strings.Join(*logs, "\n"))
	}
	if got := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "main")); got != before {
		t.Fatalf("main moved to %q, want it left at %q", got, before)
	}
}

func TestPullUntiedSandboxFetchesOnly(t *testing.T) {
	p, fake := newProject(t, true)
	gitenv.CommitFile(t, ".", "README.md", "hi\n")
	if _, err := p.Create(CreateOptions{Name: "one"}, fake, noopLogger); err != nil {
		t.Fatalf("Create: %v", err)
	}
	tree := p.TreeDir("one")
	agentCommit(t, tree, "a.txt", "a\n", "a")

	log, logs := capture()
	if err := p.Pull("one", PullOptions{}, fake, log); err != nil {
		t.Fatalf("Pull: %v", err)
	}
	want := "integrate skipped: sandbox \"one\" is not tied to a branch; integrate by hand with 'git merge sandbox/one/sandbox/one'"
	if !slices.Contains(*logs, want) {
		t.Fatalf("logs should contain %q, got:\n%s", want, strings.Join(*logs, "\n"))
	}
}

func TestPullDetachedHeadFetchesOnly(t *testing.T) {
	p, fake, tree := pullProject(t)
	agentCommit(t, tree, "a.txt", "a\n", "a")
	gitenv.RunGit(t, ".", "checkout", "--detach")

	log, logs := capture()
	if err := p.Pull("one", PullOptions{}, fake, log); err != nil {
		t.Fatalf("Pull: %v", err)
	}
	want := "integrate skipped: HEAD is detached; integrate by hand with 'git merge sandbox/one/sandbox/one'"
	if !slices.Contains(*logs, want) {
		t.Fatalf("logs should contain %q, got:\n%s", want, strings.Join(*logs, "\n"))
	}
}

func TestPullNoIntegrateFetchesOnly(t *testing.T) {
	p, fake, tree := pullProject(t)
	agentCommit(t, tree, "a.txt", "a\n", "a")
	before := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "main"))

	log, logs := capture()
	if err := p.Pull("one", PullOptions{NoIntegrate: true}, fake, log); err != nil {
		t.Fatalf("Pull --no-integrate: %v", err)
	}
	want := "integrate skipped (--no-integrate); review with 'git log -p sandbox/one/sandbox/one'"
	if !slices.Contains(*logs, want) {
		t.Fatalf("logs should contain %q, got:\n%s", want, strings.Join(*logs, "\n"))
	}
	if got := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "main")); got != before {
		t.Fatalf("main moved to %q, want it left at %q", got, before)
	}
	tip := strings.TrimSpace(gitenv.RunGit(t, tree, "rev-parse", "sandbox/one"))
	if got := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "refs/remotes/sandbox/one/sandbox/one")); got != tip {
		t.Fatalf("namespace ref = %q, want the fetched tip %q", got, tip)
	}
}

func TestPullSandboxWithoutMainBranchFetchesOnly(t *testing.T) {
	p, fake, tree := pullProject(t)
	agentCommit(t, tree, "a.txt", "a\n", "a")
	agent(t, tree, "branch", "-m", "work") // the sandbox no longer has sandbox/one

	log, logs := capture()
	if err := p.Pull("one", PullOptions{}, fake, log); err != nil {
		t.Fatalf("Pull: %v", err)
	}
	want := "integrate skipped: sandbox \"one\" has no branch \"sandbox/one\""
	if !slices.Contains(*logs, want) {
		t.Fatalf("logs should contain %q, got:\n%s", want, strings.Join(*logs, "\n"))
	}
}

func TestPullDirtyTreeBlocksFastForwardThenSucceeds(t *testing.T) {
	p, fake := newProject(t, true)
	gitenv.CommitFile(t, ".", "x.txt", "one\n") // part of the base
	if _, err := p.Create(CreateOptions{Name: "one", HostBranch: "main"}, fake, noopLogger); err != nil {
		t.Fatalf("Create: %v", err)
	}
	tree := p.TreeDir("one")
	if err := os.WriteFile(filepath.Join(tree, "x.txt"), []byte("two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	agent(t, tree, "add", "--", "x.txt")
	agent(t, tree, "commit", "-m", "change x")
	tip := strings.TrimSpace(gitenv.RunGit(t, tree, "rev-parse", "sandbox/one"))

	// A conflicting local edit blocks the fast-forward.
	if err := os.WriteFile("x.txt", []byte("local\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	log, _ := capture()
	err := p.Pull("one", PullOptions{}, fake, log)
	if err == nil || !strings.Contains(err.Error(), "Your local changes") {
		t.Fatalf("a dirty tree should fail the integrate with Git's message, got: %v", err)
	}
	if got := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "refs/remotes/sandbox/one/sandbox/one")); got != tip {
		t.Fatalf("the fetch results should stand: namespace ref = %q, want %q", got, tip)
	}

	// Stashing and re-running integrates.
	gitenv.RunGit(t, ".", "stash")
	if err := p.Pull("one", PullOptions{}, fake, noopLogger); err != nil {
		t.Fatalf("re-run Pull: %v", err)
	}
	if got := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "main")); got != tip {
		t.Fatalf("main = %q, want %q", got, tip)
	}
	data, err := os.ReadFile("x.txt")
	if err != nil {
		t.Fatalf("read x.txt: %v", err)
	}
	if string(data) != "two\n" {
		t.Fatalf("x.txt = %q, want the agent's content", data)
	}
}
