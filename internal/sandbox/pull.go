package sandbox

import (
	"fmt"
	"strings"

	"github.com/bjornt/my-workshop/internal/workshop"
)

// PullOptions selects how Pull integrates.
type PullOptions struct {
	Force       bool // reset a rewritten chain onto the sandbox tip (guarded)
	NoIntegrate bool // fetch only; never move the current branch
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
	name, st, _, err := p.openSandbox(name)
	if err != nil {
		return err
	}
	if err := p.Fetch(name, ws, log); err != nil {
		return err
	}
	return p.integrate(name, st, opts, log)
}

// integrate moves the current branch to the sandbox's main branch when the
// sandbox belongs to it. Every case that does not integrate logs a fetch-only
// note and reports success; only a real Git failure or a refusal is an error.
// src is how the sandbox's main branch is spelled for the user.
func (p *Project) integrate(name string, st State, opts PullOptions, log Logger) error {
	src := displayRef(p.namespaceRef(name, "sandbox/"+name))

	if opts.NoIntegrate {
		log(fmt.Sprintf("integrate skipped (--no-integrate); review with 'git log -p %s'", src))
		return nil
	}
	branch := CurrentBranch(p.Repo)
	if branch == "" {
		log(fmt.Sprintf("integrate skipped: HEAD is detached; integrate by hand with 'git merge %s'", src))
		return nil
	}
	if st.HostBranch == "" {
		log(fmt.Sprintf("integrate skipped: sandbox %q is not tied to a branch; integrate by hand with 'git merge %s'", name, src))
		return nil
	}
	if st.HostBranch != branch {
		log(fmt.Sprintf("integrate skipped: sandbox %q belongs to branch %q, not %q; integrate by hand with 'git merge %s'", name, st.HostBranch, branch, src))
		return nil
	}

	// The fetch moved the namespace refs, so the ref exists iff the sandbox
	// has the branch.
	tip, err := resolveCommit(p.Repo, p.namespaceRef(name, "sandbox/"+name))
	if err != nil {
		log(fmt.Sprintf("integrate skipped: sandbox %q has no branch %q", name, "sandbox/"+name))
		return nil
	}
	out, err := runGit(p.Repo, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return err
	}
	cur := strings.TrimSpace(out)

	if cur == tip {
		log(fmt.Sprintf("Integrated into %s: already up to date", branch))
		return nil
	}
	ff, err := isAncestor(p.Repo, cur, tip)
	if err != nil {
		return err
	}
	if ff {
		if _, err := runGit(p.Repo, "merge", "--ff-only", p.namespaceRef(name, "sandbox/"+name)); err != nil {
			return err
		}
		count, err := runGit(p.Repo, "rev-list", "--count", cur+".."+tip)
		if err != nil {
			return err
		}
		log(fmt.Sprintf("Integrated into %s: fast-forwarded to %s (%s)", branch, shortSHA(tip), commitCount(strings.TrimSpace(count))))
		log(fmt.Sprintf("undo with: git reset --hard %s", shortSHA(cur)))
		return nil
	}
	if opts.Force {
		if !forceAllowed(st, cur) {
			return fmt.Errorf("refusing to reset branch %q: its tip %s is neither the sandbox's base, a fetched tip, nor the recorded signed tip, so resetting could discard your own commits; integrate by hand with 'git merge %s'", branch, shortSHA(cur), src)
		}
		if _, err := runGit(p.Repo, "reset", "--hard", tip); err != nil {
			return err
		}
		log(fmt.Sprintf("Integrated into %s: reset to %s with --force (was %s)", branch, shortSHA(tip), shortSHA(cur)))
		log(fmt.Sprintf("undo with: git reset --hard %s", shortSHA(cur)))
		return nil
	}
	return fmt.Errorf("your branch has commits the sandbox does not; integrate by hand (git merge %s) or discard your commits and take the sandbox's chain with 'my-workshop changes pull --force'", src)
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
