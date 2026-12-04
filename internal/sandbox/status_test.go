package sandbox

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/bjornt/my-workshop/internal/testsupport/gitenv"
	"github.com/bjornt/my-workshop/internal/testsupport/gpgenv"
)

func TestStatusCleanSandbox(t *testing.T) {
	p, fake, _ := fetchProject(t)
	st, err := p.load("one")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	before := hostRefs(t)
	statePath := filepath.Join(p.Dir, "sandboxes", "one", "state.json")
	stateBefore, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatalf("read state: %v", err)
	}

	r, err := p.Status("one", fake)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if r.Name != "one" || !r.Active {
		t.Fatalf("Name/Active = %q/%v, want one/true", r.Name, r.Active)
	}
	if r.Workshop != "Ready" {
		t.Fatalf("Workshop = %q, want Ready", r.Workshop)
	}
	if r.Hostname != "dev.box.wp" {
		t.Fatalf("Hostname = %q, want dev.box.wp", r.Hostname)
	}
	if r.DefinitionChange != "" {
		t.Fatalf("DefinitionChange = %q, want empty", r.DefinitionChange)
	}
	if r.LastFetch != nil {
		t.Fatalf("LastFetch = %+v, want nil", r.LastFetch)
	}
	if r.Git == nil {
		t.Fatal("Git should be reported for a Ready workshop")
	}
	if r.Git.HeadBranch != "sandbox/one" {
		t.Fatalf("HeadBranch = %q, want sandbox/one", r.Git.HeadBranch)
	}
	if r.Git.HeadCommit != st.Base {
		t.Fatalf("HeadCommit = %q, want base %q", r.Git.HeadCommit, st.Base)
	}
	if len(r.Git.Changes) != 0 {
		t.Fatalf("Changes = %v, want none", r.Git.Changes)
	}
	want := []BranchStatus{{Name: "sandbox/one", Tip: st.Base, ContainsBase: true, Unfetched: 0}}
	if !reflect.DeepEqual(r.Git.Branches, want) {
		t.Fatalf("Branches = %+v, want %+v", r.Git.Branches, want)
	}
	if after := hostRefs(t); after != before {
		t.Fatalf("host state changed:\nbefore: %q\nafter:  %q", before, after)
	}
	stateAfter, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatalf("read state: %v", err)
	}
	if string(stateAfter) != string(stateBefore) {
		t.Fatalf("state.json changed:\nbefore: %q\nafter:  %q", stateBefore, stateAfter)
	}
}

func TestStatusReportsWorkingTreeChanges(t *testing.T) {
	p, fake, tree := fetchProject(t)
	f, err := os.OpenFile(filepath.Join(tree, "README.md"), os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("more\n"); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tree, "notes.md"), []byte("n\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	r, err := p.Status("one", fake)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if r.Git == nil {
		t.Fatal("Git should be reported for a Ready workshop")
	}
	for _, want := range []string{" M README.md", "?? notes.md"} {
		if !slices.Contains(r.Git.Changes, want) {
			t.Fatalf("Changes should contain %q, got %v", want, r.Git.Changes)
		}
	}
}

func TestStatusCountsUnfetchedCommits(t *testing.T) {
	p, fake, tree := fetchProject(t)
	st, err := p.load("one")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	agentCommit(t, tree, "a.txt", "a\n", "a")
	agentCommit(t, tree, "b.txt", "b\n", "b")
	agent(t, tree, "checkout", "-b", "spike", st.Base)
	agentCommit(t, tree, "s.txt", "s\n", "s")
	agent(t, tree, "checkout", "sandbox/one")

	r, err := p.Status("one", fake)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	got := map[string]BranchStatus{}
	for _, b := range r.Git.Branches {
		got[b.Name] = b
	}
	if b := got["sandbox/one"]; !b.ContainsBase || b.Unfetched != 2 {
		t.Fatalf("sandbox/one = %+v, want ContainsBase with Unfetched 2", b)
	}
	if b := got["spike"]; !b.ContainsBase || b.Unfetched != 1 {
		t.Fatalf("spike = %+v, want ContainsBase with Unfetched 1", b)
	}

	if err := p.Fetch("one", fake, noopLogger); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	r, err = p.Status("one", fake)
	if err != nil {
		t.Fatalf("Status after fetch: %v", err)
	}
	for _, b := range r.Git.Branches {
		if b.Unfetched != 0 {
			t.Fatalf("%s Unfetched = %d, want 0 after fetch", b.Name, b.Unfetched)
		}
	}
	if r.LastFetch == nil || r.LastFetch.Error != "" {
		t.Fatalf("LastFetch should record the success, got %+v", r.LastFetch)
	}

	agentCommit(t, tree, "c.txt", "c\n", "c")
	r, err = p.Status("one", fake)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	for _, b := range r.Git.Branches {
		if b.Name == "sandbox/one" && b.Unfetched != 1 {
			t.Fatalf("sandbox/one Unfetched = %d, want 1", b.Unfetched)
		}
	}
}

