// Package sandbox manages isolated sandboxes: independent clones of a host
// repository, each launched as its own Workshop project.
package sandbox

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// DataRoot returns my-workshop's data directory:
// $XDG_DATA_HOME/my-workshop when XDG_DATA_HOME is an absolute path, and
// $HOME/.local/share/my-workshop otherwise.
func DataRoot() (string, error) {
	base := os.Getenv("XDG_DATA_HOME")
	if !filepath.IsAbs(base) {
		home := os.Getenv("HOME")
		if home == "" {
			h, err := os.UserHomeDir()
			if err != nil {
				return "", err
			}
			home = h
		}
		base = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(base, "my-workshop"), nil
}

// namePattern bounds sandbox names: 1-32 lowercase letters, digits, and
// hyphens, starting and ending with a letter or digit.
var namePattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,30}[a-z0-9])?$`)

// ValidName reports whether name can be used as a sandbox name. Workshop
// derives the environment's hostname from the sandbox directory, so names must
// be DNS-safe.
func ValidName(name string) error {
	if namePattern.MatchString(name) {
		return nil
	}
	return fmt.Errorf("invalid sandbox name %q: use 1-32 lowercase letters, digits, and hyphens, starting and ending with a letter or digit", name)
}

// slug maps a host directory basename to a directory-name-safe string: every
// rune outside [a-z0-9] becomes "-", runs of "-" collapse to one, leading and
// trailing "-" are trimmed, and the result is truncated to 30 bytes. An empty
// result becomes "repo".
func slug(base string) string {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(base) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			lastDash = false
		case !lastDash:
			b.WriteByte('-')
			lastDash = true
		}
	}
	s := strings.Trim(b.String(), "-")
	if len(s) > 30 {
		s = s[:30]
	}
	if s == "" {
		return "repo"
	}
	return s
}

// projectKey derives the registry-directory suffix for a host repository path:
// the first 12 hex characters of the SHA-256 of the canonical path.
func projectKey(top string) string {
	sum := sha256.Sum256([]byte(top))
	return fmt.Sprintf("%x", sum[:6])
}

// Project is one host repository's state directory. It holds the registry of
// sandboxes, the active pointer, the trusted definition copies, and the clones.
type Project struct {
	Repo string // canonical host repository top level
	Dir  string // <data>/projects/<slug>-<hash12>
	slug string
}

// State describes one registered sandbox.
type State struct {
	Name   string `json:"name"`
	Branch string `json:"branch"`
	// HostBranch is the host branch the sandbox belongs to; "" when the
	// sandbox was created with --name or by 'sandbox create'.
	HostBranch string `json:"host_branch,omitempty"`
	// Base is the trusted base commit. Every fetched branch must contain it.
	// It starts as the commit the sandbox was created from and moves when
	// BaseRef is pushed.
	Base       string    `json:"base"`
	Definition string    `json:"definition"`
	Created    time.Time `json:"created"`
	// Fetched maps each sandbox branch (without "refs/heads/") to the tip
	// recorded by the last successful fetch that included it.
	Fetched map[string]string `json:"fetched,omitempty"`
	// BaseRef is the host ref (a branch or a remote-tracking ref, without
	// "refs/heads/" or "refs/remotes/") that --from named when the sandbox
	// was created; "" when it named neither. Pushing it moves Base.
	BaseRef string `json:"base_ref,omitempty"`
	// BaseBranch is the pre-base_ref key. load reads it for backward
	// compatibility and clears it, so save never writes it.
	BaseBranch string `json:"base_branch,omitempty"`
	// Pushed maps each pushed host ref, as given (a branch or a
	// remote-tracking ref), to the tip recorded by the last successful push
	// that included it.
	Pushed map[string]string `json:"pushed,omitempty"`
	// SignedTip is the branch tip recorded by 'changes pull --re-sign';
	// "" until one succeeds. It belongs to the --force reset guard.
	SignedTip string `json:"signed_tip,omitempty"`
	// SignedFrom is the sandbox tip that the recorded SignedTip was built from;
	// "" when no signed tip is recorded. The delete check treats commits up to
	// it as integrated, because their signed copies are.
	SignedFrom string `json:"signed_from,omitempty"`
	// IntegratedTip is the tip that the last fast-forward or --force
	// integrate moved the user's branch to; "" before the first one. The
	// --force guard accepts it, so a separate 'changes fetch' cannot make the
	// guard refuse a tip my-workshop put there itself.
	IntegratedTip string `json:"integrated_tip,omitempty"`
	// Fingerprint is the hex SHA-256 of what fingerprintScript printed inside
	// the workshop at the start of the last successful fetch; "" before the
	// first one. changes exec compares it with a fresh run to tell whether the
	// escrow is out of date. It is reported by the sandbox and is advisory.
	Fingerprint string `json:"fingerprint,omitempty"`
	// LastFetch is the outcome of the last fetch that got as far as
	// transferring the sandbox's branches; nil before the first one.
	LastFetch *FetchResult `json:"last_fetch,omitempty"`
}

// FetchResult is the outcome of the last fetch that reached the transfer
// stage.
type FetchResult struct {
	At time.Time `json:"at"`
	// Error is the fetch's error message; empty when the fetch succeeded.
	Error string `json:"error,omitempty"`
}

// projectFile is the per-project active-sandbox pointer.
type projectFile struct {
	Repo   string `json:"repo"`
	Active string `json:"active"`
}

// TreeDir returns the clone directory for a sandbox; it is the Workshop
// project directory of that sandbox. The path is always derived, never stored.
func (p *Project) TreeDir(name string) string {
	return filepath.Join(p.Dir, "trees", p.slug+"-"+name)
}

// stateDir returns the sandbox's state directory.
func (p *Project) stateDir(name string) string {
	return filepath.Join(p.Dir, "sandboxes", name)
}

// trustedDefinition returns the path of the trusted copy of a sandbox's
// generated definition.
func (p *Project) trustedDefinition(name string) string {
	return filepath.Join(p.stateDir(name), "definition.yaml")
}

// BranchSandboxName maps a host branch to the sandbox name that belongs to
// it: the same slug rule that maps repository directory names.
func BranchSandboxName(branch string) string { return slug(branch) }

// ResolveName returns name, or the sandbox to act on by default: the sandbox
// derived from the current branch, or (only when detached from any branch)
// the active sandbox. A sandbox recorded for a different branch never matches
// the branch-derived name. It does not validate the name: load reports
// unknown names.
func (p *Project) ResolveName(name string) (string, error) {
	if name != "" {
		return name, nil
	}
	branch := CurrentBranch(p.Repo)
	if branch != "" {
		derived := BranchSandboxName(branch)
		if st, err := p.load(derived); err == nil && (st.HostBranch == "" || st.HostBranch == branch) {
			return derived, nil
		}
		names, err := p.names()
		if err != nil {
			return "", err
		}
		suffix := ""
		if len(names) > 0 {
			suffix = " or name one: " + strings.Join(names, ", ")
		}
		return "", fmt.Errorf("no sandbox for branch %q; launch one with 'my-workshop launch'%s", branch, suffix)
	}
	// Detached HEAD: the active pointer is the fallback.
	active, err := p.active()
	if err != nil {
		return "", err
	}
	if active != "" {
		return active, nil
	}
	names, err := p.names()
	if err != nil {
		return "", err
	}
	suffix := ""
	if len(names) > 0 {
		suffix = " or name one: " + strings.Join(names, ", ")
	}
	return "", errors.New("no active sandbox; launch one with 'my-workshop launch --name NAME'" + suffix)
}

// load returns the recorded state for a sandbox.
func (p *Project) load(name string) (State, error) {
	data, err := os.ReadFile(filepath.Join(p.stateDir(name), "state.json"))
	if err != nil {
		if os.IsNotExist(err) {
			return State{}, fmt.Errorf("no sandbox named %q", name)
		}
		return State{}, err
	}
	var st State
	if err := json.Unmarshal(data, &st); err != nil {
		return State{}, err
	}
	if st.BaseRef == "" {
		st.BaseRef = st.BaseBranch
	}
	st.BaseBranch = ""
	return st, nil
}

// save records a sandbox's state.
func (p *Project) save(st State) error {
	st.BaseBranch = ""
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return p.writeFileAtomic(filepath.Join(p.stateDir(st.Name), "state.json"), append(data, '\n'))
}

// names returns the registered sandbox names, sorted.
func (p *Project) names() ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(p.Dir, "sandboxes"))
	if err != nil {
		if os.IsNotExist(err) {
			return []string{}, nil
		}
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		if _, err := os.Stat(filepath.Join(p.Dir, "sandboxes", entry.Name(), "state.json")); err != nil {
			continue
		}
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	return names, nil
}

// active returns the active sandbox name, or "" when none is set.
func (p *Project) active() (string, error) {
	data, err := os.ReadFile(filepath.Join(p.Dir, "project.json"))
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	var pf projectFile
	if err := json.Unmarshal(data, &pf); err != nil {
		return "", err
	}
	return pf.Active, nil
}

// setActive records the active sandbox name.
func (p *Project) setActive(name string) error {
	data, err := json.MarshalIndent(projectFile{Repo: p.Repo, Active: name}, "", "  ")
	if err != nil {
		return err
	}
	return p.writeFileAtomic(filepath.Join(p.Dir, "project.json"), append(data, '\n'))
}

// writeFileAtomic writes data to path via a same-directory *.tmp file so a
// crash cannot leave a truncated state file behind.
func (p *Project) writeFileAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// nextName returns the lowest free sandbox-N name, where a name is free when
// neither its state directory nor its tree directory exists.
func (p *Project) nextName() (string, error) {
	for n := 1; ; n++ {
		name := fmt.Sprintf("sandbox-%d", n)
		if _, err := os.Lstat(p.stateDir(name)); err == nil {
			continue
		}
		if _, err := os.Lstat(p.TreeDir(name)); err == nil {
			continue
		}
		return name, nil
	}
}
