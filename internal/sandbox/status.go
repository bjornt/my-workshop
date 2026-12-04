package sandbox

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"

	"github.com/bjornt/my-workshop/internal/workshop"
	"github.com/bjornt/my-workshop/internal/yamlconfig"
)

// statusScript runs inside the workshop as
// `sh -c statusScript sh DIR BASE KNOWN...`. It prints
//
//	head <sha|-> <refs/heads/BRANCH|->
//	branch <tip> <yes|no> <count> refs/heads/<branch>   (one per local branch)
//	status
//	<git status --porcelain lines>
//
// where yes/no says whether the branch contains BASE and count is the number
// of commits on the branch not reachable from any KNOWN commit that exists in
// the sandbox. Git is asked not to take optional locks, so reading the status
// does not rewrite the index while an agent works.
const statusScript = `set -eu; cd "$1"; base=$2; shift 2; ` +
	`not=; for c in "$@"; do if git cat-file -e "$c^{commit}" 2>/dev/null; then not="$not $c"; fi; done; ` +
	`b=$(git symbolic-ref -q HEAD) || b=-; h=$(git rev-parse -q --verify HEAD) || h=-; echo "head $h $b"; ` +
	`git for-each-ref --format='%(objectname) %(refname)' refs/heads/ | while read -r tip ref; do ` +
	`if git merge-base --is-ancestor "$base" "$tip" 2>/dev/null; then c=yes; else c=no; fi; ` +
	`n=$(git rev-list --count "$tip" --not $not --); echo "branch $tip $c $n $ref"; done; ` +
	`echo status; exec git --no-optional-locks status --porcelain`

// StatusReport describes one sandbox for `my-workshop status`. Strings that
// come from the sandbox are sanitized.
type StatusReport struct {
	Name    string
	Active  bool
	Path    string
	Base    string // full trusted base commit
	BaseRef string // "" when the sandbox has no base ref
	// BaseRefRemote is true when BaseRef is a remote-tracking ref, or can no
	// longer be resolved, so it renders as a "base ref"; false for a branch.
	BaseRefRemote bool
	// BaseFromPush is true when the base is the tip recorded by the last push
	// of BaseRef, so a rejected branch should be rebased onto host/BaseRef.
	BaseFromPush bool
	// HostAhead is the number of commits the host's BaseRef is ahead of the
	// sandbox base; 0 when they are at the same commit or cannot be compared.
	HostAhead int
	// HostTip is the full SHA of the host BaseRef tip; "" when not a local branch.
	HostTip string
	// SignedTip is the branch tip recorded by 'changes pull --re-sign'; ""
	// when no signed tip is recorded.
	SignedTip string
	// HostBranch is the host branch the sandbox belongs to; "" when untied.
	HostBranch string
	// Workshop is Workshop's status for the sandbox ("Ready", "Stopped",
	// "Off", ...), "Missing" when the clone directory is gone, or "Unknown"
	// when Workshop could not report one (see WorkshopError).
	Workshop      string
	WorkshopError string
	Hostname      string // only when Ready and workshop info reports one
	// DefinitionChange is "" when the clone's definition matched the trusted
	// copy; otherwise it says what changed, and Status restored the copy.
	DefinitionChange string
	LastFetch        *FetchResult
	// Escrow describes the sandbox's escrow, read on the host; nil before
	// the first fetch creates it. EscrowError says why its branches could
	// not be read; Escrow is then non-nil with no branches.
	Escrow      *EscrowReport
	EscrowError string
	// Git holds the details reported from inside a Ready workshop; nil
	// otherwise. GitError says why they are missing although it is Ready.
	Git      *GitStatus
	GitError string
	// WorkingDiff is the host-vs-sandbox working-tree comparison; nil when
	// sandbox git details are unavailable (workshop not Ready, etc.).
	WorkingDiff *WorkingTreeDiff
}

// GitStatus is what Git inside the workshop reported. It is untrusted.
type GitStatus struct {
	HeadBranch string   // without refs/heads/; "" when detached
	HeadCommit string   // "" when the branch has no commits yet
	Changes    []string // `git status --porcelain` lines
	Branches   []BranchStatus
}

// BranchStatus is one local sandbox branch.
type BranchStatus struct {
	Name         string // without refs/heads/
	Tip          string
	ContainsBase bool
	// Unfetched counts commits not reachable from the base or any recorded
	// fetched or pushed tip.
	Unfetched int
}

// WorkingTreeDiff holds the host-vs-sandbox working-tree comparison.
type WorkingTreeDiff struct {
	HostOnly    []string        // porcelain lines from host git status
	SandboxOnly []string        // porcelain lines from sandbox git status
	BothDiffer  []BothDiffEntry // paths dirty on both sides
}

