// Package workshop drives the `workshop` CLI launch flow.
package workshop

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode"
)

// CopyEntry is a host-to-workshop copy specification.
type CopyEntry struct{ Source, Target string }

// ConnectEntry is a plug/slot connection specification.
type ConnectEntry struct{ Plug, Slot string }

// ProvisionSpec describes copies and connections to perform after launch.
type ProvisionSpec struct {
	Copy    []CopyEntry
	Connect []ConnectEntry
}

// Workshop is the backend abstraction used by the launch orchestration.
// Implementations may shell out to the real `workshop` binary or simulate one
// in memory.
type Workshop interface {
	Launch() error
	CopyTo(source, dest string) error
	Connect(plug, slot string) error
	Info() (string, bool) // (output, ok); ok=false == Python None
	Exec(cmd ...string) (string, error)
	// ExecTo runs cmd inside the workshop with no stdin and writes its standard
	// output to w. On failure the error carries the exit status and the start
	// of the command's standard error output.
	ExecTo(w io.Writer, cmd ...string) error
	// ExecFrom runs cmd inside the workshop with stdin as its standard input
	// and writes its standard output to w. Errors are reported as for ExecTo.
	ExecFrom(stdin io.Reader, w io.Writer, cmd ...string) error
	// Status returns the STATUS column for the project's workshop as reported by
	// `workshop list --no-headers` (e.g. "Ready", "Stopped", "Off").
	Status() (string, error)
	// Shell runs `workshop shell` with the process's stdin, stdout, and
	// stderr attached, so the terminal session behaves like Workshop's own.
	Shell() error
	// Start runs `workshop start`.
	Start() error
	// Remove runs `workshop remove`.
	Remove() error
	// ResetOwnership runs `chown -R 1000:1000 /project` as root inside the
	// workshop so the host user can delete files created there.
	ResetOwnership() error
	// ForProject returns a backend whose commands target the project directory dir.
	ForProject(dir string) Workshop
}

// Logger is the side-effect seam used to emit command trace lines.
type Logger func(string)

// DefaultLogger prints messages to stdout with a trailing newline.
func DefaultLogger(msg string) { fmt.Println(msg) }

