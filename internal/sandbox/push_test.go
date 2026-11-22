package sandbox

import (
	"fmt"
	"os"
	"path/filepath"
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

func TestPushDeliversBaseRefAndMovesBase(t *testing.T) {
	p, fake, tree := fetchProject(t)
	before, err := p.load("one")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	gitenv.CommitFile(t, ".", "c.txt", "c\n")

	hostBefore := hostRefs(t)
	localBefore := sandboxLocal(t, tree)
	log, logs := capture()
	if err := p.Push("one", nil, PushOptions{}, fake, log); err != nil {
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
	if err := p.Push("one", nil, PushOptions{}, fake, log); err != nil {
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
		if err := p.Push("one", nil, PushOptions{}, fake, log); err != nil {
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
		if err := p.Push("one", nil, PushOptions{}, fake, log); err != nil {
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
	if err := p.Push("one", []string{"old"}, PushOptions{}, fake, log); err != nil {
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
	if err := p.Push("one", nil, PushOptions{}, fake, log); err != nil {
		t.Fatalf("first push: %v", err)
	}
	if got := logLine(*logs, "host/main:"); !strings.Contains(got, "host/main: new, now ") {
		t.Fatalf("first push line = %q, want 'new, now '", got)
	}

	log, logs = capture()
	if err := p.Push("one", nil, PushOptions{}, fake, log); err != nil {
		t.Fatalf("second push: %v", err)
	}
	if got := logLine(*logs, "host/main:"); !strings.Contains(got, "host/main: unchanged, at ") {
		t.Fatalf("second push line = %q, want 'unchanged, at '", got)
	}

	gitenv.CommitFile(t, ".", "c.txt", "c\n")
	was := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "main~1"))
	log, logs = capture()
	if err := p.Push("one", nil, PushOptions{}, fake, log); err != nil {
		t.Fatalf("third push: %v", err)
	}
	now := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "main"))
	if got := logLine(*logs, "host/main:"); !strings.Contains(got, "host/main: updated, now "+shortSHA(now)+" (was "+shortSHA(was)+")") {
		t.Fatalf("third push line = %q, want 'updated, now %s (was %s)'", got, shortSHA(now), shortSHA(was))
	}

	gitenv.RunGit(t, ".", "commit", "--amend", "-m", "amended")
	log, logs = capture()
	if err := p.Push("one", nil, PushOptions{}, fake, log); err != nil {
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
	if err := p.Push("one", []string{"feature"}, PushOptions{}, fake, log); err != nil {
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

func TestPushDefaultNeedsBaseRef(t *testing.T) {
	t.Run("commit id", func(t *testing.T) {
		p, fake, _ := fetchProject(t)
		sha := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "HEAD"))
		if _, err := p.Create(CreateOptions{Name: "two", From: sha}, fake, noopLogger); err != nil {
			t.Fatalf("Create two: %v", err)
		}
		st, err := p.load("two")
		if err != nil {
			t.Fatalf("load: %v", err)
		}

		log, _ := capture()
		pushErr := p.Push("two", nil, PushOptions{}, fake, log)
		if pushErr == nil || !strings.Contains(pushErr.Error(), "has no base ref") {
			t.Fatalf("expected the no-base-ref error, got: %v", pushErr)
		}
		log, _ = capture()
		if err := p.Push("two", []string{"main"}, PushOptions{}, fake, log); err != nil {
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
		if _, err := p.Create(CreateOptions{Name: "two", From: "main"}, fake, noopLogger); err != nil {
			t.Fatalf("Create two: %v", err)
		}
		log, _ := capture()
		if err := p.Push("two", nil, PushOptions{}, fake, log); err != nil {
			t.Fatalf("default push: %v", err)
		}
	})

	t.Run("refs/heads/main", func(t *testing.T) {
		p, fake, _ := fetchProject(t)
		if _, err := p.Create(CreateOptions{Name: "two", From: "refs/heads/main"}, fake, noopLogger); err != nil {
			t.Fatalf("Create two: %v", err)
		}
		log, _ := capture()
		if err := p.Push("two", nil, PushOptions{}, fake, log); err != nil {
			t.Fatalf("default push: %v", err)
		}
	})

	t.Run("tag", func(t *testing.T) {
		p, fake, _ := fetchProject(t)
		gitenv.RunGit(t, ".", "tag", "v1")
		if _, err := p.Create(CreateOptions{Name: "two", From: "v1"}, fake, noopLogger); err != nil {
			t.Fatalf("Create two: %v", err)
		}
		st, err := p.load("two")
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		if st.BaseRef != "" {
			t.Fatalf("BaseRef = %q, want empty for a tag", st.BaseRef)
		}
		log, _ := capture()
		pushErr := p.Push("two", nil, PushOptions{}, fake, log)
		if pushErr == nil || !strings.Contains(pushErr.Error(), "has no base ref") {
			t.Fatalf("expected the no-base-ref error, got: %v", pushErr)
		}
	})
}

func TestPushUnknownRef(t *testing.T) {
	p, fake, tree := fetchProject(t)
	stBefore, err := p.load("one")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	callsBefore := len(fake.Project(tree).Calls)

	for _, tc := range []struct{ ref, named string }{
		{"nosuch", "nosuch"},
		{"main@{1}", "main@{1}"},
		{"refs/heads/nosuch", "nosuch"},
		{"refs/tags/v1", "refs/tags/v1"},
	} {
		log, _ := capture()
		err := p.Push("one", []string{tc.ref}, PushOptions{}, fake, log)
		want := fmt.Sprintf("no branch or remote-tracking ref named %q in %s", tc.named, p.Repo)
		if err == nil || err.Error() != want {
			t.Fatalf("Push(%q) error = %v, want %q", tc.ref, err, want)
		}
	}

	if calls := len(fake.Project(tree).Calls); calls != callsBefore {
		t.Fatalf("push recorded calls on the project fake: %v", fake.Project(tree).Ops()[callsBefore:])
	}
	st, err := p.load("one")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if st.Base != stBefore.Base || st.BaseRef != stBefore.BaseRef || len(st.Pushed) != len(stBefore.Pushed) {
		t.Fatalf("state changed: was %+v, now %+v", stBefore, st)
	}
}

func TestPushRequiresReadyWorkshop(t *testing.T) {
	p, fake, tree := fetchProject(t)
	agentCommit(t, tree, "a.txt", "a\n", "a")
	fake.Project(tree).State = "Stopped"

	log, _ := capture()
	err := p.Push("one", nil, PushOptions{}, fake, log)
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
	err := p.Push("one", nil, PushOptions{}, fake, noopLogger)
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
	pushErr := p.Push("one", nil, PushOptions{}, fake, log)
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
	if err := p.Push("one", []string{"feature"}, PushOptions{}, fake, log); err != nil {
		t.Fatalf("Push: %v", err)
	}
	agent(t, tree, "branch", "feature", "host/feature")

	log, _ = capture()
	if err := p.Delete("one", false, fake, log); err != nil {
		t.Fatalf("Delete should accept a branch at a pushed tip: %v", err)
	}
}

// addOrigin creates a bare sibling repository, adds it as origin, pushes main
// to it, and fetches it back so origin/main exists without changing main.
func addOrigin(t *testing.T) {
	t.Helper()
	bare := filepath.Join(t.TempDir(), "origin.git")
	gitenv.RunGit(t, ".", "init", "--quiet", "--bare", "-b", "main", bare)
	gitenv.RunGit(t, ".", "remote", "add", "origin", bare)
	gitenv.RunGit(t, ".", "push", "--quiet", "-u", "origin", "main")
	gitenv.RunGit(t, ".", "fetch", "--quiet", "origin")
}

// advanceOrigin commits file with content in a scratch clone of origin and
// pushes it back, then updates origin/main in the current repository. The
// local main stays where it was.
func advanceOrigin(t *testing.T, file, content, msg string) {
	t.Helper()
	url := strings.TrimSpace(gitenv.RunGit(t, ".", "remote", "get-url", "origin"))
	clone := filepath.Join(t.TempDir(), "advance")
	gitenv.RunGit(t, ".", "clone", "--quiet", url, clone)
	gitenv.RunGit(t, clone, "config", "user.email", "dev@example.com")
	gitenv.RunGit(t, clone, "config", "user.name", "Dev")
	if err := os.WriteFile(filepath.Join(clone, file), []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", file, err)
	}
	gitenv.RunGit(t, clone, "add", "--", file)
	gitenv.RunGit(t, clone, "commit", "-m", msg)
	gitenv.RunGit(t, clone, "push", "--quiet", "origin", "main")
	gitenv.RunGit(t, ".", "fetch", "--quiet", "origin")
}

func TestPushDefaultPushesRemoteBaseRef(t *testing.T) {
	p, fake := newProject(t, true)
	gitenv.CommitFile(t, ".", "README.md", "hi\n")
	addOrigin(t)
	advanceOrigin(t, "remote.txt", "remote\n", "remote work")

	if _, err := p.Create(CreateOptions{Name: "one", From: "origin/main"}, fake, noopLogger); err != nil {
		t.Fatalf("Create: %v", err)
	}
	st, err := p.load("one")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	remoteTip := func() string {
		return strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "origin/main"))
	}
	if st.BaseRef != "origin/main" || st.Base != remoteTip() {
		t.Fatalf("create state: BaseRef = %q, Base = %q, want origin/main at %q", st.BaseRef, st.Base, remoteTip())
	}

	advanceOrigin(t, "later.txt", "later\n", "later work")
	want := remoteTip()
	hostBefore := hostRefs(t)
	log, logs := capture()
	if err := p.Push("one", nil, PushOptions{}, fake, log); err != nil {
		t.Fatalf("Push: %v", err)
	}

	tree := p.TreeDir("one")
	if got := strings.TrimSpace(gitenv.RunGit(t, tree, "rev-parse", "refs/remotes/host/origin/main")); got != want {
		t.Fatalf("clone refs/remotes/host/origin/main = %q, want %q", got, want)
	}
	if after := hostRefs(t); after != hostBefore {
		t.Fatalf("host state changed:\nbefore: %q\nafter:  %q", hostBefore, after)
	}
	after, err := p.load("one")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if after.Base != want || after.Pushed["origin/main"] != want {
		t.Fatalf("state after push: Base = %q, Pushed = %v, want both %q", after.Base, after.Pushed, want)
	}
	if got := logLine(*logs, "host/origin/main:"); !strings.Contains(got, "host/origin/main: new, now "+shortSHA(want)) {
		t.Fatalf("ref line = %q, want 'new, now %s'", got, shortSHA(want))
	}
	baseLine := logLine(*logs, "The base of sandbox one moved")
	if !strings.Contains(baseLine, "to "+shortSHA(want)) || !strings.Contains(baseLine, "host/origin/main") {
		t.Fatalf("base line = %q, want it to name the new base and host/origin/main", baseLine)
	}
	assertTmpEmpty(t, p)
}

func TestPushAcceptsRemoteTrackingArg(t *testing.T) {
	p, fake, tree := fetchProject(t)
	addOrigin(t)
	advanceOrigin(t, "remote.txt", "remote\n", "remote work")

	want := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "origin/main"))
	stBefore, err := p.load("one")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	for _, refs := range [][]string{
		{"origin/main"},
		{"refs/remotes/origin/main"},
		{"origin/main", "refs/remotes/origin/main"},
	} {
		log, logs := capture()
		if err := p.Push("one", refs, PushOptions{}, fake, log); err != nil {
			t.Fatalf("Push(%v): %v", refs, err)
		}
		if got := strings.TrimSpace(gitenv.RunGit(t, tree, "rev-parse", "refs/remotes/host/origin/main")); got != want {
			t.Fatalf("Push(%v): clone ref = %q, want %q", refs, got, want)
		}
		n := 0
		for _, l := range *logs {
			if strings.Contains(l, "host/origin/main:") {
				n++
			}
		}
		if n != 1 {
			t.Fatalf("Push(%v) reported host/origin/main %d times: %v", refs, n, *logs)
		}
		st, err := p.load("one")
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		if st.Base != stBefore.Base {
			t.Fatalf("Push(%v) moved the base from %q to %q", refs, stBefore.Base, st.Base)
		}
		if st.Pushed["origin/main"] != want {
			t.Fatalf("Pushed = %v, want origin/main at %q", st.Pushed, want)
		}
	}
	if got := strings.TrimSpace(gitenv.RunGit(t, tree, "for-each-ref", "--format=%(refname)", "refs/remotes/host/")); got != "refs/remotes/host/origin/main" {
		t.Fatalf("refs/remotes/host/ = %q, want only host/origin/main", got)
	}
}