// BothDiffEntry is one path that is dirty on both host and sandbox.
type BothDiffEntry struct {
	Line      string // porcelain line (sandbox side)
	HostNewer bool   // true when host mtime > sandbox mtime
	AgeKnown  bool   // false when workshop not Ready or stat failed
}

// maxEscrowCommits bounds the commits listed per escrow branch.
const maxEscrowCommits = 20

// EscrowReport is what the escrow holds. Strings that come from commits
// are sanitized.
type EscrowReport struct {
	Path       string
	QuotedPath string // Path single-quoted for a POSIX shell
	Base       string // full base commit the escrow was fetched against
	// Branches lists sandbox/NAME first, then the others by name.
	Branches []EscrowBranch
}

// EscrowBranch is one branch of the escrow.
type EscrowBranch struct {
	Name       string // without refs/heads/
	Tip        string
	Count      int  // commits since Base
	Integrated bool // only meaningful when Count > 0
	// Commits holds at most maxEscrowCommits commits, newest first.
	Commits []EscrowCommit
}

// EscrowCommit is one commit of an escrow branch.
type EscrowCommit struct {
	SHA     string
	Subject string
	// Flags is commitFlags' result: " [merge]", " [author: …]",
	// " [committer: …]", or "".
	Flags string
	// Signature is Git's %G? code: G, B, U, X, Y, R, E, or N.
	Signature string
	Signer    string // Git's %GS; "" when there is none
}

var (
	statusHeadLine   = regexp.MustCompile(`^head ([0-9a-f]{40}|[0-9a-f]{64}|-) (refs/heads/(.+)|-)$`)
	statusBranchLine = regexp.MustCompile(`^branch ([0-9a-f]{40}|[0-9a-f]{64}) (yes|no) ([0-9]{1,9}) refs/heads/(.+)$`)
)

// Status reports on the named sandbox, or the resolved default when name is
// "" (the current branch's sandbox, or the active one when detached).
// It never runs Git on the host against the clone: Git details come from
// inside a Ready workshop. A definition that differs from the trusted copy
// is restored before any Workshop command runs.
func (p *Project) Status(name string, ws workshop.Workshop) (StatusReport, error) {
	name, err := p.ResolveName(name)
	if err != nil {
		return StatusReport{}, err
	}
	st, err := p.load(name)
	if err != nil {
		return StatusReport{}, err
	}
	active, err := p.active()
	if err != nil {
		return StatusReport{}, err
	}
	tree := p.TreeDir(name)
	r := StatusReport{
		Name:          name,
		Active:        name == active,
		Path:          tree,
		Base:          st.Base,
		BaseRef:       st.BaseRef,
		BaseRefRemote: baseRefRemote(p.Repo, st.BaseRef),
		BaseFromPush:  st.BaseRef != "" && st.Pushed[st.BaseRef] == st.Base,
		SignedTip:     st.SignedTip,
		HostBranch:    st.HostBranch,
	}
	if st.BaseRef != "" && !r.BaseRefRemote {
		r.HostAhead, r.HostTip = hostAhead(p.Repo, st.BaseRef, st.Base)
	}
	if st.LastFetch != nil {
		lf := *st.LastFetch
		lf.Error = sanitize(lf.Error)
		r.LastFetch = &lf
	}
	r.Escrow, r.EscrowError = p.escrowReport(name, st)
	if _, err := os.Lstat(tree); err != nil {
		if !os.IsNotExist(err) {
			return StatusReport{}, err
		}
		r.Workshop = "Missing"
		return r, nil
	}

	trusted := p.trustedDefinition(name)
	change, err := definitionChange(tree, st.Definition, trusted)
	if err != nil {
		return StatusReport{}, err
	}
	if change != "" {
		if err := restoreDefinition(tree, st.Definition, trusted); err != nil {
			return StatusReport{}, fmt.Errorf("the definition of sandbox %q was changed in the sandbox (%s) and could not be restored: %w", name, change, err)
		}
		r.DefinitionChange = change
	}

	pw := ws.ForProject(tree)
	status, err := pw.Status()
	if err != nil {
		r.Workshop = "Unknown"
		r.WorkshopError = sanitize(err.Error())
		return r, nil
	}
	r.Workshop = status
	if status != "Ready" {
		return r, nil
	}
	if info, ok := pw.Info(); ok {
		r.Hostname = sanitize(workshop.ParseHostname(info))
	}

	known, err := knownTips(name, st)
	if err != nil {
		return StatusReport{}, err
	}
	var out bytes.Buffer
	args := append([]string{"sh", "-c", statusScript, "sh", "/project", st.Base}, known...)
	if err := pw.ExecTo(&out, args...); err != nil {
		r.GitError = sanitize(err.Error())
		return r, nil
	}
	g, err := parseStatusOutput(out.String())
	if err != nil {
		r.GitError = err.Error()
		return r, nil
	}
	r.Git = g

	// Compare host and sandbox working trees.
	r.WorkingDiff = p.workingTreeDiff(g, pw)

	return r, nil
}

