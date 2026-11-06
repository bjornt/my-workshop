package sandbox

import (
	"os"
	"strings"
	"testing"

	"github.com/bjornt/my-workshop/internal/testsupport/gitenv"
)

// sandboxLocal returns the clone's HEAD, local branches, and status as a
// snapshot string. Running host Git in a clone is fine in tests without
// planted hooks.
func sandboxLocal(t *testing.T, tree string) string {
	t.Helper()
	return gitenv.RunGit(t, tree, "rev-parse", "HEAD") +
		gitenv.RunGit(t, tree, "for-each-ref", "refs/heads/") +
		gitenv.RunGit(t, tree, "status", "--porcelain")
}

func TestPushDeliversBaseBranchAndMovesBase(t *testing.T) {
	p, fake, tree := fetchProject(t)
	before, err := p.load("one")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	gitenv.CommitFile(t, ".", "c.txt", "c\n")

	hostBefore := hostRefs(t)
	localBefore := sandboxLocal(t, tree)
	log, logs := capture()
	if err := p.Push("one", nil, fake, log); err != nil {
		t.Fatalf("Push: %v", err)
	}

	hostMain := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "main"))
	if got := strings.TrimSpace(gitenv.RunGit(t, tree, "rev-parse", "refs/remotes/host/main")); got != hostMain {
		t.Fatalf("clone refs/remotes/host/main = %q, want host main %q", got, hostMain)
	}
	if after := hostRefs(t); after != hostBefore {
		t.Fatalf("host state changed:\nbefore: %q\nafter:  %q", hostBefore, after)
	}
	if local := sandboxLocal(t, tree); local != localBefore {
		t.Fatalf("sandbox working state changed:\nbefore: %q\nafter:  %q", localBefore, local)
	}
	st, err := p.load("one")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if st.Base != hostMain || st.Pushed["main"] != hostMain {
		t.Fatalf("state after push: Base = %q, Pushed = %v, want both %q", st.Base, st.Pushed, hostMain)
	}
	if got := logLine(*logs, "host/main:"); !strings.Contains(got, "host/main: new, now "+shortSHA(hostMain)) {
		t.Fatalf("branch line = %q, want 'new, now %s'", got, shortSHA(hostMain))
	}
	want := "The base of sandbox one moved from " + shortSHA(before.Base) + " to " + shortSHA(hostMain)
	if got := logLine(*logs, "The base of sandbox one moved"); !strings.Contains(got, want) {
		t.Fatalf("base line = %q, want it to contain %q", got, want)
	}
	assertTmpEmpty(t, p)
}

func TestPushThenRebaseThenFetch(t *testing.T) {
	p, fake, tree := fetchProject(t)
	agentCommit(t, tree, "a.txt", "a\n", "a")
	log, _ := capture()
	if err := p.Fetch("one", fake, log); err != nil {
		t.Fatalf("first fetch: %v", err)
	}

	gitenv.CommitFile(t, ".", "host.txt", "host\n")
	log, _ = capture()
	if err := p.Push("one", nil, fake, log); err != nil {
		t.Fatalf("Push: %v", err)
	}
	agent(t, tree, "rebase", "host/main")

	log, logs := capture()
	if err := p.Fetch("one", fake, log); err != nil {
		t.Fatalf("fetch after rebase: %v", err)
	}
	out := strings.Join(*logs, "\n")
	if !strings.Contains(out, "rewritten since the last fetch") || !strings.Contains(out, "git range-diff") {
		t.Fatalf("fetch should report the rewrite with a range-diff hint, got:\n%s", out)
	}
	hostMain := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "main"))
	tip := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "refs/remotes/sandbox/one/sandbox/one"))
	if ok, err := isAncestor(p.Repo, hostMain, tip); err != nil || !ok {
		t.Fatalf("fetched tip %s should contain host main %s (ok = %v, err = %v)", tip, hostMain, ok, err)
	}
}

