package sandbox

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/bjornt/my-workshop/internal/workshop"
)

// receiveScript runs inside the workshop as
// `sh -c receiveScript sh DIR REFSPEC...`. It saves the bundle arriving on
// stdin to a temporary file and fetches the refspecs from it, so only
// refs/remotes/host/* move in the sandbox. git fetch is deliberately not
// exec'd: the EXIT trap must run to remove the file, and set -e keeps
// git's exit status (verified with dash and bash).
const receiveScript = `set -eu; cd "$1"; shift; t=$(mktemp); trap 'rm -f "$t"' EXIT; cat > "$t"; ` +
	`git fetch --quiet --atomic --no-tags --no-write-fetch-head "$t" "$@"`

// hostPrefix is the sandbox-side ref namespace for pushed host branches.
const hostPrefix = "refs/remotes/host/"

// Push delivers host branches into the sandbox as refs/remotes/host/BRANCH:
// it creates a bundle from the trusted host repository and streams it into
// the sandbox's workshop, where Git receives it, so no sandbox hook or
// configuration ever runs on the host (see
// docs/adr/0001-isolated-sandbox-clones.md and
// docs/adr/0003-host-commits-pushed-as-bundles.md). Without branches, the
// sandbox's recorded base branch is pushed; pushing it moves the sandbox's
// trusted base to the pushed tip. Nothing outside refs/remotes/host/* changes
// in the sandbox, and nothing in the host repository changes.
func (p *Project) Push(name string, branches []string, ws workshop.Workshop, log Logger) error {
	name, err := p.resolveName(name)
	if err != nil {
		return err
	}
	st, err := p.load(name)
	if err != nil {
		return err
	}
	tree := p.TreeDir(name)
	if _, err := os.Lstat(tree); err != nil {
		return fmt.Errorf("sandbox %q has no directory at %s; delete it with 'my-workshop sandbox delete %s'", name, tree, name)
	}

	// Choose the branches before anything touches the clone. Without
	// arguments, the base branch is pushed; a sandbox created from a detached
	// HEAD, a tag, or an expression has none.
	if len(branches) == 0 {
		if st.BaseBranch == "" {
			return fmt.Errorf("sandbox %q has no base branch because it was not created from a branch; name the branches to push: my-workshop git push %s BRANCH...", name, name)
		}
		branches = []string{st.BaseBranch}
	}
	var branchNames []string
	seen := make(map[string]bool, len(branches))
	for _, b := range branches {
		b = strings.TrimPrefix(b, "refs/heads/")
		if seen[b] {
			continue
		}
		seen[b] = true
		branchNames = append(branchNames, b)
	}

	// Resolve every branch in the trusted host repository before anything
	// touches the clone. check-ref-format rejects reflog and range syntax
	// such as main@{1}, so only real branch names resolve.
	heads := make([]head, 0, len(branchNames))
	for _, b := range branchNames {
		ref := "refs/heads/" + b
		if _, err := runGit(p.Repo, "check-ref-format", ref); err != nil {
			return fmt.Errorf("no branch named %q in %s", b, p.Repo)
		}
		tip, err := runGit(p.Repo, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
		if err != nil {
			return fmt.Errorf("no branch named %q in %s", b, p.Repo)
		}
		heads = append(heads, head{Branch: b, Tip: strings.TrimSpace(tip)})
	}

	if err := restoreDefinition(tree, st.Definition, p.trustedDefinition(name)); err != nil {
		return err
	}
	pw := ws.ForProject(tree)
	status, err := pw.Status()
	if err != nil {
		return fmt.Errorf("cannot determine the workshop status of sandbox %q: %w", name, err)
	}
	if status != "Ready" {
		return fmt.Errorf("the workshop of sandbox %q is %s; start it with 'workshop start --project %s' and retry", name, status, tree)
	}

	// Exclusions: the base's parents, whose history the sandbox received at
	// creation, keep the bundle incremental. Git silently omits a ref whose
	// tip is reachable from an exclusion, so a parent that would swallow one
	// of the pushed tips — for example a branch sitting exactly at the
	// parent — is dropped, at the cost of a larger bundle.
	var exclusions []string
	if hasCommit(p.Repo, st.Base) {
		parents, err := runGit(p.Repo, "rev-parse", st.Base+"^@")
		if err != nil {
			return err
		}
		for _, parent := range strings.Fields(parents) {
			if !shaPattern.MatchString(parent) {
				return fmt.Errorf("the base commit %s of sandbox %q has an unexpected parent %q", shortSHA(st.Base), name, sanitize(parent))
			}
			swallowed := false
			for _, h := range heads {
				ok, err := isAncestor(p.Repo, h.Tip, parent)
				if err != nil {
					return err
				}
				if ok {
					swallowed = true
					break
				}
			}
			if !swallowed {
				exclusions = append(exclusions, parent)
			}
		}
	}

	// Scratch space lives in the data directory, never inside the clone.
	if err := os.MkdirAll(filepath.Join(p.Dir, "tmp"), 0o700); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(filepath.Join(p.Dir, "tmp"), "push-"+name+"-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	log(fmt.Sprintf("Bundling %s for sandbox %s", strings.Join(branchNames, ", "), name))
	bundlePath := filepath.Join(tmp, "host.bundle")
	args := []string{"bundle", "create", bundlePath}
	for _, h := range heads {
		args = append(args, "refs/heads/"+h.Branch)
	}
	if len(exclusions) > 0 {
		args = append(args, "--not")
		args = append(args, exclusions...)
	}
	if _, err := runGit(p.Repo, args...); err != nil {
		return fmt.Errorf("could not bundle %s from %s: %w", strings.Join(branchNames, ", "), p.Repo, err)
	}

	// The bundle flows from the trusted host repository into the workshop, so
	// the host needs no quarantine or fsck here: only the sandbox's own later
	// fetches are affected if it lies about success.
	f, err := os.Open(bundlePath)
	if err != nil {
		return err
	}
	refspecs := make([]string, 0, len(heads))
	for _, h := range heads {
		refspecs = append(refspecs, "+refs/heads/"+h.Branch+":"+hostPrefix+h.Branch)
	}
	execErr := pw.ExecFrom(f, io.Discard, append([]string{"sh", "-c", receiveScript, "sh", "/project"}, refspecs...)...)
	closeErr := f.Close()
	if execErr != nil {
		return fmt.Errorf("could not deliver branches to sandbox %q: %s", name, sanitize(execErr.Error()))
	}
	if closeErr != nil {
		return closeErr
	}

	// Build the report and the new state, then save, so a save failure leaves
	// nothing behind an unrecorded push.
	lines := []string{fmt.Sprintf("Pushed to sandbox %s under %s:", name, hostPrefix)}
	for _, h := range heads {
		short := shortSHA(h.Tip)
		var state string
		if prev, pushed := st.Pushed[h.Branch]; !pushed {
			state = fmt.Sprintf("new, now %s", short)
		} else if prev == h.Tip {
			state = fmt.Sprintf("unchanged, at %s", short)
		} else if ok, err := isAncestor(p.Repo, prev, h.Tip); err == nil && ok {
			state = fmt.Sprintf("updated, now %s (was %s)", short, shortSHA(prev))
		} else {
			state = fmt.Sprintf("rewritten since the last push, now %s (was %s)", short, shortSHA(prev))
		}
		lines = append(lines, sanitize("  host/"+h.Branch+": "+state))
	}

	if st.Pushed == nil {
		st.Pushed = make(map[string]string, len(heads))
	}
	for _, h := range heads {
		st.Pushed[h.Branch] = h.Tip
	}
	if st.BaseBranch != "" {
		if tip, pushed := st.Pushed[st.BaseBranch]; pushed && tip != st.Base {
			old := st.Base
			st.Base = tip
			lines = append(lines, fmt.Sprintf("The base of sandbox %s moved from %s to %s. Every sandbox branch must contain it to be fetched; rebase or merge them onto host/%s inside the workshop.", name, shortSHA(old), shortSHA(tip), st.BaseBranch))
		}
	}
	if err := p.save(st); err != nil {
		return err
	}

	for _, line := range lines {
		log(line)
	}
	return nil
}
