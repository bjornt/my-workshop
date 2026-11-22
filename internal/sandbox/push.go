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

// hostPrefix is the sandbox-side ref namespace for pushed host refs.
const hostPrefix = "refs/remotes/host/"

// PushOptions selects how Push transfers after the commits land.
type PushOptions struct {
	// Force overwrites existing untracked files whose content or executable
	// bit differs. Patches never overwrite by force: a mismatch always refuses.
	Force bool
}

// Push delivers host refs and then the host's working-tree state (staged
// edits, unstaged edits, and untracked files, in that order). The commit push
// is unchanged (see pushCommits); the working-state step runs only after it
// succeeds. A refused working state fails the command with nothing written in
// the sandbox, but the commits have already been delivered.
func (p *Project) Push(name string, refs []string, opts PushOptions, ws workshop.Workshop, log Logger) error {
	name, pw, err := p.pushCommits(name, refs, ws, log)
	if err != nil {
		return err
	}
	return p.pushState(name, pw, opts.Force, log)
}

// pushCommits delivers host refs — local branches and remote-tracking refs —
// into the sandbox as refs/remotes/host/REF: it creates a bundle from the
// trusted host repository and streams it into the sandbox's workshop, where
// Git receives it, so no sandbox hook or configuration ever runs on the host
// (see docs/adr/0001-isolated-sandbox-clones.md and
// docs/adr/0003-host-commits-pushed-as-bundles.md). Without refs, the
// sandbox's recorded base ref is pushed; pushing it moves the sandbox's
// trusted base to the pushed tip. Nothing outside refs/remotes/host/* changes
// in the sandbox, and nothing in the host repository changes. It returns the
// ready workshop so the working-state step can reuse it, and the resolved
// sandbox name for the step's report.
func (p *Project) pushCommits(name string, refs []string, ws workshop.Workshop, log Logger) (string, workshop.Workshop, error) {
	name, st, tree, err := p.openSandbox(name)
	if err != nil {
		return "", nil, err
	}

	// Choose the refs before anything touches the clone. Without arguments,
	// the base ref is pushed; a sandbox created from a detached HEAD, a tag,
	// or an expression has none.
	if len(refs) == 0 {
		if st.BaseRef == "" {
			return "", nil, fmt.Errorf("sandbox %q has no base ref because it was not created from a branch or a remote-tracking ref; name the refs to push: my-workshop changes push %s REF...", name, name)
		}
		refs = []string{st.BaseRef}
	}

	// Classify every ref in the trusted host repository before anything
	// touches the clone. classifyRef rejects reflog and range syntax such as
	// main@{1}, so only real branches and remote-tracking refs resolve.
	type pushRef struct {
		display string
		full    string
		tip     string
	}
	var pushRefs []pushRef
	var names []string
	seen := make(map[string]bool, len(refs))
	for _, arg := range refs {
		display, full, err := classifyRef(p.Repo, arg)
		if err != nil {
			return "", nil, err
		}
		if seen[display] {
			continue
		}
		seen[display] = true
		tip, err := runGit(p.Repo, "rev-parse", "--verify", "--quiet", "--end-of-options", full+"^{commit}")
		if err != nil {
			return "", nil, fmt.Errorf("no branch or remote-tracking ref named %q in %s", display, p.Repo)
		}
		pushRefs = append(pushRefs, pushRef{display: display, full: full, tip: strings.TrimSpace(tip)})
		names = append(names, display)
	}

	// Warn when a pushed local branch is behind its configured upstream: its
	// tip would move the sandbox's base onto stale history. The host is
	// trusted, so the warning never blocks the push.
	for _, r := range pushRefs {
		if !strings.HasPrefix(r.full, "refs/heads/") {
			continue
		}
		upstream, count, ok := upstreamBehind(p.Repo, r.display)
		if !ok {
			continue
		}
		unit := "commits"
		if count == 1 {
			unit = "commit"
		}
		log(fmt.Sprintf("warning: %s is %d %s behind %s; the sandbox will rebase onto stale history — push %s instead", r.display, count, unit, upstream, upstream))
	}

	pw, err := p.readyWorkshop(name, tree, st, ws)
	if err != nil {
		return "", nil, err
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
			return "", nil, err
		}
		for _, parent := range strings.Fields(parents) {
			if !shaPattern.MatchString(parent) {
				return "", nil, fmt.Errorf("the base commit %s of sandbox %q has an unexpected parent %q", shortSHA(st.Base), name, sanitize(parent))
			}
			swallowed := false
			for _, r := range pushRefs {
				ok, err := isAncestor(p.Repo, r.tip, parent)
				if err != nil {
					return "", nil, err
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

	tmp, err := p.scratchDir("push-" + name + "-")
	if err != nil {
		return "", nil, err
	}
	defer os.RemoveAll(tmp)

	log(fmt.Sprintf("Bundling %s for sandbox %s", strings.Join(names, ", "), name))
	bundlePath := filepath.Join(tmp, "host.bundle")
	args := []string{"bundle", "create", bundlePath}
	for _, r := range pushRefs {
		args = append(args, r.full)
	}
	if len(exclusions) > 0 {
		args = append(args, "--not")
		args = append(args, exclusions...)
	}
	if _, err := runGit(p.Repo, args...); err != nil {
		return "", nil, fmt.Errorf("could not bundle %s from %s: %w", strings.Join(names, ", "), p.Repo, err)
	}

	// The bundle flows from the trusted host repository into the workshop, so
	// the host needs no quarantine or fsck here: only the sandbox's own later
	// fetches are affected if it lies about success.
	f, err := os.Open(bundlePath)
	if err != nil {
		return "", nil, err
	}
	refspecs := make([]string, 0, len(pushRefs))
	for _, r := range pushRefs {
		refspecs = append(refspecs, "+"+r.full+":"+hostPrefix+r.display)
	}
	execErr := pw.ExecFrom(f, io.Discard, append([]string{"sh", "-c", receiveScript, "sh", "/project"}, refspecs...)...)
	closeErr := f.Close()
	if execErr != nil {
		return "", nil, fmt.Errorf("could not deliver branches to sandbox %q: %s", name, sanitize(execErr.Error()))
	}
	if closeErr != nil {
		return "", nil, closeErr
	}

	// Build the report and the new state, then save, so a save failure leaves
	// nothing behind an unrecorded push.
	lines := []string{fmt.Sprintf("Pushed to sandbox %s under %s:", name, hostPrefix)}
	for _, r := range pushRefs {
		short := shortSHA(r.tip)
		var state string
		if prev, pushed := st.Pushed[r.display]; !pushed {
			state = fmt.Sprintf("new, now %s", short)
		} else if prev == r.tip {
			state = fmt.Sprintf("unchanged, at %s", short)
		} else if ok, err := isAncestor(p.Repo, prev, r.tip); err == nil && ok {
			state = fmt.Sprintf("updated, now %s (was %s)", short, shortSHA(prev))
		} else {
			state = fmt.Sprintf("rewritten since the last push, now %s (was %s)", short, shortSHA(prev))
		}
		lines = append(lines, sanitize("  host/"+r.display+": "+state))
	}

	if st.Pushed == nil {
		st.Pushed = make(map[string]string, len(pushRefs))
	}
	for _, r := range pushRefs {
		st.Pushed[r.display] = r.tip
	}
	if st.BaseRef != "" {
		if tip, pushed := st.Pushed[st.BaseRef]; pushed && tip != st.Base {
			old := st.Base
			st.Base = tip
			lines = append(lines, fmt.Sprintf("The base of sandbox %s moved from %s to %s. Every sandbox branch must contain it to be fetched; rebase or merge them onto host/%s inside the workshop.", name, shortSHA(old), shortSHA(tip), st.BaseRef))
		}
	}
	if err := p.save(st); err != nil {
		return "", nil, err
	}

	for _, line := range lines {
		log(line)
	}
	return name, pw, nil
}
