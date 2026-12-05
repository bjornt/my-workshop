package sandbox

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/bjornt/my-workshop/internal/workshop"
)

// escrowBaseRef is the escrow ref that holds the sandbox's trusted base; it
// is the upstream of the escrow's sandbox/NAME branch.
const escrowBaseRef = "refs/my-workshop/base"

// EscrowDir returns the escrow repository of a sandbox. The path is
// derived, never stored. The escrow is created by the first fetch.
func (p *Project) EscrowDir(name string) string {
	return filepath.Join(p.stateDir(name), "escrow")
}

// shellQuote single-quotes s for a POSIX shell, escaping embedded quotes.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// escrowLogFormat is the git log format escrowReport parses; \x1f
// separates the fields and %s is single-line.
const escrowLogFormat = "%H%x1f%P%x1f%an%x1f%ae%x1f%cn%x1f%ce%x1f%G?%x1f%GS%x1f%s"

// escrowReport reads the sandbox's escrow on the host. It returns nil, ""
// when the escrow does not exist yet. On a read failure it returns the
// report with no branches and the sanitized error. It never writes.
func (p *Project) escrowReport(name string, st State) (*EscrowReport, string) {
	esc := p.EscrowDir(name)
	_, statErr := os.Lstat(filepath.Join(esc, ".git"))
	if statErr != nil {
		if os.IsNotExist(statErr) {
			return nil, ""
		}
		return &EscrowReport{Path: esc, QuotedPath: shellQuote(esc)}, sanitize(statErr.Error())
	}
	r := &EscrowReport{Path: esc, QuotedPath: shellQuote(esc)}
	fail := func(err error) (*EscrowReport, string) {
		r.Branches = nil
		return r, sanitize(err.Error())
	}

	out, err := runGit(esc, "rev-parse", "--verify", "--quiet", escrowBaseRef+"^{commit}")
	if err != nil {
		r.Base = st.Base
	} else {
		r.Base = strings.TrimSpace(out)
	}

	out, err = runGit(esc, "for-each-ref", "--format=%(objectname) %(refname)", "refs/heads/")
	if err != nil {
		return fail(err)
	}
	heads, err := parseHeads(out)
	if err != nil {
		return fail(err)
	}
	main := "sandbox/" + name
	sort.SliceStable(heads, func(i, j int) bool {
		return heads[i].Branch == main && heads[j].Branch != main
	})

	email := userEmail(p.Repo)
	objects := filepath.Join(esc, ".git", "objects")
	for _, h := range heads {
		out, err := runGit(esc, "rev-list", "--count", r.Base+".."+h.Tip)
		if err != nil {
			return fail(err)
		}
		count, err := strconv.Atoi(strings.TrimSpace(out))
		if err != nil {
			return fail(err)
		}
		b := EscrowBranch{Name: sanitize(h.Branch), Tip: h.Tip, Count: count}
		if count > 0 {
			b.Integrated = p.integrated(name, st, h.Tip)
			out, err := runGitWithObjects(p.Repo, objects,
				"-c", "log.showSignature=false", "log", "--no-color",
				"-n", strconv.Itoa(maxEscrowCommits),
				"--format="+escrowLogFormat, r.Base+".."+h.Tip)
			if err != nil {
				return fail(err)
			}
			for _, line := range strings.Split(out, "\n") {
				if line == "" {
					continue
				}
				f := strings.Split(line, "\x1f")
				if len(f) != 9 {
					continue
				}
				c := commitInfo{
					SHA:            f[0],
					Parents:        len(strings.Fields(f[1])),
					AuthorName:     f[2],
					AuthorEmail:    f[3],
					CommitterName:  f[4],
					CommitterEmail: f[5],
					Subject:        f[8],
				}
				b.Commits = append(b.Commits, EscrowCommit{
					SHA:       f[0],
					Subject:   sanitize(f[8]),
					Flags:     sanitize(commitFlags(c, email)),
					Signature: f[6],
					Signer:    sanitize(f[7]),
				})
			}
		}
		r.Branches = append(r.Branches, b)
	}
	return r, ""
}

