package sandbox

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/bjornt/my-workshop/internal/workshop"
)

// bundleScript runs inside the workshop as `sh -c bundleScript sh DIR EXCLUDE...`.
// It writes a bundle of every local branch to stdout. Commits named in
// EXCLUDE that exist in the sandbox become bundle prerequisites, so history
// the host already has is not transferred. When that would leave nothing to
// bundle, it bundles the full history instead: `git bundle create` writes a
// partial header before refusing an empty bundle, so the choice is made first.
const bundleScript = `set -eu; cd "$1"; shift; ` +
	`if [ -z "$(git for-each-ref --count=1 refs/heads/)" ]; then echo "the sandbox has no branches" >&2; exit 3; fi; ` +
	`not=; for c in "$@"; do if git cat-file -e "$c^{commit}" 2>/dev/null; then not="$not $c"; fi; done; ` +
	`if [ -n "$not" ] && [ -n "$(git rev-list -n 1 --branches --not $not)" ]; then exec git bundle create - --branches --not $not; fi; ` +
	`exec git bundle create - --branches`

// logFormat is the `git log` format parseLog expects; \x1f separates fields.
const logFormat = "%H%x1f%P%x1f%an%x1f%ae%x1f%cn%x1f%ce%x1f%s"

// shaPattern matches a full SHA-1 or SHA-256 object id. Arguments computed on
// the host must match it before they reach the bundle script, whose `$not`
// is word-split by the shell.
var shaPattern = regexp.MustCompile("^([0-9a-f]{40}|[0-9a-f]{64})$")

// headLine matches one line of
// `git for-each-ref --format="%(objectname) %(refname)" refs/heads/`.
var headLine = regexp.MustCompile("^([0-9a-f]{40}|[0-9a-f]{64}) refs/heads/(.+)$")

// head is one sandbox branch listed by for-each-ref.
type head struct {
	Branch string
	Tip    string
}

// parseHeads parses for-each-ref output into branch/tip pairs.
func parseHeads(out string) ([]head, error) {
	var heads []head
	for _, line := range strings.Split(out, "\n") {
		if line == "" {
			continue
		}
		m := headLine.FindStringSubmatch(line)
		if m == nil {
			return nil, fmt.Errorf("unexpected branch listing line %q", sanitize(line))
		}
		heads = append(heads, head{Branch: m[2], Tip: m[1]})
	}
	return heads, nil
}

// sanitize makes sandbox-provided text safe to print: every control rune
// except newline and tab becomes '?'. Invalid UTF-8 already maps to U+FFFD
// through strings.Map.
func sanitize(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return r
		case unicode.IsControl(r):
			return '?'
		}
		return r
	}, s)
}

// commitInfo is one commit parsed from logFormat output.
type commitInfo struct {
	SHA            string
	Parents        int
	AuthorName     string
	AuthorEmail    string
	CommitterName  string
	CommitterEmail string
	Subject        string
}

// parseLog parses logFormat output, one commit per line with fields separated
// by \x1f. Lines with any other shape are skipped.
func parseLog(out string) []commitInfo {
	var commits []commitInfo
	for _, line := range strings.Split(out, "\n") {
		if line == "" {
			continue
		}
		f := strings.Split(line, "\x1f")
		if len(f) != 7 {
			continue
		}
		commits = append(commits, commitInfo{
			SHA:            f[0],
			Parents:        len(strings.Fields(f[1])),
			AuthorName:     f[2],
			AuthorEmail:    f[3],
			CommitterName:  f[4],
			CommitterEmail: f[5],
			Subject:        f[6],
		})
	}
	return commits
}