func TestPushRemoteHEADHasNoSpecialMeaning(t *testing.T) {
	p, fake, tree := fetchProject(t)
	addOrigin(t)
	gitenv.RunGit(t, ".", "remote", "set-head", "origin", "-a")
	want := strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "origin/main"))
	stBefore, err := p.load("one")
	if err != nil {
		t.Fatalf("load: %v", err)
	}

	log, logs := capture()
	if err := p.Push("one", []string{"origin/HEAD"}, PushOptions{}, fake, log); err != nil {
		t.Fatalf("Push origin/HEAD: %v", err)
	}
	if got := strings.TrimSpace(gitenv.RunGit(t, tree, "rev-parse", "refs/remotes/host/origin/HEAD")); got != want {
		t.Fatalf("clone refs/remotes/host/origin/HEAD = %q, want %q", got, want)
	}
	if got := logLine(*logs, "host/origin/HEAD:"); !strings.Contains(got, "host/origin/HEAD: new, now "+shortSHA(want)) {
		t.Fatalf("ref line = %q, want 'new, now %s'", got, shortSHA(want))
	}
	st, err := p.load("one")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if st.Base != stBefore.Base || st.Pushed["origin/HEAD"] != want {
		t.Fatalf("state after push: Base = %q, Pushed = %v", st.Base, st.Pushed)
	}
}