// ensureEscrow returns the sandbox's escrow, creating it from the host
// repository when it does not exist, and makes sure it has the base
// commit. The escrow is written only by my-workshop: its hooks and file
// system monitor are disabled and fetches into it check objects.
func (p *Project) ensureEscrow(name, base string) (string, error) {
	esc := p.EscrowDir(name)
	_, statErr := os.Lstat(filepath.Join(esc, ".git"))
	switch {
	case statErr == nil:
		// The escrow exists.
	case os.IsNotExist(statErr):
		// Clear a partial leftover, then clone.
		if err := os.RemoveAll(esc); err != nil {
			return "", err
		}
		// The -c groups after "clone" write the escrow's own config; the
		// ones before it apply to the clone process itself, which otherwise
		// runs a global reference-transaction hook while it writes the
		// escrow's refs.
		if _, err := runGit("", "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false",
			"clone", "--quiet", "--local", "--no-checkout",
			"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false",
			"-c", "fetch.fsckObjects=true", "-c", "transfer.fsckObjects=true",
			"--", p.Repo, esc); err != nil {
			os.RemoveAll(esc)
			return "", err
		}
		if err := copyGitIdentity(p.Repo, esc); err != nil {
			return "", err
		}
		refs, err := runGit(esc, "for-each-ref", "--format=%(refname)", "refs/heads/")
		if err != nil {
			return "", err
		}
		for _, ref := range strings.Split(strings.TrimSpace(refs), "\n") {
			ref = strings.TrimSpace(ref)
			if ref == "" {
				continue
			}
			if _, err := runGit(esc, "update-ref", "-d", ref); err != nil {
				return "", err
			}
		}
		if _, err := runGit(esc, "remote", "remove", "origin"); err != nil {
			return "", err
		}
	default:
		return "", statErr
	}

	if !hasCommit(esc, base) {
		if _, err := runGit(esc, "-c", "protocol.version=2", "fetch", "--quiet", "--no-tags",
			"--no-write-fetch-head", "--no-recurse-submodules", p.Repo, base); err != nil {
			return "", fmt.Errorf("could not bring the base commit %s into the escrow of sandbox %q: %w", shortSHA(base), name, err)
		}
	}
	return esc, nil
}

// checkoutEscrow checks out sandbox/NAME at its fetched tip with a clean
// working tree and points its upstream at the base ref. Without that branch
// it checks out the base detached and returns a note for the report.
func (p *Project) checkoutEscrow(esc, name, base string, branches map[string]bool) (string, error) {
	wrap := func(err error) error {
		return fmt.Errorf("could not check out the escrow %s: %s", esc, sanitize(err.Error()))
	}
	main := "sandbox/" + name
	note := ""
	if branches[main] {
		if _, err := runGit(esc, "config", "branch."+main+".remote", "."); err != nil {
			return "", wrap(err)
		}
		if _, err := runGit(esc, "config", "branch."+main+".merge", escrowBaseRef); err != nil {
			return "", wrap(err)
		}
		if _, err := runGit(esc, "checkout", "--quiet", "--force", main); err != nil {
			return "", wrap(err)
		}
	} else {
		if _, err := runGit(esc, "checkout", "--quiet", "--force", "--detach", base); err != nil {
			return "", wrap(err)
		}
		note = fmt.Sprintf("The escrow is checked out at the base %s: the sandbox has no branch %s.", shortSHA(base), main)
	}
	if _, err := runGit(esc, "clean", "--quiet", "-ffdx"); err != nil {
		return "", wrap(err)
	}
	return note, nil
}

// errNoEscrowBranch reports that the escrow has no such branch.
var errNoEscrowBranch = errors.New("no such escrow branch")

// importEscrowBranch copies the commits of the escrow's branch into the
// host repository's object store, without creating any ref, and returns
// the branch's tip. The escrow is my-workshop's own repository, so fetching
// from it runs no sandbox-controlled configuration.
func (p *Project) importEscrowBranch(name, branch string) (string, error) {
	esc := p.EscrowDir(name)
	out, err := runGit(esc, "rev-parse", "--verify", "--quiet", "--end-of-options", "refs/heads/"+branch+"^{commit}")
	if err != nil {
		return "", errNoEscrowBranch
	}
	tip := strings.TrimSpace(out)
	if !hasCommit(p.Repo, tip) {
		if _, err := runGit(p.Repo, "-c", "fetch.fsckObjects=true", "-c", "transfer.fsckObjects=true",
			"fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "--no-recurse-submodules",
			esc, "refs/heads/"+branch); err != nil {
			return "", err
		}
	}
	return tip, nil
}

// escrowMergeHint is the by-hand integration of the sandbox's main branch.
func (p *Project) escrowMergeHint(name string) string {
	return fmt.Sprintf("git fetch %s sandbox/%s && git merge FETCH_HEAD", shellQuote(p.EscrowDir(name)), name)
}