func TestStatusAfterPush(t *testing.T) {
	p, fake, tree := fetchProject(t)
	st, err := p.load("one")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	agent(t, tree, "branch", "old", st.Base)
	agent(t, tree, "checkout", "old")
	agentCommit(t, tree, "o.txt", "o\n", "old work")
	agent(t, tree, "checkout", "sandbox/one")

	log, _ := capture()
	gitenv.CommitFile(t, ".", "host.txt", "host\n")
	if err := p.Push("one", nil, PushOptions{}, fake, log); err != nil {
		t.Fatalf("Push: %v", err)
	}
	agent(t, tree, "merge", "--ff-only", "host/main")

	r, err := p.Status("one", fake)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if !r.BaseFromPush {
		t.Fatal("BaseFromPush should be true after pushing the base ref")
	}
	got := map[string]BranchStatus{}
	for _, b := range r.Git.Branches {
		got[b.Name] = b
	}
	if b := got["sandbox/one"]; !b.ContainsBase || b.Unfetched != 0 {
		t.Fatalf("sandbox/one = %+v, want ContainsBase with Unfetched 0", b)
	}
	if b := got["old"]; b.ContainsBase {
		t.Fatalf("old = %+v, want !ContainsBase", b)
	}
}

func TestStatusReportsFailedHistoryCheck(t *testing.T) {
	p, fake, tree := fetchProject(t)
	agent(t, tree, "reset", "--hard", "HEAD~1")
	agentCommit(t, tree, "x.txt", "x\n", "x")

	log, _ := capture()
	if err := p.Fetch("one", fake, log); err == nil {
		t.Fatal("Fetch should fail")
	}
	r, err := p.Status("one", fake)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if r.LastFetch == nil || !strings.Contains(r.LastFetch.Error, "do not contain its base commit") {
		t.Fatalf("LastFetch should record the rejection, got %+v", r.LastFetch)
	}
	for _, b := range r.Git.Branches {
		if b.Name == "sandbox/one" && b.ContainsBase {
			t.Fatalf("sandbox/one = %+v, want !ContainsBase", b)
		}
	}
}

