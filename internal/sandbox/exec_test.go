package sandbox

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/bjornt/my-workshop/internal/testsupport/fakeworkshop"
	"github.com/bjornt/my-workshop/internal/testsupport/gitenv"
)

// execOut returns the path of the scratch file a tested command writes to.
func execOut(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "out")
}

// streams returns ExecOptions with an empty stdin and fresh stdout and
// stderr buffers, which it also returns for assertions.
func streams() (ExecOptions, *bytes.Buffer, *bytes.Buffer) {
	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	return ExecOptions{Stdin: strings.NewReader(""), Stdout: stdout, Stderr: stderr}, stdout, stderr
}

// fetchedProject returns a pullProject whose sandbox has one agent commit
// already fetched into its escrow.
func fetchedProject(t *testing.T) (*Project, *fakeworkshop.FakeWorkshop, string) {
	t.Helper()
	p, fake, tree := pullProject(t)
	agentCommit(t, tree, "a.txt", "a\n", "a")
	if err := p.Fetch("one", fake, noopLogger); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	return p, fake, tree
}

const staleEscrowMessage = `the escrow of sandbox "one" is out of date: the sandbox has changed since the last fetch; run 'my-workshop changes fetch one' first, or re-run with --force to use the escrow as last fetched`

func TestExecRunsOnHostInEscrow(t *testing.T) {
	p, fake, tree := fetchedProject(t)
	st, err := p.load("one")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	out := execOut(t)
	opts, _, _ := streams()
	code, err := p.Exec("one", []string{"sh", "-c", `pwd > "$0"; env >> "$0"`, out}, opts, fake)
	if err != nil || code != 0 {
		t.Fatalf("Exec: code %d, err %v", code, err)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	first := string(data)
	if i := strings.IndexByte(first, '\n'); i >= 0 {
		first = first[:i]
	}
	escrow, err := filepath.EvalSymlinks(p.EscrowDir("one"))
	if err != nil {
		t.Fatal(err)
	}
	if first != escrow {
		t.Fatalf("pwd = %q, want the escrow %q", first, escrow)
	}
	for _, want := range []string{
		"MY_WORKSHOP_SANDBOX=one",
		"MY_WORKSHOP_BASE=" + st.Base,
		"MY_WORKSHOP_TIP=" + strings.TrimSpace(gitenv.RunGit(t, tree, "rev-parse", "sandbox/one")),
	} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("the environment should contain %q, got:\n%s", want, data)
		}
	}
	if strings.Contains(string(data), fakeworkshop.FakeExecEnv+"=") {
		t.Fatalf("the command ran inside the workshop, got:\n%s", data)
	}
}

func TestExecStreamsAndExitStatus(t *testing.T) {
	p, fake, _ := fetchedProject(t)
	opts, stdout, stderr := streams()
	opts.Stdin = strings.NewReader("in\n")
	code, err := p.Exec("one", []string{"sh", "-c", "cat; echo err >&2; exit 3"}, opts, fake)
	if err != nil {
		t.Fatalf("Exec: %v", err)
	}
	if code != 3 {
		t.Fatalf("code = %d, want 3", code)
	}
	if stdout.String() != "in\n" {
		t.Fatalf("stdout = %q, want %q", stdout.String(), "in\n")
	}
	if stderr.String() != "err\n" {
		t.Fatalf("stderr = %q, want %q", stderr.String(), "err\n")
	}
}

func TestExecSignalStatus(t *testing.T) {
	p, fake, _ := fetchedProject(t)
	opts, _, _ := streams()
	code, err := p.Exec("one", []string{"sh", "-c", "kill -TERM $$"}, opts, fake)
	if err != nil {
		t.Fatalf("Exec: %v", err)
	}
	if code != 143 {
		t.Fatalf("code = %d, want 143 (128 + SIGTERM)", code)
	}
}