// integrated reports whether tip holds no work missing from the host
// repository: the host has it and it is reachable from a host ref or is an
// ancestor of the base or a pushed tip, or it is an ancestor of the tip the
// last --re-sign re-created.
func (p *Project) integrated(name string, st State, tip string) bool {
	ancestorOf := func(repo, a, b string) bool {
		ok, err := isAncestor(repo, a, b)
		return err == nil && ok
	}
	if hasCommit(p.Repo, tip) {
		if ancestorOf(p.Repo, tip, st.Base) {
			return true
		}
		for _, k := range st.Pushed {
			if ancestorOf(p.Repo, tip, k) {
				return true
			}
		}
		out, err := runGit(p.Repo, "for-each-ref", "--count=1", "--contains", tip, "--format=%(refname)")
		if err == nil && strings.TrimSpace(out) != "" {
			return true
		}
	}
	if st.SignedFrom != "" {
		esc := p.EscrowDir(name)
		if hasCommit(esc, tip) && hasCommit(esc, st.SignedFrom) && ancestorOf(esc, tip, st.SignedFrom) {
			return true
		}
	}
	return false
}

// checkIntegrated refuses deletion while the sandbox or its escrow may
// hold work the host repository does not have. pw is nil when the clone
// directory is gone; then only the escrow is checked. The sandbox's
// listing comes from inside the workshop and is untrusted; a lying sandbox
// can only cause its own work to be deleted.
func (p *Project) checkIntegrated(name string, st State, pw workshop.Workshop) error {
	refuse := func(detail string) error {
		return fmt.Errorf("cannot check sandbox %q for work that is not integrated: %s\nRe-run with --force to delete it anyway.", name, detail)
	}

	var heads []head
	seen := make(map[string]bool)
	addHeads := func(hs []head) {
		for _, h := range hs {
			key := h.Branch + "\x00" + h.Tip
			if seen[key] {
				continue
			}
			seen[key] = true
			heads = append(heads, h)
		}
	}

	if pw != nil {
		var refs bytes.Buffer
		if err := pw.ExecTo(&refs, "git", "-C", "/project", "for-each-ref", "--format=%(objectname) %(refname)", "refs/heads/"); err != nil {
			return refuse(fmt.Sprintf("listing its branches failed: %s", sanitize(err.Error())))
		}
		hs, err := parseHeads(refs.String())
		if err != nil {
			return refuse(fmt.Sprintf("its branch listing was not understood: %s", err))
		}
		addHeads(hs)
	}

	esc := p.EscrowDir(name)
	if _, err := os.Lstat(filepath.Join(esc, ".git")); err == nil {
		out, err := runGit(esc, "for-each-ref", "--format=%(objectname) %(refname)", "refs/heads/")
		if err != nil {
			return refuse(fmt.Sprintf("listing the escrow's branches failed: %s", sanitize(err.Error())))
		}
		hs, err := parseHeads(out)
		if err != nil {
			return refuse(fmt.Sprintf("the escrow's branch listing was not understood: %s", err))
		}
		addHeads(hs)
	}

	var pending []head
	for _, h := range heads {
		if !p.integrated(name, st, h.Tip) {
			pending = append(pending, h)
		}
	}

	dirty := false
	if pw != nil {
		var status bytes.Buffer
		if err := pw.ExecTo(&status, "git", "-C", "/project", "status", "--porcelain"); err != nil {
			return refuse(fmt.Sprintf("checking its working tree failed: %s", sanitize(err.Error())))
		}
		dirty = strings.TrimSpace(status.String()) != ""
	}

	if len(pending) == 0 && !dirty {
		return nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Sandbox %q has work that is not integrated into %s:", name, p.Repo)
	for _, h := range pending {
		fmt.Fprintf(&b, "\n  branch %s (%s) has commits that are not integrated", sanitize(h.Branch), shortSHA(h.Tip))
	}
	if dirty {
		b.WriteString("\n  the working tree has uncommitted changes or untracked files")
	}
	fmt.Fprintf(&b, "\nIntegrate the sandbox's branch with 'my-workshop changes pull %s', bring in another branch with: git fetch %s BRANCH:BRANCH, or re-run with --force to delete it anyway.", name, shellQuote(p.EscrowDir(name)))
	return errors.New(b.String())
}