func TestFetchAfterPushRejectsBranchesWithoutPushedCommits(t *testing.T) {
	t.Run("not rebased", func(t *testing.T) {
		p, fake, tree := fetchProject(t)
		agentCommit(t, tree, "a.txt", "a\n", "a")
		gitenv.CommitFile(t, ".", "host.txt", "host\n")
		log, _ := capture()
		if err := p.Push("one", nil, fake, log); err != nil {
			t.Fatalf("Push: %v", err)
		}
		refsBefore := strings.TrimSpace(gitenv.RunGit(t, ".", "for-each-ref", "refs/remotes/sandbox/"))
		stBefore, err := p.load("one")
		if err != nil {
			t.Fatalf("load: %v", err)
		}

		log, _ = capture()
		err = p.Fetch("one", fake, log)
		if err == nil || !strings.Contains(err.Error(), "do not contain its base commit") || !strings.Contains(err.Error(), "rebase or merge them onto host/main") {
			t.Fatalf("expected the push-aware rejection, got: %v", err)
		}
		if refs := strings.TrimSpace(gitenv.RunGit(t, ".", "for-each-ref", "refs/remotes/sandbox/")); refs != refsBefore {
			t.Fatalf("sandbox refs changed:\nbefore: %q\nafter:  %q", refsBefore, refs)
		}
		st, err := p.load("one")
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		if len(st.Fetched) != len(stBefore.Fetched) {
			t.Fatalf("Fetched changed: was %v, now %v", stBefore.Fetched, st.Fetched)
		}
		assertTmpEmpty(t, p)
	})

	t.Run("dropped after rebase", func(t *testing.T) {
		p, fake, tree := fetchProject(t)
		agentCommit(t, tree, "a.txt", "a\n", "a")
		gitenv.CommitFile(t, ".", "host.txt", "host\n")
		oldBase, err := p.load("one")
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		log, _ := capture()
		if err := p.Push("one", nil, fake, log); err != nil {
			t.Fatalf("Push: %v", err)
		}
		agent(t, tree, "rebase", "host/main")
		agent(t, tree, "reset", "--hard", oldBase.Base)
		agentCommit(t, tree, "b.txt", "b\n", "b")
		refsBefore := strings.TrimSpace(gitenv.RunGit(t, ".", "for-each-ref", "refs/remotes/sandbox/"))
		stBefore, err := p.load("one")
		if err != nil {
			t.Fatalf("load: %v", err)
		}

		log, _ = capture()
		fetchErr := p.Fetch("one", fake, log)
		if fetchErr == nil || !strings.Contains(fetchErr.Error(), "do not contain its base commit") || !strings.Contains(fetchErr.Error(), "rebase or merge them onto host/main") {
			t.Fatalf("expected the push-aware rejection, got: %v", fetchErr)
		}
		if refs := strings.TrimSpace(gitenv.RunGit(t, ".", "for-each-ref", "refs/remotes/sandbox/")); refs != refsBefore {
			t.Fatalf("sandbox refs changed:\nbefore: %q\nafter:  %q", refsBefore, refs)
		}
		st, err := p.load("one")
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		if len(st.Fetched) != len(stBefore.Fetched) {
			t.Fatalf("Fetched changed: was %v, now %v", stBefore.Fetched, st.Fetched)
		}
	})
}

func TestPushBranchOlderThanBase(t *testing.T) {
	p, fake, tree := fetchProject(t)
	gitenv.RunGit(t, ".", "branch", "old", "HEAD~1")
	stBefore, err := p.load("one")
	if err != nil {
		t.Fatalf("load: %v", err)
	}

	log, _ := capture()
	if err := p.Push("one", []string{"old"}, fake, log); err != nil {
		t.Fatalf("Push: %v", err)
	}

	hostOld := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "old"))
	if got := strings.TrimSpace(gitenv.RunGit(t, tree, "rev-parse", "refs/remotes/host/old")); got != hostOld {
		t.Fatalf("clone refs/remotes/host/old = %q, want host old %q", got, hostOld)
	}
	st, err := p.load("one")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if st.Base != stBefore.Base {
		t.Fatalf("Base moved from %q to %q pushing a branch older than the base", stBefore.Base, st.Base)
	}
}

