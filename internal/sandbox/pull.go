package sandbox

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/bjornt/my-workshop/internal/workshop"
)

// PullOptions selects how Pull integrates and transfers working state.
type PullOptions struct {
	Force       bool // reset a rewritten chain onto the sandbox tip (guarded)
	ReSign      bool // re-create the sandbox's commits with your signature and move the branch to the signed tip (guarded)
	CommitsOnly bool // skip the working-state step after integrating
	NoFetch     bool // integrate the escrow as last fetched; never contact the sandbox
}

// integrateResult reports what integrate did and the undo line Pull must print
// last, once the working-state step has run.
type integrateResult struct {
	runState bool   // the working-state step may run
	undo     string // the full undo line, or ""
}

// Pull fetches the sandbox's branches into its escrow exactly as Fetch and
// then integrates the sandbox's main branch (sandbox/NAME) into the current
// branch when the sandbox belongs to it: fast-forward-only, or a guarded reset
// with --force. With NoFetch it skips the fetch and instead integrates the
// escrow and the recorded working state exactly as the last fetch left them,
// without any Workshop command. Integrate needs no workshop access — the
// commits come from the escrow — and runs host Git against p.Repo only (see
// docs/adr/0001-isolated-sandbox-clones.md,
// docs/adr/0006-changes-pull-integrate.md and
// docs/adr/0009-escrow-repository.md). The fetch step's behavior, output, and
// state recording are unchanged; only when it succeeds does Pull integrate.
// The working-state step then applies what that fetch captured and recorded
// into the escrow and the state directory (ADR 0010), not a second read of
// the sandbox.
func (p *Project) Pull(name string, opts PullOptions, ws workshop.Workshop, log Logger) error {
	// st is loaded before the fetch, so the --force guard reads the tips
	// recorded by the previous fetch — the values the user's branch was
	// last moved to. Fetch overwrites st.Fetched with this round's tips.
	// With NoFetch there is no fetch, so st already holds the last fetch's
	// tips, which is why the guard also accepts the integrated tip.
	name, st, _, err := p.openSandbox(name)
	if err != nil {
		return err
	}
	var branch string
	if opts.ReSign {
		branch, err = p.reSignPreflight(name, st)
		if err != nil {
			return err
		}
	}
	if opts.NoFetch {
		if _, err := os.Lstat(filepath.Join(p.EscrowDir(name), ".git")); err != nil {
			if os.IsNotExist(err) {
				return fmt.Errorf("sandbox %q has no escrow yet; run 'my-workshop changes fetch %s' first", name, name)
			}
			return err
		}
		log(fmt.Sprintf("Integrating the escrow of sandbox %s as last fetched; the sandbox was not contacted.", name))
		if st.LastFetch != nil && st.LastFetch.Error != "" {
			log(fmt.Sprintf("Note: the last fetch from sandbox %s failed; the escrow holds the last successful fetch.", name))
		}
	} else if err := p.Fetch(name, ws, log); err != nil {
		return err
	}
	var result integrateResult
	if opts.ReSign {
		result, err = p.reSignIntegrate(name, branch, st, opts, log)
	} else {
		result, err = p.integrate(name, st, opts, log)
	}
	if err != nil {
		return err
	}
	if opts.CommitsOnly {
		if result.undo != "" {
			log(result.undo)
		}
		return nil
	}
	if !result.runState {
		log("working-tree state not pulled: your branch is not at the sandbox's tip")
		return nil
	}
	snap, err := p.loadWorkingState(name)
	if err != nil {
		if result.undo != "" {
			log(result.undo)
		}
		return err
	}
	err = p.pullState(name, snap, opts.Force, log)
	if result.undo != "" {
		log(result.undo)
	}
	return err
}