// workingTreeDiff compares host and sandbox dirty files. When g is nil
// (workshop not Ready), it returns nil.
func (p *Project) workingTreeDiff(g *GitStatus, pw workshop.Workshop) *WorkingTreeDiff {
	if g == nil {
		return nil
	}
	hostLines := hostDirtyFiles(p.Repo)
	if len(hostLines) == 0 && len(g.Changes) == 0 {
		return &WorkingTreeDiff{} // empty diff → "clean (host and sandbox)"
	}
	hostPaths := make(map[string]string, len(hostLines)) // path → porcelain line
	for _, line := range hostLines {
		hostPaths[porcelainPath(line)] = line
	}
	sandboxPaths := make(map[string]string, len(g.Changes))
	for _, line := range g.Changes {
		sandboxPaths[porcelainPath(line)] = line
	}

	var diff WorkingTreeDiff
	for p, line := range hostPaths {
		if _, ok := sandboxPaths[p]; ok {
			diff.BothDiffer = append(diff.BothDiffer, BothDiffEntry{Line: sandboxPaths[p]})
		} else {
			diff.HostOnly = append(diff.HostOnly, line)
		}
	}
	for p, line := range sandboxPaths {
		if _, ok := hostPaths[p]; !ok {
			diff.SandboxOnly = append(diff.SandboxOnly, line)
		}
	}
	sort.Strings(diff.HostOnly)
	sort.Strings(diff.SandboxOnly)

	if len(diff.BothDiffer) > 0 && pw != nil {
		collectBothMtimes(pw, p.Repo, diff.BothDiffer)
	}
	return &diff
}

// porcelainPath extracts the file path from a git status --porcelain line.
// The first two characters are the status code (XY), followed by a space.
// Rename lines ("R  old -> new") return the new name.
func porcelainPath(line string) string {
	if len(line) < 4 {
		return line
	}
	rest := line[3:]
	if idx := strings.Index(rest, " -> "); idx >= 0 {
		return rest[idx+4:]
	}
	return rest
}