func TestExecCommandNotFound(t *testing.T) {
	p, fake, _ := fetchedProject(t)
	opts, _, _ := streams()
	code, err := p.Exec("one", []string{"my-workshop-no-such-command"}, opts, fake)
	if code != 127 {
		t.Fatalf("code = %d, want 127 (err = %v)", code, err)
	}
	if err == nil || !strings.Contains(err.Error(), "could not run my-workshop-no-such-command") {
		t.Fatalf("err = %v, want a could-not-run message", err)
	}
}

func TestExecRefusesStaleCommits(t *testing.T) {
	p, fake, tree := fetchedProject(t)
	agentCommit(t, tree, "b.txt", "b\n", "b")
	out := execOut(t)
	opts, _, _ := streams()
	code, err := p.Exec("one", []string{"sh", "-c", `touch "$0"`, out}, opts, fake)
	if code != 0 {
		t.Fatalf("code = %d, want 0 (nothing ran)", code)
	}
	if err == nil || err.Error() != staleEscrowMessage {
		t.Fatalf("err = %v, want %q", err, staleEscrowMessage)
	}
	if _, serr := os.Lstat(out); !os.IsNotExist(serr) {
		t.Fatalf("the refused command must not run (out: %v)", serr)
	}

	opts, _, _ = streams()
	opts.Force = true
	code, err = p.Exec("one", []string{"sh", "-c", `touch "$0"`, out}, opts, fake)
	if err != nil || code != 0 {
		t.Fatalf("forced Exec: code %d, err %v", code, err)
	}
	if _, serr := os.Lstat(out); serr != nil {
		t.Fatalf("the forced command should have run (out: %v)", serr)
	}
}