func TestPushWarnsWhenBehindUpstream(t *testing.T) {
	p, fake := newProject(t, true)
	gitenv.CommitFile(t, ".", "README.md", "hi\n")
	addOrigin(t)
	if _, err := p.Create(CreateOptions{Name: "one"}, fake, noopLogger); err != nil {
		t.Fatalf("Create: %v", err)
	}
	tree := p.TreeDir("one")

	advanceOrigin(t, "one.txt", "1\n", "one")
	hostBefore := hostRefs(t)
	log, logs := capture()
	if err := p.Push("one", []string{"main"}, PushOptions{}, fake, log); err != nil {
		t.Fatalf("Push: %v", err)
	}
	warning := logLine(*logs, "warning:")
	if !strings.Contains(warning, "main is 1 commit behind origin/main") || !strings.Contains(warning, "push origin/main instead") {
		t.Fatalf("warning = %q, want singular commit and the origin/main hint", warning)
	}
	if after := hostRefs(t); after != hostBefore {
		t.Fatalf("host state changed:\nbefore: %q\nafter:  %q", hostBefore, after)
	}
	if got := strings.TrimSpace(gitenv.RunGit(t, tree, "rev-parse", "refs/remotes/host/main")); got != strings.TrimSpace(gitenv.RunGit(t, ".", "rev-parse", "main")) {
		t.Fatalf("push should proceed and deliver host/main, got %q", got)
	}

	advanceOrigin(t, "two.txt", "2\n", "two")
	advanceOrigin(t, "three.txt", "3\n", "three")
	log, logs = capture()
	if err := p.Push("one", []string{"main"}, PushOptions{}, fake, log); err != nil {
		t.Fatalf("Push: %v", err)
	}
	if warning := logLine(*logs, "warning:"); !strings.Contains(warning, "main is 3 commits behind origin/main") {
		t.Fatalf("warning = %q, want 3 commits behind", warning)
	}

	gitenv.RunGit(t, ".", "checkout", "-b", "solo")
	hostBefore = hostRefs(t)
	log, logs = capture()
	if err := p.Push("one", []string{"solo"}, PushOptions{}, fake, log); err != nil {
		t.Fatalf("Push solo: %v", err)
	}
	if warning := logLine(*logs, "warning:"); warning != "" {
		t.Fatalf("a branch without an upstream must not warn, got %q", warning)
	}
	if after := hostRefs(t); after != hostBefore {
		t.Fatalf("host state changed pushing an upstream-less branch:\nbefore: %q\nafter:  %q", hostBefore, after)
	}

	gitenv.RunGit(t, ".", "checkout", "main")
	hostBefore = hostRefs(t)
	log, logs = capture()
	if err := p.Push("one", []string{"origin/main"}, PushOptions{}, fake, log); err != nil {
		t.Fatalf("Push origin/main: %v", err)
	}
	if warning := logLine(*logs, "warning:"); warning != "" {
		t.Fatalf("pushing a remote-tracking ref must not warn, got %q", warning)
	}
	if after := hostRefs(t); after != hostBefore {
		t.Fatalf("host state changed pushing origin/main:\nbefore: %q\nafter:  %q", hostBefore, after)
	}
}