// hostDirtyFiles returns the host repository's dirty paths as
// git status --porcelain lines, or nil when git cannot answer.
func hostDirtyFiles(repo string) []string {
	out, err := runGit(repo, "status", "--porcelain")
	if err != nil {
		return nil
	}
	var lines []string
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

// hostAhead counts how many commits the host ref is ahead of base and returns
// the ref's tip SHA. It returns (0, "") when they are at the same commit or
// cannot be compared.
func hostAhead(repo, ref, base string) (int, string) {
	out, err := runGit(repo, "rev-list", "--count", base+".."+ref)
	if err != nil {
		return 0, ""
	}
	n, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil || n == 0 {
		return 0, ""
	}
	tip, err := runGit(repo, "rev-parse", "--verify", "--quiet", "--end-of-options", ref+"^{commit}")
	if err != nil {
		return n, ""
	}
	return n, strings.TrimSpace(tip)
}

// collectBothMtimes runs a single workshop exec to stat every path in
// entries, then compares each sandbox mtime with the host file's mtime.
// Entries whose stat fails on either side keep AgeKnown = false.
func collectBothMtimes(pw workshop.Workshop, repo string, entries []BothDiffEntry) {
	if len(entries) == 0 {
		return
	}
	// Build a shell script that stats every path.
	var script bytes.Buffer
	script.WriteString("set -e\n")
	for _, e := range entries {
		p := porcelainPath(e.Line)
		quoted := shellQuote(p)
		fmt.Fprintf(&script, "if [ -f %s ]; then s=$(stat -c %%Y %s 2>/dev/null || echo -); printf '%%s %%s\\n' %s \"$s\"; fi\n", quoted, quoted, quoted)
	}
	var out bytes.Buffer
	if err := pw.ExecTo(&out, "sh", "-c", script.String()); err != nil {
		return
	}
	// Parse output: path epochtime.
	m := make(map[string]int64)
	for _, line := range strings.Split(out.String(), "\n") {
		parts := strings.SplitN(line, " ", 2)
		if len(parts) != 2 {
			continue
		}
		epoch, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil {
			continue
		}
		m[parts[0]] = epoch
	}
	for i := range entries {
		p := porcelainPath(entries[i].Line)
		sandboxEpoch, ok := m[p]
		if !ok {
			continue
		}
		hostInfo, err := os.Stat(filepath.Join(repo, p))
		if err != nil {
			continue
		}
		entries[i].AgeKnown = true
		entries[i].HostNewer = hostInfo.ModTime().Unix() > sandboxEpoch
	}
}

// baseRefRemote reports whether ref is a remote-tracking ref, or can no
// longer be resolved, so the status line renders it as a "base ref". A ref
// that resolves as a local branch wins, matching Git's lookup precedence; ""
// is neither.
func baseRefRemote(repo, ref string) bool {
	if ref == "" {
		return false
	}
	_, full, err := classifyRef(repo, ref)
	if err != nil {
		return true
	}
	return strings.HasPrefix(full, "refs/remotes/")
}

// knownTips returns the base followed by every recorded fetched and pushed
// tip, deduplicated, after checking each is a full commit ID: they become
// arguments of statusScript, whose `$not` is word-split by the shell.
func knownTips(name string, st State) ([]string, error) {
	seen := make(map[string]bool)
	var known []string
	add := func(sha string) error {
		if !shaPattern.MatchString(sha) {
			return fmt.Errorf("sandbox %q has an invalid recorded commit %q", name, sanitize(sha))
		}
		if !seen[sha] {
			seen[sha] = true
			known = append(known, sha)
		}
		return nil
	}
	if err := add(st.Base); err != nil {
		return nil, err
	}
	for _, tips := range []map[string]string{st.Fetched, st.Pushed} {
		branches := make([]string, 0, len(tips))
		for b := range tips {
			branches = append(branches, b)
		}
		sort.Strings(branches)
		for _, b := range branches {
			if err := add(tips[b]); err != nil {
				return nil, err
			}
		}
	}
	return known, nil
}

// parseStatusOutput parses statusScript output. The output is untrusted:
// every line before the "status" marker must match exactly, and every
// string is sanitized.
func parseStatusOutput(out string) (*GitStatus, error) {
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	m := statusHeadLine.FindStringSubmatch(lines[0])
	if m == nil {
		return nil, fmt.Errorf("unexpected Git status line %q", sanitize(lines[0]))
	}
	g := &GitStatus{HeadBranch: sanitize(m[3])}
	if m[1] != "-" {
		g.HeadCommit = m[1]
	}
	i := 1
	for ; i < len(lines) && lines[i] != "status"; i++ {
		b := statusBranchLine.FindStringSubmatch(lines[i])
		if b == nil {
			return nil, fmt.Errorf("unexpected Git status line %q", sanitize(lines[i]))
		}
		n, err := strconv.Atoi(b[3])
		if err != nil {
			return nil, fmt.Errorf("unexpected Git status line %q", sanitize(lines[i]))
		}
		g.Branches = append(g.Branches, BranchStatus{Name: sanitize(b[4]), Tip: b[1], ContainsBase: b[2] == "yes", Unfetched: n})
	}
	if i == len(lines) {
		return nil, errors.New("the Git status output ended early")
	}
	for _, l := range lines[i+1:] {
		if l != "" {
			g.Changes = append(g.Changes, sanitize(l))
		}
	}
	return g, nil
}

// definitionChange compares the clone's workshop definitions with the
// trusted copy. It returns "" when exactly the recorded definition exists
// as a regular file with the trusted bytes, and otherwise a description of
// the change. It never follows a symlink and never blocks on a special
// file.
func definitionChange(tree, rel, trusted string) (string, error) {
	want, err := os.ReadFile(trusted)
	if err != nil {
		return "", err
	}
	defs, err := yamlconfig.FindDefinitions(tree)
	if err != nil {
		return "", err
	}
	switch {
	case len(defs) == 0:
		return "the definition " + rel + " is missing", nil
	case len(defs) > 1 || defs[0] != rel:
		return sanitize("the definition files are now " + strings.Join(defs, ", ") + " instead of " + rel), nil
	}
	if dir := path.Dir(rel); dir != "." {
		if fi, err := os.Lstat(filepath.Join(tree, filepath.FromSlash(dir))); err != nil || !fi.IsDir() {
			return dir + " is no longer a directory", nil
		}
	}
	f, err := os.OpenFile(filepath.Join(tree, filepath.FromSlash(rel)), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, syscall.ELOOP) {
		return rel + " is a symbolic link", nil
	}
	if err != nil {
		return sanitize(rel + " cannot be read: " + err.Error()), nil
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !fi.Mode().IsRegular() {
		return rel + " is not a regular file", nil
	}
	got, err := io.ReadAll(io.LimitReader(f, int64(len(want))+1))
	if err != nil {
		return "", err
	}
	if !bytes.Equal(got, want) {
		return rel + " differs from the trusted copy", nil
	}
	return "", nil
}