func TestPushReportStates(t *testing.T) {
	p, fake, _ := fetchProject(t)

	log, logs := capture()
	if err := p.Push("one", nil, fake, log); err != nil {
		t.Fatalf("first push: %v", err)
	}
	if got := logLine(*logs, "host/main:"); !strings.Contains(got, "host/main: new, now ") {
		t.Fatalf("first push line = %q, want 'new, now '", got)
	}

	log, logs = capture()
	if err := p.Push("one", nil, fake, log); err != nil {
		t.Fatalf("second push: %v", err)
	}
	if got := logLine(*logs, "host/main:"); !strings.Contains(got, "host/main: unchanged, at ") {
		t.Fatalf("second push line = %q, want 'unchanged, at '", got)
	}

	gitenv.CommitFile(t, ".", "c.txt", "c\n")
	was := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "main~1"))
	log, logs = capture()
	if err := p.Push("one", nil, fake, log); err != nil {
		t.Fatalf("third push: %v", err)
	}
	now := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "main"))
	if got := logLine(*logs, "host/main:"); !strings.Contains(got, "host/main: updated, now "+shortSHA(now)+" (was "+shortSHA(was)+")") {
		t.Fatalf("third push line = %q, want 'updated, now %s (was %s)'", got, shortSHA(now), shortSHA(was))
	}

	gitenv.RunGit(t, ".", "commit", "--amend", "-m", "amended")
	log, logs = capture()
	if err := p.Push("one", nil, fake, log); err != nil {
		t.Fatalf("fourth push: %v", err)
	}
	if got := logLine(*logs, "host/main:"); !strings.Contains(got, "host/main: rewritten since the last push, now ") || !strings.Contains(got, " (was "+shortSHA(now)+")") {
		t.Fatalf("fourth push line = %q, want 'rewritten since the last push' (was %s)", got, shortSHA(now))
	}
}

func TestPushOtherBranchKeepsBase(t *testing.T) {
	p, fake, _ := fetchProject(t)
	gitenv.RunGit(t, ".", "checkout", "-b", "feature")
	gitenv.CommitFile(t, ".", "f.txt", "f\n")
	gitenv.RunGit(t, ".", "checkout", "main")
	stBefore, err := p.load("one")
	if err != nil {
		t.Fatalf("load: %v", err)
	}

	log, logs := capture()
	if err := p.Push("one", []string{"feature"}, fake, log); err != nil {
		t.Fatalf("Push: %v", err)
	}

	st, err := p.load("one")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if st.Base != stBefore.Base {
		t.Fatalf("Base moved from %q to %q pushing another branch", stBefore.Base, st.Base)
	}
	if logLine(*logs, "The base of sandbox") != "" {
		t.Fatalf("pushing another branch must not print a base line, got %v", *logs)
	}
	if st.Pushed["feature"] == "" {
		t.Fatalf("Pushed should record the feature tip, got %v", st.Pushed)
	}
}

func TestPushDefaultNeedsBaseBranch(t *testing.T) {
	t.Run("commit id", func(t *testing.T) {
		p, fake, _ := fetchProject(t)
		sha := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "HEAD"))
		if err := p.Create(CreateOptions{Name: "two", From: sha}, fake, noopLogger); err != nil {
			t.Fatalf("Create two: %v", err)
		}
		st, err := p.load("two")
		if err != nil {
			t.Fatalf("load: %v", err)
		}

		log, _ := capture()
		pushErr := p.Push("two", nil, fake, log)
		if pushErr == nil || !strings.Contains(pushErr.Error(), "has no base branch") {
			t.Fatalf("expected the no-base-branch error, got: %v", pushErr)
		}
		log, _ = capture()
		if err := p.Push("two", []string{"main"}, fake, log); err != nil {
			t.Fatalf("named push: %v", err)
		}
		after, err := p.load("two")
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		if after.Base != st.Base {
			t.Fatalf("Base moved from %q to %q pushing main explicitly", st.Base, after.Base)
		}
	})

	t.Run("branch name", func(t *testing.T) {
		p, fake, _ := fetchProject(t)
		if err := p.Create(CreateOptions{Name: "two", From: "main"}, fake, noopLogger); err != nil {
			t.Fatalf("Create two: %v", err)
		}
		log, _ := capture()
		if err := p.Push("two", nil, fake, log); err != nil {
			t.Fatalf("default push: %v", err)
		}
	})

	t.Run("refs/heads/main", func(t *testing.T) {
		p, fake, _ := fetchProject(t)
		if err := p.Create(CreateOptions{Name: "two", From: "refs/heads/main"}, fake, noopLogger); err != nil {
			t.Fatalf("Create two: %v", err)
		}
		log, _ := capture()
		if err := p.Push("two", nil, fake, log); err != nil {
			t.Fatalf("default push: %v", err)
		}
	})

	t.Run("tag", func(t *testing.T) {
		p, fake, _ := fetchProject(t)
		gitenv.RunGit(t, ".", "tag", "v1")
		if err := p.Create(CreateOptions{Name: "two", From: "v1"}, fake, noopLogger); err != nil {
			t.Fatalf("Create two: %v", err)
		}
		st, err := p.load("two")
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		if st.BaseBranch != "" {
			t.Fatalf("BaseBranch = %q, want empty for a tag", st.BaseBranch)
		}
		log, _ := capture()
		pushErr := p.Push("two", nil, fake, log)
		if pushErr == nil || !strings.Contains(pushErr.Error(), "has no base branch") {
			t.Fatalf("expected the no-base-branch error, got: %v", pushErr)
		}
	})
}