func TestStatusDetectsChangedDefinition(t *testing.T) {
	t.Run("content", func(t *testing.T) {
		p, fake, tree := fetchProject(t)
		f, err := os.OpenFile(filepath.Join(tree, "workshop.yaml"), os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString("# changed\n"); err != nil {
			f.Close()
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}

		r, err := p.Status("one", fake)
		if err != nil {
			t.Fatalf("Status: %v", err)
		}
		if !strings.Contains(r.DefinitionChange, "differs from the trusted copy") {
			t.Fatalf("DefinitionChange = %q, want the differs reason", r.DefinitionChange)
		}
		assertTrustedDefinition(t, tree, p.trustedDefinition("one"))
	})

	t.Run("symlink", func(t *testing.T) {
		p, fake, tree := fetchProject(t)
		trusted, err := os.ReadFile(p.trustedDefinition("one"))
		if err != nil {
			t.Fatal(err)
		}
		outside := filepath.Join(t.TempDir(), "def.yaml")
		if err := os.WriteFile(outside, trusted, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(tree, "workshop.yaml")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(tree, "workshop.yaml")); err != nil {
			t.Fatal(err)
		}

		r, err := p.Status("one", fake)
		if err != nil {
			t.Fatalf("Status: %v", err)
		}
		if !strings.Contains(r.DefinitionChange, "is a symbolic link") {
			t.Fatalf("DefinitionChange = %q, want the symlink reason", r.DefinitionChange)
		}
		after, err := os.ReadFile(outside)
		if err != nil {
			t.Fatalf("read outside target: %v", err)
		}
		if string(after) != string(trusted) {
			t.Fatal("the symlink target must not be touched")
		}
		assertTrustedDefinition(t, tree, p.trustedDefinition("one"))
	})

	t.Run("extra definition", func(t *testing.T) {
		p, fake, tree := fetchProject(t)
		if err := os.MkdirAll(filepath.Join(tree, ".workshop"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tree, ".workshop", "evil.yaml"), []byte("name: evil\nbase: ubuntu@24.04\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		r, err := p.Status("one", fake)
		if err != nil {
			t.Fatalf("Status: %v", err)
		}
		if !strings.Contains(r.DefinitionChange, ".workshop/evil.yaml") {
			t.Fatalf("DefinitionChange = %q, want the extra file named", r.DefinitionChange)
		}
		if r.Workshop != "Ready" {
			t.Fatalf("Workshop = %q, want Ready: the restore must happen before Workshop commands", r.Workshop)
		}
		if _, err := os.Lstat(filepath.Join(tree, ".workshop", "evil.yaml")); !os.IsNotExist(err) {
			t.Fatalf("evil.yaml should be gone (err = %v)", err)
		}
		assertTrustedDefinition(t, tree, p.trustedDefinition("one"))
	})

	t.Run("fifo", func(t *testing.T) {
		p, fake, tree := fetchProject(t)
		path := filepath.Join(tree, "workshop.yaml")
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := syscall.Mkfifo(path, 0o644); err != nil {
			t.Fatal(err)
		}

		r, err := p.Status("one", fake)
		if err != nil {
			t.Fatalf("Status: %v", err)
		}
		if !strings.Contains(r.DefinitionChange, "is not a regular file") {
			t.Fatalf("DefinitionChange = %q, want the not-a-regular-file reason", r.DefinitionChange)
		}
		assertTrustedDefinition(t, tree, p.trustedDefinition("one"))
	})

	t.Run("missing", func(t *testing.T) {
		p, fake, tree := fetchProject(t)
		if err := os.Remove(filepath.Join(tree, "workshop.yaml")); err != nil {
			t.Fatal(err)
		}

		r, err := p.Status("one", fake)
		if err != nil {
			t.Fatalf("Status: %v", err)
		}
		if !strings.Contains(r.DefinitionChange, "is missing") {
			t.Fatalf("DefinitionChange = %q, want the missing reason", r.DefinitionChange)
		}
		assertTrustedDefinition(t, tree, p.trustedDefinition("one"))
	})
}

// assertTrustedDefinition verifies that tree's workshop.yaml is a regular
// file with the trusted copy's bytes.
func assertTrustedDefinition(t *testing.T, tree, trusted string) {
	t.Helper()
	fi, err := os.Lstat(filepath.Join(tree, "workshop.yaml"))
	if err != nil {
		t.Fatalf("lstat restored definition: %v", err)
	}
	if !fi.Mode().IsRegular() {
		t.Fatalf("restored definition is not a regular file: %v", fi.Mode())
	}
	got, err := os.ReadFile(filepath.Join(tree, "workshop.yaml"))
	if err != nil {
		t.Fatalf("read restored definition: %v", err)
	}
	want, err := os.ReadFile(trusted)
	if err != nil {
		t.Fatalf("read trusted definition: %v", err)
	}
	if string(got) != string(want) {
		t.Fatalf("restored definition = %q, want the trusted bytes %q", got, want)
	}
}

func TestStatusStoppedWorkshop(t *testing.T) {
	p, fake, tree := fetchProject(t)
	agentCommit(t, tree, "a.txt", "a\n", "a")
	fake.Project(tree).State = "Stopped"
	n := len(fake.Project(tree).Calls)

	r, err := p.Status("one", fake)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if r.Workshop != "Stopped" {
		t.Fatalf("Workshop = %q, want Stopped", r.Workshop)
	}
	if r.Git != nil {
		t.Fatalf("Git = %+v, want nil", r.Git)
	}
	if r.GitError != "" {
		t.Fatalf("GitError = %q, want empty", r.GitError)
	}
	for _, op := range fake.Project(tree).Ops()[n:] {
		if op == "exec" || op == "start" || op == "info" {
			t.Fatalf("status must not %s a stopped workshop, ops = %v", op, fake.Project(tree).Ops())
		}
	}
}

func TestStatusMissingDirectory(t *testing.T) {
	p, fake, tree := fetchProject(t)
	if err := os.RemoveAll(tree); err != nil {
		t.Fatal(err)
	}
	n := len(fake.Project(tree).Calls)

	r, err := p.Status("one", fake)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if r.Workshop != "Missing" {
		t.Fatalf("Workshop = %q, want Missing", r.Workshop)
	}
	if r.Git != nil {
		t.Fatalf("Git = %+v, want nil", r.Git)
	}
	if got := len(fake.Project(tree).Calls); got != n {
		t.Fatalf("the project fake recorded %d calls, want %d", got, n)
	}
}

func TestStatusNameResolution(t *testing.T) {
	p, fake, _ := fetchProject(t)
	_, err := p.Status("nope", fake)
	if err == nil || !strings.Contains(err.Error(), `no sandbox named "nope"`) {
		t.Fatalf("expected the unknown-name error, got: %v", err)
	}
	if err := p.setActive(""); err != nil {
		t.Fatalf("setActive: %v", err)
	}
	_, err = p.Status("", fake)
	want := `no sandbox for branch "main"; launch one with 'my-workshop launch' or name one: one`
	if err == nil || err.Error() != want {
		t.Fatalf("error = %v, want %q", err, want)
	}
	r, err := p.Status("one", fake)
	if err != nil {
		t.Fatalf("Status one: %v", err)
	}
	if r.Active {
		t.Fatal("one should not be active after clearing the pointer")
	}
}

func TestParseStatusOutput(t *testing.T) {
	const a = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const b = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

	t.Run("valid output", func(t *testing.T) {
		out := "head " + b + " refs/heads/sandbox/one\n" +
			"branch " + b + " yes 3 refs/heads/sandbox/one\n" +
			"branch " + a + " no 0 refs/heads/spike\n" +
			"status\n" +
			" M x\n" +
			"?? y\n"
		g, err := parseStatusOutput(out)
		if err != nil {
			t.Fatalf("parseStatusOutput: %v", err)
		}
		if g.HeadBranch != "sandbox/one" || g.HeadCommit != b {
			t.Fatalf("head = %q/%q, want sandbox/one/%s", g.HeadBranch, g.HeadCommit, b)
		}
		want := []BranchStatus{
			{Name: "sandbox/one", Tip: b, ContainsBase: true, Unfetched: 3},
			{Name: "spike", Tip: a, ContainsBase: false, Unfetched: 0},
		}
		if !reflect.DeepEqual(g.Branches, want) {
			t.Fatalf("Branches = %+v, want %+v", g.Branches, want)
		}
		if !reflect.DeepEqual(g.Changes, []string{" M x", "?? y"}) {
			t.Fatalf("Changes = %v, want [ M x ?? y]", g.Changes)
		}
	})

	t.Run("detached head", func(t *testing.T) {
		g, err := parseStatusOutput("head " + a + " -\nstatus\n")
		if err != nil {
			t.Fatalf("parseStatusOutput: %v", err)
		}
		if g.HeadBranch != "" || g.HeadCommit != a {
			t.Fatalf("head = %q/%q, want empty/%s", g.HeadBranch, g.HeadCommit, a)
		}
	})

	t.Run("unborn branch", func(t *testing.T) {
		g, err := parseStatusOutput("head - refs/heads/fresh\nstatus\n")
		if err != nil {
			t.Fatalf("parseStatusOutput: %v", err)
		}
		if g.HeadBranch != "fresh" || g.HeadCommit != "" {
			t.Fatalf("head = %q/%q, want fresh/empty", g.HeadBranch, g.HeadCommit)
		}
		if len(g.Branches) != 0 {
			t.Fatalf("Branches = %v, want none", g.Branches)
		}
	})

	t.Run("no status marker", func(t *testing.T) {
		if _, err := parseStatusOutput("head " + a + " -\n"); err == nil {
			t.Fatal("missing marker should be an error")
		}
	})

	t.Run("bad branch verdict", func(t *testing.T) {
		if _, err := parseStatusOutput("head " + a + " -\nbranch " + b + " maybe 1 refs/heads/x\nstatus\n"); err == nil {
			t.Fatal("a bad verdict should be an error")
		}
	})

	t.Run("huge count", func(t *testing.T) {
		if _, err := parseStatusOutput("head " + a + " -\nbranch " + b + " yes 99999999999 refs/heads/x\nstatus\n"); err == nil {
			t.Fatal("a huge count should be an error")
		}
	})

	t.Run("escape sequences are sanitized", func(t *testing.T) {
		out := "head " + a + " refs/heads/x\x1b[31m\n" +
			"status\n" +
			"?? \x1b[2Jz\n"
		g, err := parseStatusOutput(out)
		if err != nil {
			t.Fatalf("parseStatusOutput: %v", err)
		}
		if strings.ContainsAny(g.HeadBranch, "\x1b") {
			t.Fatalf("HeadBranch = %q, want it sanitized", g.HeadBranch)
		}
		for _, c := range g.Changes {
			if strings.ContainsAny(c, "\x1b") {
				t.Fatalf("change %q contains an escape sequence", c)
			}
		}
	})
}

func TestPorcelainPath(t *testing.T) {
	tests := []struct{ line, want string }{
		{"?? notes.txt", "notes.txt"},
		{" M src/main.go", "src/main.go"},
		{"M  staged.txt", "staged.txt"},
		{"MM both.txt", "both.txt"},
		{" D deleted.go", "deleted.go"},
		{"R  old.txt -> new.txt", "new.txt"},
		{"?? path with spaces.txt", "path with spaces.txt"},
	}
	for _, tc := range tests {
		got := porcelainPath(tc.line)
		if got != tc.want {
			t.Errorf("porcelainPath(%q) = %q, want %q", tc.line, got, tc.want)
		}
	}
}

func TestWorkingTreeDiffHostOnly(t *testing.T) {
	p, fake, tree := fetchProject(t)
	// Make the host dirty but keep the sandbox clean.
	if err := os.WriteFile(filepath.Join(p.Repo, "host-file.txt"), []byte("host\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	r, err := p.Status("one", fake)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if r.WorkingDiff == nil {
		t.Fatal("WorkingDiff should not be nil")
	}
	if len(r.WorkingDiff.HostOnly) != 1 {
		t.Fatalf("HostOnly = %d entries, want 1", len(r.WorkingDiff.HostOnly))
	}
	if !strings.Contains(r.WorkingDiff.HostOnly[0], "host-file.txt") {
		t.Fatalf("HostOnly[0] = %q, want host-file.txt", r.WorkingDiff.HostOnly[0])
	}
	if len(r.WorkingDiff.SandboxOnly) != 0 {
		t.Fatalf("SandboxOnly should be empty, got %d", len(r.WorkingDiff.SandboxOnly))
	}
	if len(r.WorkingDiff.BothDiffer) != 0 {
		t.Fatalf("BothDiffer should be empty, got %d", len(r.WorkingDiff.BothDiffer))
	}
	_ = tree
}

func TestWorkingTreeDiffSandboxOnly(t *testing.T) {
	p, fake, tree := fetchProject(t)
	// Make the sandbox dirty but keep the host clean.
	if err := os.WriteFile(filepath.Join(tree, "sandbox-file.txt"), []byte("sb\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	r, err := p.Status("one", fake)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if r.WorkingDiff == nil {
		t.Fatal("WorkingDiff should not be nil")
	}
	if len(r.WorkingDiff.HostOnly) != 0 {
		t.Fatalf("HostOnly should be empty, got %d", len(r.WorkingDiff.HostOnly))
	}
	if len(r.WorkingDiff.SandboxOnly) != 1 {
		t.Fatalf("SandboxOnly = %d entries, want 1", len(r.WorkingDiff.SandboxOnly))
	}
	if !strings.Contains(r.WorkingDiff.SandboxOnly[0], "sandbox-file.txt") {
		t.Fatalf("SandboxOnly[0] = %q, want sandbox-file.txt", r.WorkingDiff.SandboxOnly[0])
	}
	if len(r.WorkingDiff.BothDiffer) != 0 {
		t.Fatalf("BothDiffer should be empty, got %d", len(r.WorkingDiff.BothDiffer))
	}
}

func TestWorkingTreeDiffBothDiffer(t *testing.T) {
	p, fake, tree := fetchProject(t)
	// Make the same file dirty on both host and sandbox.
	hostPath := filepath.Join(p.Repo, "shared.txt")
	sbPath := filepath.Join(tree, "shared.txt")
	if err := os.WriteFile(hostPath, []byte("host\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sbPath, []byte("sandbox\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	r, err := p.Status("one", fake)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if r.WorkingDiff == nil {
		t.Fatal("WorkingDiff should not be nil")
	}
	if len(r.WorkingDiff.BothDiffer) != 1 {
		t.Fatalf("BothDiffer = %d entries, want 1", len(r.WorkingDiff.BothDiffer))
	}
	if !strings.Contains(r.WorkingDiff.BothDiffer[0].Line, "shared.txt") {
		t.Fatalf("BothDiffer[0].Line = %q, want shared.txt", r.WorkingDiff.BothDiffer[0].Line)
	}
	// Host file was written first, sandbox second — sandbox should be newer.
	if !r.WorkingDiff.BothDiffer[0].AgeKnown {
		t.Fatal("AgeKnown should be true")
	}
	if r.WorkingDiff.BothDiffer[0].HostNewer {
		t.Fatal("sandbox should be newer than host")
	}
}

func TestWorkingTreeDiffClean(t *testing.T) {
	p, fake, _ := fetchProject(t)

	r, err := p.Status("one", fake)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if r.WorkingDiff == nil {
		t.Fatal("WorkingDiff should not be nil for a Ready workshop")
	}
	if len(r.WorkingDiff.HostOnly) != 0 || len(r.WorkingDiff.SandboxOnly) != 0 || len(r.WorkingDiff.BothDiffer) != 0 {
		t.Fatalf("WorkingDiff should be empty for clean trees, got %+v", r.WorkingDiff)
	}
}

func TestStatusEscrowAbsentBeforeFetch(t *testing.T) {
	p, fake, _ := fetchProject(t)

	r, err := p.Status("one", fake)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if r.Escrow != nil || r.EscrowError != "" {
		t.Fatalf("Escrow = %+v, EscrowError = %q; want nil and empty", r.Escrow, r.EscrowError)
	}
}

func TestStatusEscrowCommits(t *testing.T) {
	p, fake, tree := fetchProject(t)
	gitenv.RunGit(t, ".", "config", "user.email", "host@example.com")
	st, err := p.load("one")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	agentCommit(t, tree, "a.txt", "a\n", "first")
	if err := p.Fetch("one", fake, noopLogger); err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	r, err := p.Status("one", fake)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if r.Escrow == nil {
		t.Fatal("Escrow should be reported after a fetch")
	}
	if r.Escrow.Path != p.EscrowDir("one") {
		t.Fatalf("Escrow.Path = %q, want %q", r.Escrow.Path, p.EscrowDir("one"))
	}
	if r.Escrow.Base != st.Base {
		t.Fatalf("Escrow.Base = %q, want %q", r.Escrow.Base, st.Base)
	}
	if len(r.Escrow.Branches) == 0 {
		t.Fatal("Escrow should list the sandbox branch")
	}
	b := r.Escrow.Branches[0]
	if b.Name != "sandbox/one" || b.Count != 1 || b.Integrated {
		t.Fatalf("branch = %+v, want sandbox/one with 1 commit, not integrated", b)
	}
	if len(b.Commits) != 1 {
		t.Fatalf("Commits = %d, want 1", len(b.Commits))
	}
	c := b.Commits[0]
	if c.Subject != "first" || c.Signature != "N" {
		t.Fatalf("commit = %+v, want subject first and signature N", c)
	}
	wantFlags := " [author: Dev <dev@example.com>] [committer: Dev <dev@example.com>]"
	if c.Flags != wantFlags {
		t.Fatalf("Flags = %q, want %q", c.Flags, wantFlags)
	}

	gitenv.RunGit(t, ".", "fetch", p.EscrowDir("one"), "sandbox/one:refs/heads/taken")
	r, err = p.Status("one", fake)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if !r.Escrow.Branches[0].Integrated {
		t.Fatal("the escrow branch should be integrated once the host has a ref to its tip")
	}
}

func TestStatusEscrowSignedCommit(t *testing.T) {
	p, fake, tree := fetchProject(t)
	gpgenv.NewKey(t, ".")
	agent(t, tree, "-c", "user.signingkey=test@example.com", "commit", "-S", "--allow-empty", "-m", "signed")
	if err := p.Fetch("one", fake, noopLogger); err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	r, err := p.Status("one", fake)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if r.Escrow == nil || len(r.Escrow.Branches) == 0 {
		t.Fatal("Escrow should list the sandbox branch")
	}
	for _, c := range r.Escrow.Branches[0].Commits {
		if c.Subject != "signed" {
			continue
		}
		if c.Signature != "G" || c.Signer != "Test User <test@example.com>" {
			t.Fatalf("commit = %+v, want a good signature from the test key", c)
		}
		return
	}
	t.Fatal("the signed commit is missing from the escrow report")
}

func TestStatusEscrowSanitizesSubject(t *testing.T) {
	p, fake, tree := fetchProject(t)
	agent(t, tree, "commit", "--allow-empty", "-m", "evil \x1b]0;pwned\x07 subject")
	if err := p.Fetch("one", fake, noopLogger); err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	r, err := p.Status("one", fake)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if r.Escrow == nil || len(r.Escrow.Branches) == 0 || len(r.Escrow.Branches[0].Commits) == 0 {
		t.Fatal("Escrow should list the agent commit")
	}
	subject := r.Escrow.Branches[0].Commits[0].Subject
	if strings.ContainsAny(subject, "\x1b\x07") {
		t.Fatalf("subject = %q, want control characters replaced", subject)
	}
	if !strings.Contains(subject, "evil") || !strings.Contains(subject, "subject") {
		t.Fatalf("subject = %q, want the text retained", subject)
	}
}

func TestStatusEscrowCapsCommits(t *testing.T) {
	p, fake, tree := fetchProject(t)
	for i := range 21 {
		agent(t, tree, "commit", "--allow-empty", "-m", fmt.Sprintf("c%d", i))
	}
	if err := p.Fetch("one", fake, noopLogger); err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	r, err := p.Status("one", fake)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	b := r.Escrow.Branches[0]
	if b.Count != 21 || len(b.Commits) != 20 {
		t.Fatalf("branch = %+v, want Count 21 and 20 listed commits", b)
	}
	if b.Commits[0].Subject != "c20" {
		t.Fatalf("newest subject = %q, want c20", b.Commits[0].Subject)
	}
}

func TestStatusEscrowWhenStopped(t *testing.T) {
	p, fake, tree := fetchProject(t)
	agentCommit(t, tree, "a.txt", "a\n", "a")
	if err := p.Fetch("one", fake, noopLogger); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	fake.Project(tree).State = "Stopped"

	r, err := p.Status("one", fake)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if r.Workshop != "Stopped" || r.Git != nil {
		t.Fatalf("Workshop/Git = %q/%+v, want Stopped/nil", r.Workshop, r.Git)
	}
	if r.Escrow == nil || len(r.Escrow.Branches) == 0 || len(r.Escrow.Branches[0].Commits) == 0 {
		t.Fatal("the escrow report should be present while the workshop is stopped")
	}
	if got := r.Escrow.Branches[0].Commits[0].Subject; got != "a" {
		t.Fatalf("subject = %q, want a", got)
	}
}

func TestStatusEscrowWhenCloneMissing(t *testing.T) {
	p, fake, tree := fetchProject(t)
	agentCommit(t, tree, "a.txt", "a\n", "a")
	if err := p.Fetch("one", fake, noopLogger); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if err := os.RemoveAll(tree); err != nil {
		t.Fatal(err)
	}

	r, err := p.Status("one", fake)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if r.Workshop != "Missing" {
		t.Fatalf("Workshop = %q, want Missing", r.Workshop)
	}
	if r.Escrow == nil || len(r.Escrow.Branches) == 0 || len(r.Escrow.Branches[0].Commits) == 0 {
		t.Fatal("the escrow report should be present when the clone directory is gone")
	}
}

func TestStatusEscrowMainBranchFirst(t *testing.T) {
	p, fake, tree := fetchProject(t)
	agent(t, tree, "checkout", "-b", "aaa")
	agentCommit(t, tree, "s.txt", "s\n", "s")
	agent(t, tree, "checkout", "sandbox/one")
	if err := p.Fetch("one", fake, noopLogger); err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	r, err := p.Status("one", fake)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if len(r.Escrow.Branches) != 2 {
		t.Fatalf("Branches = %+v, want sandbox/one and aaa", r.Escrow.Branches)
	}
	if r.Escrow.Branches[0].Name != "sandbox/one" || r.Escrow.Branches[1].Name != "aaa" {
		t.Fatalf("branch order = %q, %q; want sandbox/one, aaa", r.Escrow.Branches[0].Name, r.Escrow.Branches[1].Name)
	}
}
