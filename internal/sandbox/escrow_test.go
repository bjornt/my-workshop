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