// userEmail returns repo's user.email, or "" when it is not set.
func userEmail(repo string) string {
	out, err := runGit(repo, "config", "user.email")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// commitFlags returns the flags the fetch report and info print after a
// commit subject: " [merge]" for more than one parent, and the author and
// committer when their email differs from email (case-insensitively).
// With email "" only the merge flag is returned. The result is not
// sanitized.
func commitFlags(c commitInfo, email string) string {
	flags := ""
	if c.Parents > 1 {
		flags += " [merge]"
	}
	if email != "" && !strings.EqualFold(c.AuthorEmail, email) {
		flags += " [author: " + c.AuthorName + " <" + c.AuthorEmail + ">]"
	}
	if email != "" && !strings.EqualFold(c.CommitterEmail, email) {
		flags += " [committer: " + c.CommitterName + " <" + c.CommitterEmail + ">]"
	}
	return flags
}

// openSandbox resolves name (the branch's sandbox when on a branch, or the
// active one when detached, when empty), loads its state, and requires its
// clone directory to exist.
func (p *Project) openSandbox(name string) (string, State, string, error) {
	name, err := p.ResolveName(name)
	if err != nil {
		return "", State{}, "", err
	}
	st, err := p.load(name)
	if err != nil {
		return "", State{}, "", err
	}
	tree := p.TreeDir(name)
	if _, err := os.Lstat(tree); err != nil {
		return "", State{}, "", fmt.Errorf("sandbox %q has no directory at %s; delete it with 'my-workshop sandbox delete %s'", name, tree, name)
	}
	return name, st, tree, nil
}

// readyWorkshop restores the sandbox's trusted definition and returns its
// project-scoped workshop, which must be Ready. It never starts it.
func (p *Project) readyWorkshop(name, tree string, st State, ws workshop.Workshop) (workshop.Workshop, error) {
	if err := restoreDefinition(tree, st.Definition, p.trustedDefinition(name)); err != nil {
		return nil, err
	}
	pw := ws.ForProject(tree)
	status, err := pw.Status()
	if err != nil {
		return nil, fmt.Errorf("cannot determine the workshop status of sandbox %q: %w", name, err)
	}
	if status != "Ready" {
		return nil, fmt.Errorf("the workshop of sandbox %q is %s; start it with 'workshop start --project %s' and retry", name, status, tree)
	}
	return pw, nil
}

// scratchDir creates a temporary directory under the project's tmp/
// directory, which lives in the data directory and never inside a clone.
func (p *Project) scratchDir(prefix string) (string, error) {
	if err := os.MkdirAll(filepath.Join(p.Dir, "tmp"), 0o700); err != nil {
		return "", err
	}
	return os.MkdirTemp(filepath.Join(p.Dir, "tmp"), prefix)
}

// Fetch brings every local branch of the named sandbox into its escrow, after
// verifying the transferred objects and each branch's history, and captures
// the sandbox's working state into the escrow and the sandbox's state
// directory (see docs/adr/0010-working-state-captured-at-fetch.md). Commits
// leave the sandbox as a Git bundle created inside its workshop and streamed
// over `workshop exec`; the host never runs Git against the clone (see
// docs/adr/0001-isolated-sandbox-clones.md,
// docs/adr/0002-verified-bundle-fetch.md and
// docs/adr/0009-escrow-repository.md). The user's repository gains no ref.
// Fetches that reach the transfer stage record their outcome in the state's
// LastFetch.
func (p *Project) Fetch(name string, ws workshop.Workshop, log Logger) error {
	name, st, tree, err := p.openSandbox(name)
	if err != nil {
		return err
	}
	pw, err := p.readyWorkshop(name, tree, st, ws)
	if err != nil {
		return err
	}

	// Host checks against the trusted repository.
	if !hasCommit(p.Repo, st.Base) {
		return fmt.Errorf("the base commit %s of sandbox %q no longer exists in %s", shortSHA(st.Base), name, p.Repo)
	}
	parents, err := runGit(p.Repo, "rev-parse", st.Base+"^@")
	if err != nil {
		return err
	}
	var exclusions []string
	for _, parent := range strings.Fields(parents) {
		if !shaPattern.MatchString(parent) {
			return fmt.Errorf("the base commit %s of sandbox %q has an unexpected parent %q", shortSHA(st.Base), name, sanitize(parent))
		}
		exclusions = append(exclusions, parent)
	}
	objFmt, err := runGit(p.Repo, "rev-parse", "--show-object-format")
	if err != nil {
		return err
	}
	objFmt = strings.TrimSpace(objFmt)

	esc, err := p.ensureEscrow(name, st.Base)
	if err != nil {
		return err
	}

	if err := p.fetchBundle(name, st, pw, exclusions, objFmt, esc, log); err != nil {
		return p.recordFailedFetch(name, err)
	}
	return nil
}

// fetchBundle transfers, verifies, and records the sandbox's branches into the
// escrow once Fetch's preconditions hold, and captures the sandbox's working
// state into the escrow and the sandbox's state directory (ADR 0010). It
// records the sandbox's fingerprint first, so 'changes exec' can tell whether
// the escrow is still current (ADR 0012). Its errors are recorded as the last
// fetch outcome.
func (p *Project) fetchBundle(name string, st State, pw workshop.Workshop, exclusions []string, objFmt, esc string, log Logger) error {
	tmp, err := p.scratchDir("fetch-" + name + "-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	fingerprint, err := sandboxFingerprint(pw)
	if err != nil {
		return fmt.Errorf("could not read the state of sandbox %q: %s", name, sanitize(err.Error()))
	}

	// Bundle the sandbox's branches inside its workshop.
	log(fmt.Sprintf("Bundling the branches of sandbox %s inside its workshop", name))
	bundlePath := filepath.Join(tmp, "sandbox.bundle")
	f, err := os.Create(bundlePath)
	if err != nil {
		return err
	}
	bundleErr := pw.ExecTo(f, append([]string{"sh", "-c", bundleScript, "sh", "/project"}, exclusions...)...)
	closeErr := f.Close()
	if bundleErr != nil {
		return fmt.Errorf("could not create a bundle in sandbox %q: %s", name, sanitize(bundleErr.Error()))
	}
	if closeErr != nil {
		return closeErr
	}

	// Unpack the untrusted bundle into a scratch quarantine repository that
	// borrows the escrow's objects, and only fetch from there: Git before 2.46
	// skips fsck when fetching from a bundle file, but not from a repository.
	q := filepath.Join(tmp, "quarantine.git")
	if _, err := runGit("", "-c", "core.hooksPath=/dev/null", "init", "--quiet", "--bare", "--object-format="+objFmt, q); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(q, "objects", "info"), 0o700); err != nil {
		return err
	}
	alternates := filepath.Join(q, "objects", "info", "alternates")
	if err := os.WriteFile(alternates, []byte(filepath.Join(esc, ".git", "objects")+"\n"), 0o600); err != nil {
		return err
	}
	// The quarantine is my-workshop's own scratch repository: disable the
	// user's global hooks so the untrusted bundle never runs them.
	if _, err := runGit(q, "-c", "core.hooksPath=/dev/null", "fetch", "--quiet", "--no-tags", "--no-write-fetch-head", bundlePath, "+refs/heads/*:refs/heads/*"); err != nil {
		return fmt.Errorf("sandbox %q sent a bundle that could not be read: %s", name, sanitize(err.Error()))
	}
	out, err := runGit(q, "for-each-ref", "--format=%(objectname) %(refname)", "refs/heads/")
	if err != nil {
		return err
	}
	heads, err := parseHeads(out)
	if err != nil {
		return err
	}
	if len(heads) == 0 {
		return fmt.Errorf("could not create a bundle in sandbox %q: the sandbox has no branches", name)
	}

	// Fetch the objects from the quarantine into the escrow with fsck forced
	// on, whatever the host's Git version.
	args := []string{"-c", "fetch.fsckObjects=true", "-c", "transfer.fsckObjects=true",
		"fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "--no-recurse-submodules", q}
	for _, h := range heads {
		args = append(args, "refs/heads/"+h.Branch)
	}
	if _, err := runGit(esc, args...); err != nil {
		return fmt.Errorf("objects from sandbox %q failed verification: %s", name, sanitize(err.Error()))
	}

	// Every branch must still contain the base commit; otherwise all-or-nothing.
	var dropped []head
	for _, h := range heads {
		ok, err := isAncestor(esc, st.Base, h.Tip)
		if err != nil {
			return err
		}
		if !ok {
			dropped = append(dropped, h)
		}
	}
	if len(dropped) > 0 {
		var b strings.Builder
		fmt.Fprintf(&b, "sandbox %q was not fetched: these branches do not contain its base commit %s:", name, shortSHA(st.Base))
		for _, h := range dropped {
			fmt.Fprintf(&b, "\n  %s (%s)", sanitize(h.Branch), shortSHA(h.Tip))
		}
		// The base is the tip recorded by the last push of the base ref:
		// the rejection most likely means the sandbox has not integrated the
		// latest push yet.
		if st.BaseRef != "" && st.Pushed[st.BaseRef] == st.Base {
			fmt.Fprintf(&b, "\nTheir history was rewritten, the base was dropped, or they do not include the latest push of %s: rebase or merge them onto host/%s inside the workshop. Nothing was changed in %s.", st.BaseRef, st.BaseRef, p.Repo)
		} else {
			fmt.Fprintf(&b, "\nTheir history was rewritten or the base was dropped. Inspect them inside the workshop; nothing was changed in %s.", p.Repo)
		}
		return errors.New(b.String())
	}

	email := userEmail(p.Repo)

	// Build the report before moving any ref, so a git log failure aborts the
	// fetch with nothing changed.
	lines := []string{fmt.Sprintf("Fetched sandbox %s (base %s) into its escrow %s:", name, shortSHA(st.Base), esc)}
	current := make(map[string]bool, len(heads))
	for _, h := range heads {
		current[h.Branch] = true
		out, err := runGit(esc, "-c", "log.showSignature=false", "log", "--no-color", "--format="+logFormat, st.Base+".."+h.Tip)
		if err != nil {
			return err
		}
		commits := parseLog(out)
		var state string
		prev, seen := st.Fetched[h.Branch]
		switch {
		case !seen:
			state = "new"
		case prev == h.Tip:
			state = "unchanged"
		default:
			if ok, err := isAncestor(esc, prev, h.Tip); err == nil && ok {
				state = "updated"
			} else {
				state = fmt.Sprintf("rewritten since the last fetch (was %s)", shortSHA(prev))
			}
		}
		count := fmt.Sprintf("%d commits since the base", len(commits))
		if len(commits) == 0 {
			count = "no commits since the base"
		} else if len(commits) == 1 {
			count = "1 commit since the base"
		}
		lines = append(lines, sanitize("  "+h.Branch+": "+state+", "+count))
		if strings.HasPrefix(state, "rewritten") {
			lines = append(lines, "    compare with: git -C "+shellQuote(esc)+" range-diff "+shortSHA(prev)+"..."+shortSHA(h.Tip))
		}
		for _, c := range commits {
			flags := commitFlags(c, email)
			lines = append(lines, sanitize("    "+shortSHA(c.SHA)+" "+c.Subject+flags))
		}
	}
	kept := make([]string, 0, len(st.Fetched))
	for branch := range st.Fetched {
		if !current[branch] {
			kept = append(kept, branch)
		}
	}
	sort.Strings(kept)
	for _, branch := range kept {
		lines = append(lines, sanitize("  "+branch+": no longer in the sandbox; kept in the escrow at "+shortSHA(st.Fetched[branch])))
	}
	if email == "" {
		lines = append(lines, "Note: user.email is not set in "+p.Repo+", so commit authors and committers were not checked.")
	}

	// Capture the working state before any ref moves: a capture failure
	// leaves the escrow unchanged (ADR 0010).
	snap, err := p.captureWorkingState(name, pw, objFmt, tmp)
	if err != nil {
		return err
	}

	// Move the refs in one atomic transaction.
	var input strings.Builder
	for _, h := range heads {
		input.WriteString("update refs/heads/" + h.Branch + " " + h.Tip + "\n")
	}
	input.WriteString("update " + escrowBaseRef + " " + st.Base + "\n")
	if _, err := runGitInput(esc, input.String(), "update-ref", "-m", "my-workshop: fetch from sandbox "+name, "--stdin"); err != nil {
		return fmt.Errorf("could not update the escrow %s: %s", esc, sanitize(err.Error()))
	}

	if note, err := p.checkoutEscrow(esc, name, st.Base, current); err != nil {
		return err
	} else if note != "" {
		lines = append(lines, note)
	}

	// The escrow mirrors the sandbox's uncommitted state under the pull's
	// rules, and the captured files are recorded for the pull's own
	// working-state step (ADR 0010).
	stateLines, err := p.applyWorkingStateToEscrow(esc, name, snap, objFmt, tmp)
	if err != nil {
		return err
	}
	lines = append(lines, stateLines...)
	if err := p.storeWorkingState(name, snap); err != nil {
		return err
	}

	if st.Fetched == nil {
		st.Fetched = make(map[string]string, len(heads))
	}
	for _, h := range heads {
		st.Fetched[h.Branch] = h.Tip
	}
	st.Fingerprint = fingerprint
	st.LastFetch = &FetchResult{At: time.Now().UTC()}
	if err := p.save(st); err != nil {
		return err
	}

	for _, line := range lines {
		log(line)
	}
	return nil
}

// recordFailedFetch records fetchErr as the sandbox's last fetch outcome
// and returns it. Only the outcome changes: refs, the base, and fetched
// tips stay as they were.
func (p *Project) recordFailedFetch(name string, fetchErr error) error {
	st, err := p.load(name)
	if err == nil {
		st.LastFetch = &FetchResult{At: time.Now().UTC(), Error: fetchErr.Error()}
		err = p.save(st)
	}
	if err != nil {
		return fmt.Errorf("%w\n(the failed fetch could not be recorded for 'my-workshop status': %v)", fetchErr, err)
	}
	return fetchErr
}
