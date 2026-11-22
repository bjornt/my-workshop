// Package fakeworkshop provides an in-memory Workshop implementation for tests.
package fakeworkshop

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/bjornt/my-workshop/internal/workshop"
)

// FakeWorkshop simulates the real `workshop` CLI in memory. A root fake
// (Project == "") models the bare, unscoped CLI. Children obtained from
// Project(dir) model a project-scoped CLI (`--project DIR`) and simulate the
// project-directory effects observed on the real CLI: launch needs exactly one
// definition and writes `.workshop.lock`, multiple definitions make name-less
// commands fail, and status transitions between Off, Ready, and Stopped. A
// project child runs ExecTo/ExecFrom commands for real against its directory,
// with `/project` arguments mapped to the directory and FakeExecEnv set in the
// environment, so tests can drive real Git as if it ran inside the workshop.
// Exec keeps returning canned output.
type FakeWorkshop struct {
	Calls       [][]string
	Copies      [][2]string
	Connections [][2]string
	Launched    bool
	Hostname    string
	IP          string
	Name        string
	InfoOK      bool
	// Dir is the project directory this fake is scoped to; "" is the
	// unscoped bare CLI.
	Dir string
	// State is the workshop status reported by Status: "Off", "Ready", or
	// "Stopped".
	State string
	// LaunchErr, when set, is returned by Launch.
	LaunchErr error
	// Projects holds the per-directory children of a root fake.
	Projects map[string]*FakeWorkshop
	root     *FakeWorkshop
}

// Option configures a FakeWorkshop at construction time.
type Option func(*FakeWorkshop)

// WithHostname sets the DNS name reported by Info.
func WithHostname(hostname string) Option { return func(f *FakeWorkshop) { f.Hostname = hostname } }

// WithIP sets the first address returned by Exec("hostname", "-I").
func WithIP(ip string) Option { return func(f *FakeWorkshop) { f.IP = ip } }

// WithName sets the workshop name reported by Info.
func WithName(name string) Option { return func(f *FakeWorkshop) { f.Name = name } }

// WithInfoFailing causes Info to return ("", false).
func WithInfoFailing() Option { return func(f *FakeWorkshop) { f.InfoOK = false } }

// WithLaunchError causes Launch to return the error.
func WithLaunchError(err error) Option { return func(f *FakeWorkshop) { f.LaunchErr = err } }

// New builds a FakeWorkshop with the contract-specified defaults.
func New(opts ...Option) *FakeWorkshop {
	f := &FakeWorkshop{
		IP:     "10.0.0.5",
		Name:   "dev",
		InfoOK: true,
		State:  "Off",
	}
	for _, opt := range opts {
		opt(f)
	}
	return f
}

// Compile-time assertion that FakeWorkshop implements workshop.Workshop.
var _ workshop.Workshop = (*FakeWorkshop)(nil)

// Project returns the child fake scoped to dir, creating it on first use.
// Children are created on the root fake so that every lookup for the same
// directory returns the same instance.
func (f *FakeWorkshop) Project(dir string) *FakeWorkshop {
	r := f
	if f.root != nil {
		r = f.root
	}
	if r.Projects == nil {
		r.Projects = make(map[string]*FakeWorkshop)
	}
	if child, ok := r.Projects[dir]; ok {
		return child
	}
	child := &FakeWorkshop{
		Hostname:  r.Hostname,
		IP:        r.IP,
		Name:      r.Name,
		InfoOK:    r.InfoOK,
		LaunchErr: r.LaunchErr,
		State:     "Off",
		Dir:       dir,
		root:      r,
	}
	r.Projects[dir] = child
	return child
}

// ForProject returns the child fake scoped to dir.
func (f *FakeWorkshop) ForProject(dir string) workshop.Workshop { return f.Project(dir) }

// definitions counts the workshop definition files in the project directory,
// mirroring Workshop's own discovery: the root workshop.yaml plus the
// .workshop/ YAML candidates.
func (f *FakeWorkshop) definitions() int {
	count := 0
	if _, err := os.Stat(filepath.Join(f.Dir, "workshop.yaml")); err == nil {
		count++
	}
	for _, pattern := range []string{"*.yaml", "*.yml"} {
		matches, err := filepath.Glob(filepath.Join(f.Dir, ".workshop", pattern))
		if err != nil {
			continue
		}
		count += len(matches)
	}
	return count
}

// checkProject reproduces the real CLI's project-directory errors.
func (f *FakeWorkshop) checkProject() error {
	switch n := f.definitions(); {
	case n == 0:
		return errors.New("not a project (no workshop files found)")
	case n > 1:
		return errors.New("cannot infer workshop name: multiple workshops found")
	}
	return nil
}

// Launch records a launch operation.
func (f *FakeWorkshop) Launch() error {
	f.Calls = append(f.Calls, []string{"launch"})
	if f.LaunchErr != nil {
		return f.LaunchErr
	}
	if f.Dir != "" {
		if err := f.checkProject(); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(f.Dir, ".workshop.lock"), []byte("1ec8b1ff"), 0o644); err != nil {
			return err
		}
	}
	f.Launched = true
	f.State = "Ready"
	return nil
}

// CopyTo records a copy operation.
func (f *FakeWorkshop) CopyTo(source, dest string) error {
	f.Calls = append(f.Calls, []string{"copy_to", source, dest})
	f.Copies = append(f.Copies, [2]string{source, dest})
	return nil
}

// Connect records a connect operation.
func (f *FakeWorkshop) Connect(plug, slot string) error {
	f.Calls = append(f.Calls, []string{"connect", plug, slot})
	f.Connections = append(f.Connections, [2]string{plug, slot})
	return nil
}

