package sandbox

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/bjornt/my-workshop/internal/workshop"
)

// fingerprintScript runs inside the workshop as
// `sh -c fingerprintScript sh DIR` and prints the sandbox's branch tips,
// checked-out branch, staged and unstaged patch hashes, and one line per
// untracked, non-ignored file. It writes nothing: hash-object runs without
// -w and --no-optional-locks keeps git diff from refreshing the index.
const fingerprintScript = `set -eu; cd "$1"
git for-each-ref --format='%(objectname) %(refname)' refs/heads/
printf 'head %s %s\n' "$(git rev-parse -q --verify HEAD || echo -)" "$(git symbolic-ref -q HEAD || echo -)"
printf 'staged %s\n' "$(git --no-optional-locks diff --binary --cached | git hash-object --stdin)"
printf 'unstaged %s\n' "$(git --no-optional-locks diff --binary | git hash-object --stdin)"
git --no-optional-locks ls-files -z --others --exclude-standard | xargs -0 -r sh -c 'for f do if [ -L "$f" ]; then printf "link %s -> %s\n" "$f" "$(readlink -- "$f")"; elif [ -f "$f" ]; then if [ -x "$f" ]; then m=755; else m=644; fi; printf "file %s %s %s\n" "$m" "$(git hash-object --no-filters -- "$f")" "$f"; else printf "other %s\n" "$f"; fi; done' sh`

// sandboxFingerprint runs fingerprintScript inside the workshop and returns
// the hex SHA-256 of its output.
func sandboxFingerprint(pw workshop.Workshop) (string, error) {
	var out bytes.Buffer
	if err := pw.ExecTo(&out, "sh", "-c", fingerprintScript, "sh", "/project"); err != nil {
		return "", err
	}
	sum := sha256.Sum256(out.Bytes())
	return hex.EncodeToString(sum[:]), nil
}

// requireEscrow returns the sandbox's escrow, or the error that points at
// changes fetch when there is none yet.
func (p *Project) requireEscrow(name string) (string, error) {
	esc := p.EscrowDir(name)
	if _, err := os.Lstat(filepath.Join(esc, ".git")); err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("sandbox %q has no escrow yet; run 'my-workshop changes fetch %s' first", name, name)
		}
		return "", err
	}
	return esc, nil
}

// checkEscrowFresh refuses unless the sandbox's current fingerprint equals
// the one recorded by the last successful fetch. It restores the trusted
// definition before any Workshop command, as every sandbox command does.
func (p *Project) checkEscrowFresh(name, tree string, st State, ws workshop.Workshop) error {
	if err := restoreDefinition(tree, st.Definition, p.trustedDefinition(name)); err != nil {
		return err
	}
	pw := ws.ForProject(tree)
	status, err := pw.Status()
	if err != nil {
		return fmt.Errorf("cannot determine the workshop status of sandbox %q: %w", name, err)
	}
	if status != "Ready" {
		return fmt.Errorf("cannot check whether the escrow of sandbox %q is up to date because its workshop is %s; start it with 'workshop start --project %s', or re-run with --force to use the escrow as last fetched", name, status, tree)
	}
	fp, err := sandboxFingerprint(pw)
	if err != nil {
		return fmt.Errorf("cannot check whether the escrow of sandbox %q is up to date: %s\nRe-run with --force to use the escrow as last fetched.", name, sanitize(err.Error()))
	}
	if st.Fingerprint == "" || fp != st.Fingerprint {
		return fmt.Errorf("the escrow of sandbox %q is out of date: the sandbox has changed since the last fetch; run 'my-workshop changes fetch %s' first, or re-run with --force to use the escrow as last fetched", name, name)
	}
	return nil
}

// ExecOptions selects how Exec runs a command in the escrow.
type ExecOptions struct {
	Force  bool // skip the freshness check and never contact the workshop
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
}

// Exec runs argv on the host with the sandbox's escrow as its working
// directory and returns the command's exit status: its own code, 128 plus
// the signal number when a signal killed it, 127 when it was not found,
// and 126 when it could not be started (the last two with a non-nil
// error). Unless opts.Force, it first refuses an escrow that is out of
// date with the sandbox. A non-nil error with status 0 means nothing ran.
func (p *Project) Exec(name string, argv []string, opts ExecOptions, ws workshop.Workshop) (int, error) {
	name, st, tree, err := p.openSandbox(name)
	if err != nil {
		return 0, err
	}
	esc, err := p.requireEscrow(name)
	if err != nil {
		return 0, err
	}
	if !opts.Force {
		if err := p.checkEscrowFresh(name, tree, st, ws); err != nil {
			return 0, err
		}
	}
	base, err := runGit(esc, "rev-parse", "--verify", "--quiet", escrowBaseRef+"^{commit}")
	if err != nil {
		base = st.Base
	}
	tip, err := runGit(esc, "rev-parse", "--verify", "--quiet", "refs/heads/sandbox/"+name+"^{commit}")
	if err != nil {
		tip = ""
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = esc
	cmd.Env = append(os.Environ(),
		"MY_WORKSHOP_SANDBOX="+name,
		"MY_WORKSHOP_BASE="+strings.TrimSpace(base),
		"MY_WORKSHOP_TIP="+strings.TrimSpace(tip))
	cmd.Stdin, cmd.Stdout, cmd.Stderr = opts.Stdin, opts.Stdout, opts.Stderr

	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(sigs)
	if err := cmd.Start(); err != nil {
		code := 126
		if errors.Is(err, exec.ErrNotFound) {
			code = 127
		}
		return code, fmt.Errorf("could not run %s: %v", argv[0], err)
	}
	done := make(chan struct{})
	go func() {
		for {
			select {
			case s := <-sigs:
				// Ctrl-C already reaches the command through the terminal's
				// process group; forwarding it would deliver it twice.
				if s != os.Interrupt {
					cmd.Process.Signal(s)
				}
			case <-done:
				return
			}
		}
	}()
	err = cmd.Wait()
	close(done)
	if err == nil {
		return 0, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		if status, ok := exitErr.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			return 128 + int(status.Signal()), nil
		}
		return exitErr.ExitCode(), nil
	}
	return 0, err
}
