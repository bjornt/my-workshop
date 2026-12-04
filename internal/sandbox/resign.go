package sandbox

import (
	"errors"
	"fmt"
	"strings"
)

// reSignPreflight runs the checks that must fail before the fetch when
// --re-sign is requested: a signing key must be configured, and the sandbox's
// branch must be the checked-out branch. It returns the branch name.
func (p *Project) reSignPreflight(name string, st State) (string, error) {
	out, err := runGit(p.Repo, "config", "user.signingkey")
	if err != nil || strings.TrimSpace(out) == "" {
		return "", errors.New("re-signing needs a signing key: set user.signingkey (and commit.gpgsign if you want your own commits signed)")
	}
	branch := CurrentBranch(p.Repo)
	if branch == "" {
		return "", errors.New("--re-sign needs the sandbox's branch checked out: HEAD is detached")
	}
	if st.HostBranch == "" {
		return "", fmt.Errorf("--re-sign integrates into the sandbox's branch: sandbox %q is not tied to a branch; pull without --re-sign and integrate by hand", name)
	}
	if st.HostBranch != branch {
		return "", fmt.Errorf("--re-sign integrates into the sandbox's branch: sandbox %q belongs to branch %q, not %q; run it from that branch or pull without --re-sign", name, st.HostBranch, branch)
	}
	return branch, nil
}

// reSignIntegrate replaces integrate when --re-sign is requested. It imports
// the sandbox's main branch from the escrow, refuses merge commits and unsafe
// branch tips, builds a signed chain from the sandbox's commits, moves the
// branch to the signed tip, and records it.
func (p *Project) reSignIntegrate(name, branch string, st State, opts PullOptions, log Logger) (integrateResult, error) {
	// 1. Import the sandbox main tip from the escrow.
	tip, err := p.importEscrowBranch(name, "sandbox/"+name)
	if err != nil {
		if errors.Is(err, errNoEscrowBranch) {
			return integrateResult{}, fmt.Errorf("--re-sign needs the sandbox's main branch: sandbox %q has no branch %q", name, "sandbox/"+name)
		}
		return integrateResult{}, err
	}

	// 2. Merge check.
	merges, err := runGit(p.Repo, "rev-list", "--merges", st.Base+".."+tip)
	if err != nil {
		return integrateResult{}, err
	}
	if strings.TrimSpace(merges) != "" {
		return integrateResult{}, fmt.Errorf("refusing to re-sign: the chain %s..%s contains merge commits; re-sign by hand:\n  git checkout -B re-sign %s\n  git rebase -S --force-rebase --rebase-merges --onto %s %s re-sign\n  git checkout %s && git reset --hard re-sign", shortSHA(st.Base), shortSHA(tip), shortSHA(tip), shortSHA(st.Base), shortSHA(st.Base), branch)
	}

	// 3. Guard.
	curOut, err := runGit(p.Repo, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return integrateResult{}, err
	}
	cur := strings.TrimSpace(curOut)
	if cur != st.Base && (st.SignedTip == "" || cur != st.SignedTip) {
		return integrateResult{}, fmt.Errorf("refusing to re-sign branch %q: its tip %s is neither the sandbox's base nor the recorded signed tip, so moving it could discard your own commits; re-sign by hand:\n  git checkout -B re-sign %s\n  git rebase -S --force-rebase --onto %s %s re-sign\n  git checkout %s && git reset --hard re-sign", branch, shortSHA(cur), shortSHA(tip), shortSHA(st.Base), shortSHA(st.Base), branch)
	}

	// 4. Empty chain.
	if tip == st.Base {
		if cur == st.Base {
			log(fmt.Sprintf("Integrated into %s: already up to date", branch))
			return integrateResult{runState: true}, nil
		}
		if _, err := runGit(p.Repo, "reset", "--hard", st.Base); err != nil {
			return integrateResult{}, err
		}
		log(fmt.Sprintf("Integrated into %s: reset to %s with --re-sign (was %s)", branch, shortSHA(st.Base), shortSHA(cur)))
		undo := fmt.Sprintf("undo with: git reset --hard %s", shortSHA(cur))
		newSt, err := p.load(name)
		if err != nil {
			return integrateResult{}, err
		}
		newSt.SignedTip = ""
		newSt.SignedFrom = ""
		if err := p.save(newSt); err != nil {
			return integrateResult{}, err
		}
		return integrateResult{runState: true, undo: undo}, nil
	}

	// 5. Build the signed chain.
	scratch := "my-workshop/re-sign-" + name
	cleanup := func() {
		runGit(p.Repo, "rebase", "--abort")
		runGit(p.Repo, "checkout", branch)
		runGit(p.Repo, "branch", "-D", scratch)
	}
	if _, err := runGit(p.Repo, "checkout", "-B", scratch, tip); err != nil {
		cleanup()
		return integrateResult{}, err
	}
	if _, err := runGit(p.Repo, "rebase", "-S", "--force-rebase", "--onto", st.Base, st.Base, scratch); err != nil {
		cleanup()
		return integrateResult{}, err
	}
	signedTipOut, err := runGit(p.Repo, "rev-parse", scratch)
	if err != nil {
		cleanup()
		return integrateResult{}, err
	}
	signedTip := strings.TrimSpace(signedTipOut)
	if _, err := runGit(p.Repo, "checkout", branch); err != nil {
		cleanup()
		return integrateResult{}, err
	}
	if _, err := runGit(p.Repo, "branch", "-D", scratch); err != nil {
		cleanup()
		return integrateResult{}, err
	}
	count, err := runGit(p.Repo, "rev-list", "--count", st.Base+".."+tip)
	if err != nil {
		return integrateResult{}, err
	}
	log(fmt.Sprintf("Re-signed %s onto %s (author preserved; committer and signature yours)", commitCount(strings.TrimSpace(count)), shortSHA(st.Base)))

	// 6. Move the branch.
	if _, err := runGit(p.Repo, "reset", "--hard", signedTip); err != nil {
		return integrateResult{}, err
	}
	log(fmt.Sprintf("Integrated into %s: reset to %s with --re-sign (was %s)", branch, shortSHA(signedTip), shortSHA(cur)))
	undo := fmt.Sprintf("undo with: git reset --hard %s", shortSHA(cur))

	// 7. Record the signed tip.
	newSt, err := p.load(name)
	if err != nil {
		return integrateResult{}, err
	}
	newSt.SignedTip = signedTip
	newSt.SignedFrom = tip
	if err := p.save(newSt); err != nil {
		return integrateResult{}, err
	}
	return integrateResult{runState: true, undo: undo}, nil
}