// Info returns simulated `workshop info` output, or ("", false) when InfoOK is
// false or the project directory is not a valid project.
func (f *FakeWorkshop) Info() (string, bool) {
	f.Calls = append(f.Calls, []string{"info"})
	if f.Dir != "" {
		if err := f.checkProject(); err != nil {
			return "", false
		}
	}
	if !f.InfoOK {
		return "", false
	}
	return f.infoOutput(), true
}

// Exec returns canned command output.
func (f *FakeWorkshop) Exec(cmd ...string) (string, error) {
	call := append([]string{"exec"}, cmd...)
	f.Calls = append(f.Calls, call)
	if len(cmd) == 2 && cmd[0] == "hostname" && cmd[1] == "-I" {
		return f.IP + " 192.168.0.1 \n", nil
	}
	return "", nil
}

// FakeExecEnv is set to "1" in the environment of every command a project
// fake runs on behalf of `workshop exec`. Tests use it to tell "inside the
// workshop" from "on the host": a planted hook that writes a sentinel only
// when the variable is absent proves the host never ran it.
const FakeExecEnv = "MY_WORKSHOP_FAKE_EXEC"

// ExecTo records the exec call and, on a project child, runs the command for
// real against the fake's directory with no stdin, exactly as ExecFrom does.
func (f *FakeWorkshop) ExecTo(w io.Writer, cmd ...string) error {
	return f.ExecFrom(nil, w, cmd...)
}

// ExecFrom records the exec call and, on a project child, runs the command for
// real against the fake's directory with stdin as the command's standard
// input: arguments equal to /project or starting with /project/ are mapped
// there, and FakeExecEnv=1 is added to the environment. A root fake records
// the call and runs nothing. Stdin is not recorded.
func (f *FakeWorkshop) ExecFrom(stdin io.Reader, w io.Writer, cmd ...string) error {
	f.Calls = append(f.Calls, append([]string{"exec"}, cmd...))
	if f.Dir == "" {
		return nil
	}
	if err := f.checkProject(); err != nil {
		return err
	}
	if f.State != "Ready" {
		return errors.New("workshop not ready")
	}
	mapped := make([]string, 0, len(cmd))
	mapped = append(mapped, cmd[0])
	for _, arg := range cmd[1:] {
		switch {
		case arg == "/project":
			mapped = append(mapped, f.Dir)
		case strings.HasPrefix(arg, "/project/"):
			mapped = append(mapped, f.Dir+arg[len("/project"):])
		default:
			mapped = append(mapped, arg)
		}
	}
	c := exec.Command(mapped[0], mapped[1:]...)
	c.Dir = f.Dir
	c.Env = append(os.Environ(), FakeExecEnv+"=1")
	c.Stdin = stdin
	c.Stdout = w
	var stderr bytes.Buffer
	c.Stderr = &stderr
	if err := c.Run(); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return fmt.Errorf("%v: %s", err, msg)
		}
		return err
	}
	return nil
}

// Status returns the workshop state; a project-scoped fake first verifies the
// project directory like the real CLI.
func (f *FakeWorkshop) Status() (string, error) {
	f.Calls = append(f.Calls, []string{"status"})
	if f.Dir != "" {
		if err := f.checkProject(); err != nil {
			return "", err
		}
	}
	return f.State, nil
}

// Start records a start operation and moves a stopped workshop to Ready.
func (f *FakeWorkshop) Start() error {
	f.Calls = append(f.Calls, []string{"start"})
	if f.Dir != "" {
		if err := f.checkProject(); err != nil {
			return err
		}
	}
	if f.State != "Stopped" {
		return errors.New("workshop not stopped")
	}
	f.State = "Ready"
	return nil
}

// Remove records a remove operation and moves the workshop to Off.
func (f *FakeWorkshop) Remove() error {
	f.Calls = append(f.Calls, []string{"remove"})
	if f.Dir != "" {
		if err := f.checkProject(); err != nil {
			return err
		}
	}
	if f.State == "Off" {
		return errors.New("workshop not launched")
	}
	f.State = "Off"
	return nil
}

// ResetOwnership records an ownership reset; the real command requires a
// running workshop.
func (f *FakeWorkshop) ResetOwnership() error {
	f.Calls = append(f.Calls, []string{"reset_ownership"})
	if f.Dir != "" {
		if err := f.checkProject(); err != nil {
			return err
		}
	}
	if f.State != "Ready" {
		return errors.New("workshop not ready")
	}
	return nil
}

// Shell records a shell operation. On a project child it fails unless the
// workshop is Ready, mirroring the real CLI's
// `cannot exec command in "NAME": not running` error.
func (f *FakeWorkshop) Shell() error {
	f.Calls = append(f.Calls, []string{"shell"})
	if f.Dir != "" {
		if err := f.checkProject(); err != nil {
			return err
		}
		if f.State != "Ready" {
			return fmt.Errorf("cannot exec command in %q: not running", f.Name)
		}
	}
	return nil
}

// Ops returns the first element of each recorded call.
func (f *FakeWorkshop) Ops() []string {
	ops := make([]string, len(f.Calls))
	for i, c := range f.Calls {
		if len(c) > 0 {
			ops[i] = c[0]
		}
	}
	return ops
}

func (f *FakeWorkshop) infoOutput() string {
	lines := "name: " + f.Name + "\n"
	lines += "base: ubuntu@24.04\n"
	if f.Hostname != "" {
		lines += "hostname: " + f.Hostname + "\n"
	}
	lines += "sdks:\n"
	lines += "  omp:\n"
	lines += "    mounts:\n"
	lines += "      omp-home:\n"
	lines += "        workshop-target: /home/workshop/.omp\n"
	lines += "  zed-remote:\n"
	lines += "    mounts:\n"
	lines += "      zed-server:\n"
	lines += "        workshop-target: /home/workshop/.zed_server\n"
	return lines
}