// integrate moves the current branch to the sandbox's main branch when the
// sandbox belongs to it. Every case that does not integrate logs a fetch-only
// note and reports success; only a real Git failure or a refusal is an error.
// The sandbox tip is imported from the escrow, so every hint that names it uses
// a commit ID or a command that fetches from the escrow.
func (p *Project) integrate(name string, st State, opts PullOptions, log Logger) (integrateResult, error) {
	skipped := func(note string) (integrateResult, error) {
		log(note)
		return integrateResult{}, nil
	}

	branch := CurrentBranch(p.Repo)
	if branch == "" {
		return skipped(fmt.Sprintf("integrate skipped: HEAD is detached; integrate by hand with: %s", p.escrowMergeHint(name)))
	}
	if st.HostBranch == "" {
		return skipped(fmt.Sprintf("integrate skipped: sandbox %q is not tied to a branch; integrate by hand with: %s", name, p.escrowMergeHint(name)))
	}
	if st.HostBranch != branch {
		return skipped(fmt.Sprintf("integrate skipped: sandbox %q belongs to branch %q, not %q; integrate by hand with: %s", name, st.HostBranch, branch, p.escrowMergeHint(name)))
	}

	tip, err := p.importEscrowBranch(name, "sandbox/"+name)
	if err != nil {
		if errors.Is(err, errNoEscrowBranch) {
			return skipped(fmt.Sprintf("integrate skipped: sandbox %q has no branch %q", name, "sandbox/"+name))
		}
		return integrateResult{}, err
	}
	out, err := runGit(p.Repo, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return integrateResult{}, err
	}
	cur := strings.TrimSpace(out)

	if cur == tip {
		log(fmt.Sprintf("Integrated into %s: already up to date", branch))
		return integrateResult{runState: true}, nil
	}
	ff, err := isAncestor(p.Repo, cur, tip)
	if err != nil {
		return integrateResult{}, err
	}
	if ff {
		if _, err := runGit(p.Repo, "merge", "--ff-only", tip); err != nil {
			return integrateResult{}, err
		}
		if err := p.recordIntegrated(name, tip); err != nil {
			return integrateResult{}, err
		}
		count, err := runGit(p.Repo, "rev-list", "--count", cur+".."+tip)
		if err != nil {
			return integrateResult{}, err
		}
		log(fmt.Sprintf("Integrated into %s: fast-forwarded to %s (%s)", branch, shortSHA(tip), commitCount(strings.TrimSpace(count))))
		undo := fmt.Sprintf("undo with: git reset --hard %s", shortSHA(cur))
		return integrateResult{runState: true, undo: undo}, nil
	}
	if opts.Force {
		if !forceAllowed(st, cur) {
			return integrateResult{}, fmt.Errorf("refusing to reset branch %q: its tip %s is neither the sandbox's base, a fetched or integrated tip, nor the recorded signed tip, so resetting could discard your own commits; integrate by hand with 'git merge %s'", branch, shortSHA(cur), shortSHA(tip))
		}
		if _, err := runGit(p.Repo, "reset", "--hard", tip); err != nil {
			return integrateResult{}, err
		}
		if err := p.recordIntegrated(name, tip); err != nil {
			return integrateResult{}, err
		}
		log(fmt.Sprintf("Integrated into %s: reset to %s with --force (was %s)", branch, shortSHA(tip), shortSHA(cur)))
		undo := fmt.Sprintf("undo with: git reset --hard %s", shortSHA(cur))
		return integrateResult{runState: true, undo: undo}, nil
	}
	return integrateResult{}, fmt.Errorf("your branch has commits the sandbox does not; integrate by hand (git merge %s) or discard your commits and take the sandbox's chain with 'my-workshop changes pull --force'", shortSHA(tip))
}

// recordIntegrated records tip as the integrated tip. It reloads the
// state so it keeps what the fetch recorded.
func (p *Project) recordIntegrated(name, tip string) error {
	st, err := p.load(name)
	if err != nil {
		return err
	}
	st.IntegratedTip = tip
	return p.save(st)
}

// forceAllowed reports whether cur is a value that provably cannot be the
// user's own unpublished commits, so a --force reset may discard it: the
// sandbox's recorded base, a tip recorded by a fetch, the tip the last
// integrate moved the branch to, or the recorded signed tip.
func forceAllowed(st State, cur string) bool {
	if cur == st.Base {
		return true
	}
	for _, tip := range st.Fetched {
		if cur == tip {
			return true
		}
	}
	if st.IntegratedTip != "" && cur == st.IntegratedTip {
		return true
	}
	return st.SignedTip != "" && cur == st.SignedTip
}

// commitCount renders a commit count from `git rev-list --count` with the
// singular form for one commit.
func commitCount(n string) string {
	if n == "1" {
		return "1 commit"
	}
	return n + " commits"
}
