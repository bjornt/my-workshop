package sandbox

import (
	"fmt"
	"strings"

	"github.com/bjornt/my-workshop/internal/workshop"
)

// PullOptions selects how Pull integrates and transfers working state.
type PullOptions struct {
	Force       bool // reset a rewritten chain onto the sandbox tip (guarded)
	ReSign      bool // re-create the sandbox's commits with your signature and move the branch to the signed tip (guarded)
	NoIntegrate bool // fetch only; never move the current branch
	CommitsOnly bool // skip the working-state step after integrating
}

// integrateResult reports what integrate did and the undo line Pull must print
// last, once the working-state step has run.
type integrateResult struct {
	runState bool   // the working-state step may run
	undo     string // the full undo line, or ""
}

// Pull fetches the sandbox's branches exactly as Fetch and then integrates the
// sandbox's main branch (sandbox/NAME) into the current branch when the
// sandbox belongs to it: fast-forward-only, or a guarded reset with --force.
// Integrate needs no workshop access — the namespace refs are already in the
// host repository — and runs host Git against p.Repo only (see
// docs/adr/0001-isolated-sandbox-clones.md and
// docs/adr/0006-changes-pull-integrate.md). The fetch step's behavior, output,
// and state recording are unchanged; only when it succeeds does Pull integrate.
func (p *Project) Pull(name string, opts PullOptions, ws workshop.Workshop, log Logger) error {
	// st is loaded before the fetch, so the --force guard reads the tips
	// recorded by the previous fetch — the values the user's branch was
	// last moved to. Fetch overwrites st.Fetched with this round's tips.
	name, st, tree, err := p.openSandbox(name)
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
	if err := p.Fetch(name, ws, log); err != nil {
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
	pw, err := p.readyWorkshop(name, tree, st, ws)
	if err != nil {
		if result.undo != "" {
			log(result.undo)
		}
		return err
	}
	err = p.pullState(name, pw, opts.Force, log)
	if result.undo != "" {
		log(result.undo)
	}
	return err
}

// integrate moves the current branch to the sandbox's main branch when the
// sandbox belongs to it. Every case that does not integrate logs a fetch-only
// note and reports success; only a real Git failure or a refusal is an error.
// src is how the sandbox's main branch is spelled for the user.
func (p *Project) integrate(name string, st State, opts PullOptions, log Logger) (integrateResult, error) {
	src := displayRef(p.namespaceRef(name, "sandbox/"+name))
	skipped := func(note string) (integrateResult, error) {
		log(note)
		return integrateResult{}, nil
	}

	if opts.NoIntegrate {
		return skipped(fmt.Sprintf("integrate skipped (--no-integrate); review with 'git log -p %s'", src))
	}
	branch := CurrentBranch(p.Repo)
	if branch == "" {
		return skipped(fmt.Sprintf("integrate skipped: HEAD is detached; integrate by hand with 'git merge %s'", src))
	}
	if st.HostBranch == "" {
		return skipped(fmt.Sprintf("integrate skipped: sandbox %q is not tied to a branch; integrate by hand with 'git merge %s'", name, src))
	}
	if st.HostBranch != branch {
		return skipped(fmt.Sprintf("integrate skipped: sandbox %q belongs to branch %q, not %q; integrate by hand with 'git merge %s'", name, st.HostBranch, branch, src))
	}

	// The fetch moved the namespace refs, so the ref exists iff the sandbox
	// has the branch.
	tip, err := resolveCommit(p.Repo, p.namespaceRef(name, "sandbox/"+name))
	if err != nil {
		return skipped(fmt.Sprintf("integrate skipped: sandbox %q has no branch %q", name, "sandbox/"+name))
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
		if _, err := runGit(p.Repo, "merge", "--ff-only", p.namespaceRef(name, "sandbox/"+name)); err != nil {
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
			return integrateResult{}, fmt.Errorf("refusing to reset branch %q: its tip %s is neither the sandbox's base, a fetched tip, nor the recorded signed tip, so resetting could discard your own commits; integrate by hand with 'git merge %s'", branch, shortSHA(cur), src)
		}
		if _, err := runGit(p.Repo, "reset", "--hard", tip); err != nil {
			return integrateResult{}, err
		}
		log(fmt.Sprintf("Integrated into %s: reset to %s with --force (was %s)", branch, shortSHA(tip), shortSHA(cur)))
		undo := fmt.Sprintf("undo with: git reset --hard %s", shortSHA(cur))
		return integrateResult{runState: true, undo: undo}, nil
	}
	return integrateResult{}, fmt.Errorf("your branch has commits the sandbox does not; integrate by hand (git merge %s) or discard your commits and take the sandbox's chain with 'my-workshop changes pull --force'", src)
}

// forceAllowed reports whether cur is a value that provably cannot be the
// user's own unpublished commits, so a --force reset may discard it: the
// sandbox's recorded base, a tip recorded by a fetch, or the recorded signed
// tip. The recorded signed tip is written by the later --re-sign change.
func forceAllowed(st State, cur string) bool {
	if cur == st.Base {
		return true
	}
	for _, tip := range st.Fetched {
		if cur == tip {
			return true
		}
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