func TestExecRefusesStaleWorkingState(t *testing.T) {
	t.Run("untracked file", func(t *testing.T) {
		p, fake, tree := fetchedProject(t)
		if err := os.WriteFile(filepath.Join(tree, "notes.md"), []byte("n\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		opts, _, _ := streams()
		code, err := p.Exec("one", []string{"true"}, opts, fake)
		if code != 0 || err == nil || err.Error() != staleEscrowMessage {
			t.Fatalf("code %d, err %v, want the out-of-date refusal", code, err)
		}
	})

	t.Run("unstaged edit", func(t *testing.T) {
		p, fake, tree := fetchedProject(t)
		if err := os.WriteFile(filepath.Join(tree, "README.md"), []byte("hi\nedited\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		opts, _, _ := streams()
		code, err := p.Exec("one", []string{"true"}, opts, fake)
		if code != 0 || err == nil || err.Error() != staleEscrowMessage {
			t.Fatalf("code %d, err %v, want the out-of-date refusal", code, err)
		}
	})

	t.Run("new branch", func(t *testing.T) {
		p, fake, tree := fetchedProject(t)
		agent(t, tree, "checkout", "-b", "other")
		opts, _, _ := streams()
		code, err := p.Exec("one", []string{"true"}, opts, fake)
		if code != 0 || err == nil || err.Error() != staleEscrowMessage {
			t.Fatalf("code %d, err %v, want the out-of-date refusal", code, err)
		}
	})
}

func TestExecFreshWithWorkingState(t *testing.T) {
	p, fake, tree := pullProject(t)
	agentCommit(t, tree, "a.txt", "a\n", "a")
	if err := os.WriteFile(filepath.Join(tree, "README.md"), []byte("hi\nstaged\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	agent(t, tree, "add", "README.md")
	if err := os.WriteFile(filepath.Join(tree, "README.md"), []byte("hi\nstaged\nand unstaged\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tree, "notes.md"), []byte("n\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := p.Fetch("one", fake, noopLogger); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	opts, _, _ := streams()
	code, err := p.Exec("one", []string{"true"}, opts, fake)
	if err != nil || code != 0 {
		t.Fatalf("Exec: code %d, err %v", code, err)
	}
}

func TestExecCheckWritesNothingInSandbox(t *testing.T) {
	p, fake, tree := fetchedProject(t)
	if err := os.WriteFile(filepath.Join(tree, "notes.md"), []byte("n\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := p.Fetch("one", fake, noopLogger); err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	gitDir := filepath.Join(tree, ".git")
	snapshot := func() map[string]string {
		t.Helper()
		snap := map[string]string{}
		if err := filepath.WalkDir(gitDir, func(path string, d fs.DirEntry, err error) error {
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
			snap[rel] = fmt.Sprintf("%d %v", info.Size(), info.ModTime())
			return nil
		}); err != nil {
			t.Fatalf("walk: %v", err)
		}
		return snap
	}
	before := snapshot()
	opts, _, _ := streams()
	if code, err := p.Exec("one", []string{"true"}, opts, fake); err != nil || code != 0 {
		t.Fatalf("Exec: code %d, err %v", code, err)
	}
	if after := snapshot(); !reflect.DeepEqual(before, after) {
		t.Fatalf("the freshness check must not touch the sandbox's .git; before:\n%v\nafter:\n%v", before, after)
	}
}

func TestExecNotReady(t *testing.T) {
	p, fake, tree := fetchedProject(t)
	fake.Project(tree).State = "Stopped"
	opts, _, _ := streams()
	code, err := p.Exec("one", []string{"true"}, opts, fake)
	if code != 0 {
		t.Fatalf("code = %d, want 0 (nothing ran)", code)
	}
	if err == nil || !strings.Contains(err.Error(), "is Stopped") || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("err = %v, want the not-Ready refusal", err)
	}

	fake.Project(tree).Calls = nil
	opts, _, _ = streams()
	opts.Force = true
	code, err = p.Exec("one", []string{"true"}, opts, fake)
	if err != nil || code != 0 {
		t.Fatalf("forced Exec: code %d, err %v", code, err)
	}
	if calls := fake.Project(tree).Calls; len(calls) != 0 {
		t.Fatalf("a forced exec must not contact the workshop, got %v", calls)
	}
}

func TestExecWithoutEscrow(t *testing.T) {
	p, fake, _ := pullProject(t)
	agentCommit(t, p.TreeDir("one"), "a.txt", "a\n", "a")
	want := `sandbox "one" has no escrow yet; run 'my-workshop changes fetch one' first`
	for _, force := range []bool{false, true} {
		opts, _, _ := streams()
		opts.Force = force
		code, err := p.Exec("one", []string{"true"}, opts, fake)
		if code != 0 {
			t.Fatalf("force=%v: code = %d, want 0", force, code)
		}
		if err == nil || err.Error() != want {
			t.Fatalf("force=%v: err = %v, want %q", force, err, want)
		}
	}
}

func TestExecOlderEscrowCountsAsStale(t *testing.T) {
	p, fake, _ := fetchedProject(t)
	st, err := p.load("one")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	st.Fingerprint = ""
	if err := p.save(st); err != nil {
		t.Fatalf("save: %v", err)
	}
	opts, _, _ := streams()
	code, err := p.Exec("one", []string{"true"}, opts, fake)
	if code != 0 {
		t.Fatalf("code = %d, want 0", code)
	}
	if err == nil || err.Error() != staleEscrowMessage {
		t.Fatalf("err = %v, want %q", err, staleEscrowMessage)
	}
}

func TestExecIgnoresPlantedExecutable(t *testing.T) {
	p, fake, tree := fetchedProject(t)
	script := "#!/bin/sh\ntouch \"$SENTINEL\"\n"
	if err := os.WriteFile(filepath.Join(tree, "planted"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	agent(t, tree, "add", "--", "planted")
	agent(t, tree, "commit", "-m", "planted")
	if err := p.Fetch("one", fake, noopLogger); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	sentinel := filepath.Join(t.TempDir(), "ran")
	t.Setenv("SENTINEL", sentinel)
	t.Setenv("PATH", ".:"+os.Getenv("PATH"))
	opts, _, _ := streams()
	code, err := p.Exec("one", []string{"planted"}, opts, fake)
	if code == 0 {
		t.Fatalf("code = 0, want nonzero (err = %v)", err)
	}
	if _, serr := os.Lstat(sentinel); !os.IsNotExist(serr) {
		t.Fatalf("the planted executable must not run (sentinel: %v)", serr)
	}
}