func TestPushUnknownBranch(t *testing.T) {
	p, fake, tree := fetchProject(t)
	stBefore, err := p.load("one")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	callsBefore := len(fake.Project(tree).Calls)

	log, _ := capture()
	err = p.Push("one", []string{"nope"}, fake, log)
	if err == nil || !strings.Contains(err.Error(), "no branch named") {
		t.Fatalf("expected the unknown-branch error, got: %v", err)
	}
	err = p.Push("one", []string{"main@{1}"}, fake, log)
	if err == nil || !strings.Contains(err.Error(), "no branch named") {
		t.Fatalf("expected the unknown-branch error for reflog syntax, got: %v", err)
	}

	if calls := len(fake.Project(tree).Calls); calls != callsBefore {
		t.Fatalf("push recorded calls on the project fake: %v", fake.Project(tree).Ops()[callsBefore:])
	}
	st, err := p.load("one")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if st.Base != stBefore.Base || st.BaseBranch != stBefore.BaseBranch || len(st.Pushed) != len(stBefore.Pushed) {
		t.Fatalf("state changed: was %+v, now %+v", stBefore, st)
	}
}

func TestPushRequiresReadyWorkshop(t *testing.T) {
	p, fake, tree := fetchProject(t)
	agentCommit(t, tree, "a.txt", "a\n", "a")
	fake.Project(tree).State = "Stopped"

	log, _ := capture()
	err := p.Push("one", nil, fake, log)
	if err == nil || !strings.Contains(err.Error(), "is Stopped") || !strings.Contains(err.Error(), "workshop start --project") {
		t.Fatalf("expected the not-ready error, got: %v", err)
	}
	for _, op := range fake.Project(tree).Ops() {
		if op == "start" {
			t.Fatalf("push must not start the workshop, ops = %v", fake.Project(tree).Ops())
		}
	}
}

func TestPushMissingTree(t *testing.T) {
	p, fake, tree := fetchProject(t)
	if err := os.RemoveAll(tree); err != nil {
		t.Fatal(err)
	}
	err := p.Push("one", nil, fake, noopLogger)
	if err == nil || !strings.Contains(err.Error(), "has no directory") {
		t.Fatalf("expected the missing-directory error, got: %v", err)
	}
}

func TestPushFailureInSandboxRecordsNothing(t *testing.T) {
	p, fake, tree := fetchProject(t)
	// A ref under refs/remotes/host/main/ blocks writing refs/remotes/host/main.
	agent(t, tree, "update-ref", "refs/remotes/host/main/x", "HEAD")
	stBefore, err := p.load("one")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	gitenv.CommitFile(t, ".", "c.txt", "c\n")

	log, _ := capture()
	pushErr := p.Push("one", nil, fake, log)
	if pushErr == nil || !strings.Contains(pushErr.Error(), `could not deliver branches to sandbox "one"`) {
		t.Fatalf("expected the delivery failure, got: %v", pushErr)
	}
	st, err := p.load("one")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if st.Base != stBefore.Base || len(st.Pushed) != len(stBefore.Pushed) {
		t.Fatalf("state changed: was %+v, now %+v", stBefore, st)
	}
	assertTmpEmpty(t, p)
}

func TestDeleteAcceptsPushedTips(t *testing.T) {
	p, fake, tree := fetchProject(t)
	gitenv.RunGit(t, ".", "checkout", "-b", "feature")
	gitenv.CommitFile(t, ".", "f.txt", "f\n")
	gitenv.RunGit(t, ".", "checkout", "main")

	log, _ := capture()
	if err := p.Push("one", []string{"feature"}, fake, log); err != nil {
		t.Fatalf("Push: %v", err)
	}
	agent(t, tree, "branch", "feature", "host/feature")

	log, _ = capture()
	if err := p.Delete("one", false, fake, log); err != nil {
		t.Fatalf("Delete should accept a branch at a pushed tip: %v", err)
	}
}