// ParseHostname extracts the top-level 'hostname:' value from `workshop info` output.
// It skips indented lines and returns "" (Python None) when no top-level, non-empty
// hostname line is present.
func ParseHostname(info string) string {
	for _, line := range lines(info) {
		if len(line) > 0 && unicode.IsSpace(rune(line[0])) {
			continue
		}
		key, value, ok := partition(line, ":")
		if ok && strings.TrimSpace(key) == "hostname" && strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

// ParseWorkshopName extracts the top-level 'name:' value from `workshop info` output.
// It returns "" (Python None) when no top-level, non-empty name line is present.
func ParseWorkshopName(info string) string {
	for _, line := range lines(info) {
		if len(line) > 0 && unicode.IsSpace(rune(line[0])) {
			continue
		}
		key, value, ok := partition(line, ":")
		if ok && strings.TrimSpace(key) == "name" && strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

// ParseMountTarget extracts the workshop-target path for a named SDK mount.
// SDKs are expected at indent 2, mount names at indent 6, and workshop-target at
// indent 8. It returns "" (Python None) when the SDK or mount is not found.
func ParseMountTarget(info, sdk, mount string) string {
	currentSDK := ""
	currentMount := ""
	for _, line := range lines(info) {
		indent := len(line) - len(strings.TrimLeftFunc(line, unicode.IsSpace))
		stripped := strings.TrimSpace(line)
		switch {
		case indent == 2 && !strings.HasPrefix(stripped, "mounts:") &&
			!strings.HasPrefix(stripped, "tracking:") &&
			!strings.HasPrefix(stripped, "installed:"):
			currentSDK = strings.TrimSuffix(stripped, ":")
			currentMount = ""
		case indent == 6 && currentSDK == sdk:
			currentMount = strings.TrimSuffix(stripped, ":")
		case indent == 8 && currentMount == mount:
			key, value, ok := partition(stripped, ":")
			if ok && key == "workshop-target" {
				return strings.TrimSpace(value)
			}
		}
	}
	return ""
}

// Hostname returns the best-effort hostname for a launched workshop.
// It prefers the DNS name from `workshop info` and falls back to the first IP
// address from `hostname -I` run inside the workshop.
func Hostname(ws Workshop) string {
	info, ok := ws.Info()
	return hostnameWith(ws, info, ok)
}

func hostnameWith(ws Workshop, info string, ok bool) string {
	if ok {
		if host := ParseHostname(info); host != "" {
			return host
		}
	}
	out, err := ws.Exec("hostname", "-I")
	if err != nil {
		return ""
	}
	fields := strings.Fields(out)
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}

// Provision runs the launch/copy/connect sequence and returns the workshop's
// hostname once it is up.
func Provision(ws Workshop, spec ProvisionSpec) (string, error) {
	if err := ws.Launch(); err != nil {
		return "", err
	}
	return Reprovision(ws, spec)
}

// Reprovision re-runs the copy/connect sequence against an already-launched
// workshop and returns its hostname. It does not launch: it is how a
// re-entered sandbox re-applies its provisioning.
func Reprovision(ws Workshop, spec ProvisionSpec) (string, error) {
	info, ok := ws.Info()
	name := ""
	if ok {
		name = ParseWorkshopName(info)
	}

	for _, entry := range spec.Copy {
		source := expandUser(entry.Source)
		sdk, mount, _ := strings.Cut(entry.Target, ":")
		dest := ParseMountTarget(info, sdk, mount)
		if err := ws.CopyTo(source, dest); err != nil {
			return "", err
		}
	}

	for _, entry := range spec.Connect {
		plug := name + "/" + entry.Plug
		slot := name + "/" + entry.Slot
		if err := ws.Connect(plug, slot); err != nil {
			return "", err
		}
	}

	return hostnameWith(ws, info, ok), nil
}

// RealWorkshop is a Workshop implementation that shells out to the real
// `workshop` and `tar` binaries. An empty project targets Workshop's own
// project discovery (the bare flow); a nonempty project is passed to every
// invocation as `--project DIR`.
type RealWorkshop struct {
	log     Logger
	project string
}

// NewRealWorkshop returns a RealWorkshop using the supplied logger.
// A nil logger defaults to DefaultLogger.
func NewRealWorkshop(log Logger) *RealWorkshop {
	if log == nil {
		log = DefaultLogger
	}
	return &RealWorkshop{log: log}
}

// args builds the arguments for a `workshop` subcommand, inserting
// `--project DIR` immediately after the subcommand when a project is set.
// Flags must precede any `--` separator, so this helper belongs at the front
// of every argument list.
func (r *RealWorkshop) args(sub string, rest ...string) []string {
	if r.project != "" {
		return append([]string{sub, "--project", r.project}, rest...)
	}
	return append([]string{sub}, rest...)
}

// ForProject returns a backend whose commands target the project directory dir.
func (r *RealWorkshop) ForProject(dir string) Workshop {
	return &RealWorkshop{log: r.log, project: dir}
}

func (r *RealWorkshop) run(args ...string) error {
	r.log("+ workshop " + strings.Join(args, " "))
	return exec.Command("workshop", args...).Run()
}

// Launch runs `workshop launch` and waits for it to finish.
func (r *RealWorkshop) Launch() error { return r.run(r.args("launch")...) }

// Connect runs `workshop connect <plug> <slot>`.
func (r *RealWorkshop) Connect(plug, slot string) error {
	return r.run(r.args("connect", plug, slot)...)
}

// Info returns the output of `workshop info`, or ("", false) on failure.
func (r *RealWorkshop) Info() (string, bool) {
	out, err := exec.Command("workshop", r.args("info")...).Output()
	if err != nil {
		return "", false
	}
	return string(out), true
}

// Exec runs a command inside the workshop and returns its stdout. The command
// is separated by `--` so Workshop cannot confuse it with one of its own
// subcommands (Workshop 0.9.9 rejects `workshop exec hostname -I` when not
// run interactively).
func (r *RealWorkshop) Exec(cmd ...string) (string, error) {
	args := r.args("exec", append([]string{"--"}, cmd...)...)
	out, err := exec.Command("workshop", args...).Output()
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// ExecTo runs cmd inside the workshop with no stdin and writes its standard
// output to w. On failure the error carries the exit status and the start of
// the command's standard error output. Unlike Exec it does not log a trace
// line: it streams potentially large, binary output.
func (r *RealWorkshop) ExecTo(w io.Writer, cmd ...string) error {
	return r.ExecFrom(nil, w, cmd...)
}

// ExecFrom runs cmd inside the workshop with stdin as its standard input and
// writes its standard output to w. On failure the error carries the exit
// status and the start of the command's standard error output. Like ExecTo it
// does not log a trace line: it streams potentially large, binary output.
func (r *RealWorkshop) ExecFrom(stdin io.Reader, w io.Writer, cmd ...string) error {
	args := r.args("exec", append([]string{"--"}, cmd...)...)
	c := exec.Command("workshop", args...)
	c.Stdin = stdin
	c.Stdout = w
	stderr := &limitedBuffer{max: 4096}
	c.Stderr = stderr
	if err := c.Run(); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return fmt.Errorf("%v: %s", err, msg)
		}
		return err
	}
	return nil
}

// limitedBuffer is a bytes.Buffer wrapper whose Write stores at most max
// bytes in total and always reports the full write, so a chatty command
// cannot exhaust memory through its stderr.
type limitedBuffer struct {
	buf bytes.Buffer
	max int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if room := b.max - b.buf.Len(); room > 0 {
		if len(p) > room {
			p = p[:room]
		}
		b.buf.Write(p)
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string { return b.buf.String() }

// CopyTo copies a host directory into the workshop via a tar pipe.
func (r *RealWorkshop) CopyTo(source, dest string) error {
	recvArgs := r.args("exec", "--", "tar", "-xf", "-", "-C", dest)
	r.log("+ tar -cf - -C " + source + " . | workshop " + strings.Join(recvArgs, " "))

	tarCmd := exec.Command("tar", "-cf", "-", "-C", source, ".")
	recvCmd := exec.Command("workshop", recvArgs...)

	pipe, err := tarCmd.StdoutPipe()
	if err != nil {
		return err
	}
	recvCmd.Stdin = pipe

	if err := tarCmd.Start(); err != nil {
		return err
	}
	if err := recvCmd.Start(); err != nil {
		_ = tarCmd.Process.Kill()
		_ = tarCmd.Wait()
		return err
	}

	recvErr := recvCmd.Wait()
	tarErr := tarCmd.Wait()

	if tarErr != nil {
		return tarErr
	}
	if recvErr != nil {
		return recvErr
	}
	return nil
}

// Shell runs `workshop shell` with the process's standard streams attached.
func (r *RealWorkshop) Shell() error {
	args := r.args("shell")
	r.log("+ workshop " + strings.Join(args, " "))
	c := exec.Command("workshop", args...)
	c.Stdin = os.Stdin
	c.Stdout = os.Stdout
	c.Stderr = os.Stderr
	return c.Run()
}

// Start runs `workshop start`.
func (r *RealWorkshop) Start() error { return r.run(r.args("start")...) }

// Remove runs `workshop remove`.
func (r *RealWorkshop) Remove() error { return r.run(r.args("remove")...) }

// ResetOwnership runs `chown -R 1000:1000 /project` as root inside the
// workshop so the host user can delete files created there.
func (r *RealWorkshop) ResetOwnership() error {
	return r.run(r.args("exec", "--uid", "0", "--", "chown", "-R", "1000:1000", "/project")...)
}

// Status returns the STATUS column for the project's workshop as reported by
// `workshop list --no-headers` (e.g. "Ready", "Stopped", "Off").
func (r *RealWorkshop) Status() (string, error) {
	args := r.args("list", "--no-headers")
	r.log("+ workshop " + strings.Join(args, " "))

	cmd := exec.Command("workshop", args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("workshop list: %v: %s", err, strings.TrimSpace(stderr.String()))
	}
	return ParseListStatus(stdout.String())
}

// ParseListStatus extracts the STATUS column from `workshop list --no-headers`
// output: the second field of the first line that has at least two fields.
func ParseListStatus(out string) (string, error) {
	for _, line := range lines(out) {
		fields := strings.Fields(line)
		if len(fields) >= 2 {
			return fields[1], nil
		}
	}
	return "", errors.New("workshop list reported no workshop")
}

// expandUser mirrors Python's os.path.expanduser for leading `~` and `~/...`.
func expandUser(p string) string {
	if p == "~" {
		return homeDir()
	}
	if strings.HasPrefix(p, "~/") {
		return filepath.Join(homeDir(), p[2:])
	}
	return p
}

func homeDir() string {
	if h := os.Getenv("HOME"); h != "" {
		return h
	}
	h, _ := os.UserHomeDir()
	return h
}

func lines(s string) []string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return strings.Split(s, "\n")
}

func partition(s, sep string) (string, string, bool) {
	idx := strings.Index(s, sep)
	if idx == -1 {
		return s, "", false
	}
	return s[:idx], s[idx+len(sep):], true
}
