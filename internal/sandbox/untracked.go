package sandbox

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"

	"github.com/bjornt/my-workshop/internal/workshop"
)

// Untracked files cross the boundary between the host repository and a
// sandbox as Git bundles holding a single commit of the selected files, built
// in scratch repositories on both sides. The host verifies sandbox-provided
// bundles in a quarantine without access to the host's objects and writes
// regular files itself. See docs/adr/0004-untracked-files-as-single-commit-bundles.md.

// untrackedRef is the only ref of an untracked-file bundle. The scripts
// below spell it out literally.
const untrackedRef = "refs/heads/untracked"

// UntrackedOptions selects the files of an untracked transfer.
type UntrackedOptions struct {
	// Paths are literal pathspecs relative to the repository top level; empty
	// selects every untracked, non-ignored file.
	Paths []string
	// Force overwrites existing regular files whose content or executable bit
	// differs. It never overrides any other refusal.
	Force bool
}

// untrackedEntry is one file of a transfer.
type untrackedEntry struct {
	Mode string // Git mode: "100644", "100755", "120000", "160000", ...
	OID  string
	Path string // slash-separated, relative to the top level
}

// modePattern matches a Git file mode as printed by ls-tree.
var modePattern = regexp.MustCompile("^[0-7]{6}$")

// cleanTransferPaths normalizes the raw PATH arguments of an untracked
// transfer and rejects the ones that do not stay inside the repository.
func cleanTransferPaths(paths []string) ([]string, error) {
	cleaned := make([]string, 0, len(paths))
	for _, raw := range paths {
		c := path.Clean(raw)
		if raw == "" || path.IsAbs(raw) || c == ".." || strings.HasPrefix(c, "../") {
			return nil, fmt.Errorf("PATH %q must be relative to the top level of the repository and stay inside it", raw)
		}
		cleaned = append(cleaned, c)
	}
	return cleaned, nil
}

// pathProblem returns why an untracked transfer may not carry p, or "" when
// it may. Definition and additions files never cross the boundary: a sandbox
// must not be able to plant configuration a later my-workshop run would
// trust.
func pathProblem(p string) string {
	for _, r := range p {
		if unicode.IsControl(r) {
			return "is not a safe path"
		}
	}
	for _, c := range strings.Split(p, "/") {
		if c == "" || c == "." || c == ".." || strings.EqualFold(c, ".git") {
			return "is not a safe path"
		}
	}
	if p == "workshop.yaml" || p == ".workshop.lock" || p == ".workshop" ||
		strings.HasPrefix(p, ".workshop/") || path.Base(p) == "workshop.my.yaml" {
		return "is a Workshop definition or additions file"
	}
	return ""
}

// modeProblem returns why an untracked transfer may not carry an entry of the
// given Git mode, or "" for a regular file.
func modeProblem(mode string) string {
	switch mode {
	case "100644", "100755":
		return ""
	case "120000":
		return "is a symbolic link"
	case "160000":
		return "is a submodule or nested repository"
	default:
		return "is not a regular file"
	}
}

// parseUntrackedTree parses `git ls-tree -r -z` output of an untracked-file
// commit. Records with any other shape are an error.
func parseUntrackedTree(out string) ([]untrackedEntry, error) {
	var entries []untrackedEntry
	for _, rec := range strings.Split(out, "\x00") {
		if rec == "" {
			continue
		}
		meta, rest, ok := strings.Cut(rec, "\t")
		fields := strings.Fields(meta)
		if !ok || len(fields) != 3 || !modePattern.MatchString(fields[0]) ||
			(fields[1] != "blob" && fields[1] != "commit") || !shaPattern.MatchString(fields[2]) {
			return nil, fmt.Errorf("unexpected tree entry %q", sanitize(rec))
		}
		entries = append(entries, untrackedEntry{Mode: fields[0], OID: fields[2], Path: rest})
	}
	return entries, nil
}

// refusal builds the all-or-nothing error of an untracked transfer: the
// header, every problem line, the closing line, and, when a differing file
// was involved, the --force hint.
func refusal(header string, problems []string, closing string, differs bool) error {
	var b strings.Builder
	b.WriteString(header)
	for _, problem := range problems {
		b.WriteString("\n")
		b.WriteString(problem)
	}
	b.WriteString("\n")
	b.WriteString(closing)
	if differs {
		b.WriteString("\nRe-run with --force to overwrite files that exist with different content.")
	}
	return errors.New(b.String())
}

// untrackedBundleScript runs inside the workshop as
// `sh -c untrackedBundleScript sh DIR OBJECT-FORMAT [PATH...]`. It writes a
// bundle whose only ref, refs/heads/untracked, is a root commit of the
// selected untracked, non-ignored files, built in a scratch repository so
// the sandbox's own index and refs are untouched. It writes nothing when
// nothing is selected. Git skips nested repositories ("Ignoring path").
const untrackedBundleScript = `set -eu
cd "$1"; fmt=$2; shift 2
t=$(mktemp -d); trap 'rm -rf "$t"' EXIT
GIT_LITERAL_PATHSPECS=1 git ls-files -z --others --exclude-standard -- "$@" > "$t/list"
[ -s "$t/list" ] || exit 0
git init --quiet --bare --object-format="$fmt" "$t/x.git"
GIT_INDEX_FILE="$t/index" git --git-dir="$t/x.git" --work-tree=. update-index --add -z --stdin < "$t/list"
tree=$(GIT_INDEX_FILE="$t/index" git --git-dir="$t/x.git" write-tree)
c=$(git --git-dir="$t/x.git" -c user.name=my-workshop -c user.email=my-workshop@localhost commit-tree -m "untracked files" "$tree")
git --git-dir="$t/x.git" update-ref refs/heads/untracked "$c"
git --git-dir="$t/x.git" bundle create - refs/heads/untracked`

// untrackedReceiveScript runs inside the workshop as
// `sh -c untrackedReceiveScript sh DIR FORCE OBJECT-FORMAT MODE OID PATH...`
// with an untracked bundle on stdin; FORCE is 1 or 0. It prints one state
// per MODE OID PATH triple (new, unchanged, differs, tracked, blocked),
// checking every path before writing any, then "refused" (nothing written)
// or "ok" (every new or differing file written). It never touches the
// sandbox's index or refs.
const untrackedReceiveScript = `set -eu
cd "$1"; force=$2; fmt=$3; shift 3
t=$(mktemp -d); f=
trap 'rm -rf "$t"; if [ -n "$f" ]; then rm -f "$f"; fi' EXIT
cat > "$t/b"
git init --quiet --bare --object-format="$fmt" "$t/x.git"
git --git-dir="$t/x.git" fetch --quiet --no-tags --no-write-fetch-head "$t/b" +refs/heads/untracked:refs/heads/untracked
parent_blocked() {
	r=$1
	while :; do
		case $r in */*) r=${r%/*} ;; *) return 1 ;; esac
		if [ -L "./$r" ] || { [ -e "./$r" ] && [ ! -d "./$r" ]; }; then return 0; fi
	done
}
same() {
	[ -f "./$3" ] && [ ! -L "./$3" ] || return 1
	[ "$(git hash-object --no-filters -- "./$3")" = "$2" ] || return 1
	x=100644; if [ -x "./$3" ]; then x=100755; fi
	[ "$x" = "$1" ]
}
refuse=
check() {
	while [ $# -gt 0 ]; do
		m=$1; o=$2; p=$3; shift 3
		if GIT_LITERAL_PATHSPECS=1 git ls-files --error-unmatch -- "$p" >/dev/null 2>&1; then s=tracked; refuse=1
		elif parent_blocked "$p" || [ -L "./$p" ] || { [ -e "./$p" ] && [ ! -f "./$p" ]; }; then s=blocked; refuse=1
		elif [ ! -e "./$p" ]; then s=new
		elif same "$m" "$o" "$p"; then s=unchanged
		else s=differs; if [ "$force" != 1 ]; then refuse=1; fi
		fi
		echo "$s"
	done
}
write() {
	while [ $# -gt 0 ]; do
		m=$1; o=$2; p=$3; shift 3
		if same "$m" "$o" "$p"; then continue; fi
		d=$(dirname -- "./$p"); mkdir -p -- "$d"
		f=$(mktemp "$d/.my-workshop-XXXXXX")
		git --git-dir="$t/x.git" cat-file blob "$o" > "$f"
		if [ "$m" = 100755 ]; then chmod 755 "$f"; else chmod 644 "$f"; fi
		mv -f -- "$f" "./$p"; f=
	done
}
check "$@"
if [ -n "$refuse" ]; then echo refused; exit 0; fi
write "$@"
echo ok`

// PushUntracked copies the selected untracked, non-ignored host files into
// the sandbox's working tree (see docs/adr/0004-…). Nothing in the host
// repository changes, and only untracked files change in the sandbox.
func (p *Project) PushUntracked(name string, opts UntrackedOptions, ws workshop.Workshop, log Logger) error {
	paths, err := cleanTransferPaths(opts.Paths)
	if err != nil {
		return err
	}
	name, st, tree, err := p.openSandbox(name)
	if err != nil {
		return err
	}
	entries, problems, err := p.hostUntrackedEntries(paths)
	if err != nil {
		return err
	}
	if len(problems) > 0 {
		return refusal(fmt.Sprintf("untracked files were not pushed to sandbox %q:", name), problems, "Nothing was sent to the sandbox.", false)
	}
	if len(entries) == 0 {
		log(fmt.Sprintf("No untracked files to push to sandbox %s.", name))
		return nil
	}
	pw, err := p.readyWorkshop(name, tree, st, ws)
	if err != nil {
		return err
	}
	return p.deliverUntrackedPush(name, entries, opts.Force, pw, log)
}

// hostUntrackedEntries lists the host's untracked, non-ignored files selected
// by paths (already cleaned by the caller) and checks them against the path
// and mode rules, without contacting the workshop.
func (p *Project) hostUntrackedEntries(paths []string) ([]untrackedEntry, []string, error) {
	// List and check the host files before anything touches the workshop.
	out, err := runGit(p.Repo, append([]string{"--literal-pathspecs", "ls-files", "-z", "--others", "--exclude-standard", "--"}, paths...)...)
	if err != nil {
		return nil, nil, err
	}
	var entries []untrackedEntry
	var problems []string
	for _, rel := range strings.Split(out, "\x00") {
		if rel == "" || strings.HasSuffix(rel, "/") {
			continue // empty record, or an untracked nested repository
		}
		if reason := pathProblem(rel); reason != "" {
			problems = append(problems, "  "+sanitize(rel)+": "+reason)
			continue
		}
		fi, err := os.Lstat(filepath.Join(p.Repo, filepath.FromSlash(rel)))
		if err != nil {
			return nil, nil, err
		}
		switch {
		case fi.Mode()&os.ModeSymlink != 0:
			problems = append(problems, "  "+sanitize(rel)+": is a symbolic link")
		case !fi.Mode().IsRegular():
			problems = append(problems, "  "+sanitize(rel)+": is not a regular file")
		default:
			mode := "100644"
			if fi.Mode()&0o111 != 0 {
				mode = "100755"
			}
			entries = append(entries, untrackedEntry{Mode: mode, Path: rel})
		}
	}
	return entries, problems, nil
}

// deliverUntrackedPush builds the single-commit bundle of the already-checked
// entries and streams it into the workshop's receive script.
func (p *Project) deliverUntrackedPush(name string, entries []untrackedEntry, force bool, pw workshop.Workshop, log Logger) error {
	objFmt, err := runGit(p.Repo, "rev-parse", "--show-object-format")
	if err != nil {
		return err
	}
	objFmt = strings.TrimSpace(objFmt)
	tmp, err := p.scratchDir("push-untracked-" + name + "-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	if len(entries) == 1 {
		log(fmt.Sprintf("Bundling 1 untracked file for sandbox %s", name))
	} else {
		log(fmt.Sprintf("Bundling %d untracked files for sandbox %s", len(entries), name))
	}

	// Build a self-contained bundle with one root commit holding the files,
	// in a scratch repository. The host repository's index and objects are
	// never touched.
	s := filepath.Join(tmp, "untracked.git")
	if _, err := runGit("", "init", "--quiet", "--bare", "--object-format="+objFmt, s); err != nil {
		return err
	}
	var pathsBuf strings.Builder
	for _, e := range entries {
		pathsBuf.WriteString(e.Path)
		pathsBuf.WriteString("\n")
	}
	oidOut, err := runGitInput(p.Repo, pathsBuf.String(), "--git-dir="+s, "hash-object", "-w", "--no-filters", "--stdin-paths")
	if err != nil {
		return err
	}
	oids := strings.Fields(oidOut)
	if len(oids) != len(entries) {
		return fmt.Errorf("could not hash untracked files in %s: git hash-object returned %d object ids for %d paths", p.Repo, len(oids), len(entries))
	}
	for i, oid := range oids {
		if !shaPattern.MatchString(oid) {
			return fmt.Errorf("could not hash untracked files in %s: unexpected object id %q", p.Repo, sanitize(oid))
		}
		entries[i].OID = oid
	}
	var records strings.Builder
	for _, e := range entries {
		records.WriteString(e.Mode + " " + e.OID + "\t" + e.Path + "\x00")
	}
	if _, err := runGitInput(s, records.String(), "update-index", "-z", "--index-info"); err != nil {
		return err
	}
	treeOut, err := runGit(s, "write-tree")
	if err != nil {
		return err
	}
	treeSha := strings.TrimSpace(treeOut)
	commitOut, err := runGit(s, "-c", "user.name=my-workshop", "-c", "user.email=my-workshop@localhost", "commit-tree", "-m", "untracked files", treeSha)
	if err != nil {
		return err
	}
	commit := strings.TrimSpace(commitOut)
	if _, err := runGit(s, "update-ref", untrackedRef, commit); err != nil {
		return err
	}
	bundlePath := filepath.Join(tmp, "untracked.bundle")
	if _, err := runGit(s, "bundle", "create", bundlePath, untrackedRef); err != nil {
		return err
	}

	// Stream the bundle into the workshop, where the receive script checks
	// and writes every path.
	f, err := os.Open(bundlePath)
	if err != nil {
		return err
	}
	forceArg := "0"
	if force {
		forceArg = "1"
	}
	args := []string{"sh", "-c", untrackedReceiveScript, "sh", "/project", forceArg, objFmt}
	for _, e := range entries {
		args = append(args, e.Mode, e.OID, e.Path)
	}
	var answer bytes.Buffer
	execErr := pw.ExecFrom(f, &answer, args...)
	closeErr := f.Close()
	if execErr != nil {
		return fmt.Errorf("could not deliver untracked files to sandbox %q: %s", name, sanitize(execErr.Error()))
	}
	if closeErr != nil {
		return closeErr
	}

	// The answer is one state per entry, then the verdict.
	lines := strings.Split(strings.TrimSuffix(answer.String(), "\n"), "\n")
	unexpected := func() error {
		return fmt.Errorf("sandbox %q gave an unexpected answer while receiving untracked files; files in the sandbox may have changed", name)
	}
	if len(lines) != len(entries)+1 {
		return unexpected()
	}
	states := make([]string, len(entries))
	copy(states, lines[:len(entries)])
	verdict := lines[len(entries)]
	for _, state := range states {
		switch state {
		case "new", "unchanged", "differs", "tracked", "blocked":
		default:
			return unexpected()
		}
	}
	var refused []string
	differs := false
	for i, state := range states {
		switch state {
		case "tracked":
			refused = append(refused, "  "+sanitize(entries[i].Path)+": is tracked in the sandbox")
		case "blocked":
			refused = append(refused, "  "+sanitize(entries[i].Path)+": is blocked by a symbolic link or non-regular file in the sandbox")
		case "differs":
			differs = true
			if !force {
				refused = append(refused, "  "+sanitize(entries[i].Path)+": exists with different content")
			}
		}
	}
	switch verdict {
	case "ok":
		if len(refused) > 0 {
			return unexpected()
		}
	case "refused":
		if len(refused) == 0 {
			return unexpected()
		}
	default:
		return unexpected()
	}
	if verdict == "refused" {
		return refusal(fmt.Sprintf("untracked files were not pushed to sandbox %q:", name), refused, "Nothing was written in the sandbox.", differs)
	}

	lines_out := []string{fmt.Sprintf("Pushed untracked files to sandbox %s:", name)}
	for i, state := range states {
		display := state
		if state == "differs" {
			display = "overwritten"
		}
		lines_out = append(lines_out, "  "+sanitize(entries[i].Path)+": "+display)
	}
	for _, line := range lines_out {
		log(line)
	}
	return nil
}

// FetchUntracked copies the selected untracked, non-ignored files of the
// sandbox into the host working tree after verifying them (see
// docs/adr/0004-…). No host ref, index entry, object, or tracked file changes.
func (p *Project) FetchUntracked(name string, opts UntrackedOptions, ws workshop.Workshop, log Logger) error {
	paths, err := cleanTransferPaths(opts.Paths)
	if err != nil {
		return err
	}
	name, st, tree, err := p.openSandbox(name)
	if err != nil {
		return err
	}
	pw, err := p.readyWorkshop(name, tree, st, ws)
	if err != nil {
		return err
	}
	objFmt, err := runGit(p.Repo, "rev-parse", "--show-object-format")
	if err != nil {
		return err
	}
	objFmt = strings.TrimSpace(objFmt)
	tmp, err := p.scratchDir("fetch-untracked-" + name + "-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	log(fmt.Sprintf("Bundling untracked files of sandbox %s inside its workshop", name))
	bundlePath, empty, err := p.fetchUntrackedBundle(name, pw, objFmt, paths, tmp)
	if err != nil {
		return err
	}
	if empty {
		log(fmt.Sprintf("No untracked files to fetch from sandbox %s.", name))
		return nil
	}
	return p.importUntracked(name, bundlePath, objFmt, tmp, opts.Force, log)
}

// fetchUntrackedBundle bundles the sandbox's untracked files into a scratch
// file inside tmp. empty reports a bundle with no content.
func (p *Project) fetchUntrackedBundle(name string, pw workshop.Workshop, objFmt string, paths []string, tmp string) (string, bool, error) {
	bundlePath := filepath.Join(tmp, "untracked.bundle")
	f, err := os.Create(bundlePath)
	if err != nil {
		return "", false, err
	}
	bundleErr := pw.ExecTo(f, append([]string{"sh", "-c", untrackedBundleScript, "sh", "/project", objFmt}, paths...)...)
	closeErr := f.Close()
	if bundleErr != nil {
		return "", false, fmt.Errorf("could not bundle untracked files in sandbox %q: %s", name, sanitize(bundleErr.Error()))
	}
	if closeErr != nil {
		return "", false, closeErr
	}
	info, err := os.Stat(bundlePath)
	if err != nil {
		return "", false, err
	}
	return bundlePath, info.Size() == 0, nil
}

// importUntracked verifies an untracked-file bundle in a quarantine
// repository without access to the host's objects, checks every entry
// against the host working tree, and then writes the accepted files. It
// exists so crafted bundles can be tested directly.
func (p *Project) importUntracked(name, bundlePath, objFmt, tmp string, force bool, log Logger) error {
	entries, states, err := p.importUntrackedEntries(p.Repo, name, bundlePath, objFmt, tmp, force)
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		log(fmt.Sprintf("No untracked files to fetch from sandbox %s.", name))
		return nil
	}
	log(fmt.Sprintf("Fetched untracked files from sandbox %s into %s:", name, p.Repo))
	for i, e := range entries {
		log("  " + sanitize(e.Path) + ": " + states[i])
	}
	return nil
}

// importUntrackedEntries verifies an untracked-file bundle in a quarantine
// repository without access to the host's objects, checks every entry against
// repo's working tree, and then writes the accepted files into it. It returns
// the entries and the per-entry states, so a composed transfer can report them
// under its own header. It exists so crafted bundles can be tested directly.
func (p *Project) importUntrackedEntries(repo, name, bundlePath, objFmt, tmp string, force bool) ([]untrackedEntry, []string, error) {
	// Unpack the untrusted bundle into a scratch quarantine repository with
	// no alternates, so it must be self-contained and can never read the
	// host's objects.
	q := filepath.Join(tmp, "quarantine.git")
	if _, err := runGit("", "init", "--quiet", "--bare", "--object-format="+objFmt, q); err != nil {
		return nil, nil, err
	}
	if _, err := runGit(q, "fetch", "--quiet", "--no-tags", "--no-write-fetch-head", bundlePath, "+"+untrackedRef+":"+untrackedRef); err != nil {
		return nil, nil, fmt.Errorf("sandbox %q sent untracked files that could not be read: %s", name, sanitize(err.Error()))
	}
	if _, err := runGit(q, "fsck", "--strict", "--no-dangling", "--no-progress"); err != nil {
		return nil, nil, fmt.Errorf("untracked files from sandbox %q failed verification: %s", name, sanitize(err.Error()))
	}
	out, err := runGit(q, "ls-tree", "-r", "-z", untrackedRef)
	if err != nil {
		return nil, nil, fmt.Errorf("sandbox %q sent untracked files that could not be read: %s", name, sanitize(err.Error()))
	}
	entries, err := parseUntrackedTree(out)
	if err != nil {
		return nil, nil, fmt.Errorf("sandbox %q sent untracked files that could not be read: %s", name, sanitize(err.Error()))
	}
	if len(entries) == 0 {
		return nil, nil, nil
	}

	trackedOut, err := runGit(repo, "ls-files", "-z")
	if err != nil {
		return nil, nil, err
	}
	tracked := make(map[string]bool)
	for _, rec := range strings.Split(trackedOut, "\x00") {
		if rec != "" {
			tracked[rec] = true
		}
	}

	// Check every entry before writing any. The first matching reason wins.
	states := make([]string, len(entries))
	var problems []string
	differs := false
	for i, e := range entries {
		state, reason := "", ""
		switch {
		case pathProblem(e.Path) != "":
			reason = pathProblem(e.Path)
		case modeProblem(e.Mode) != "":
			reason = modeProblem(e.Mode)
		case tracked[e.Path]:
			reason = "is tracked in " + repo
		default:
			if reason, err = parentProblem(repo, e.Path); err != nil {
				return nil, nil, err
			}
		}
		if reason == "" {
			state, reason, err = targetState(repo, q, e, force)
			if err != nil {
				return nil, nil, err
			}
		}
		states[i] = state
		if reason != "" {
			problems = append(problems, "  "+sanitize(e.Path)+": "+reason)
			if reason == "exists with different content" {
				differs = true
			}
		}
	}
	if len(problems) > 0 {
		return nil, nil, refusal(fmt.Sprintf("untracked files from sandbox %q were not fetched:", name), problems, "Nothing was written to "+repo+".", differs)
	}

	for i, e := range entries {
		switch states[i] {
		case "new", "overwritten":
			if err := writeUntracked(repo, q, e); err != nil {
				return nil, nil, fmt.Errorf("could not write %s in %s: %w", sanitize(e.Path), repo, err)
			}
		}
	}
	return entries, states, nil
}

// parentProblem reports why path may not be written under repo because of
// one of its parent directories, or "" when every existing parent is a real
// directory. Missing parents are fine: they are created on write.
func parentProblem(repo, pathSlashed string) (string, error) {
	for d := path.Dir(pathSlashed); d != "."; d = path.Dir(d) {
		fi, err := os.Lstat(filepath.Join(repo, filepath.FromSlash(d)))
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return "", err
		}
		if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
			return "has a parent that is a symbolic link or not a directory", nil
		}
	}
	return "", nil
}

// targetState classifies the entry's target in repo against the bundle's
// object: "new", "unchanged", or "overwritten" (with force), or a refusal
// reason.
func targetState(repo, q string, e untrackedEntry, force bool) (string, string, error) {
	target := filepath.Join(repo, filepath.FromSlash(e.Path))
	fi, err := os.Lstat(target)
	if err != nil {
		if os.IsNotExist(err) {
			return "new", "", nil
		}
		return "", "", err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return "", "exists and is not a regular file", nil
	}
	oidOut, err := runGit(q, "hash-object", "--no-filters", "--", target)
	if err != nil {
		return "", "", err
	}
	same := strings.TrimSpace(oidOut) == e.OID && (fi.Mode()&0o111 != 0) == (e.Mode == "100755")
	switch {
	case same:
		return "unchanged", "", nil
	case force:
		return "overwritten", "", nil
	default:
		return "", "exists with different content", nil
	}
}

// writeUntracked writes one verified bundle entry into the host working
// tree: a temporary file filled with `git cat-file` from the quarantine,
// then an atomic rename onto the target. Callers have refused every path
// with a problem, so the target itself and its existing parents are safe.
func writeUntracked(repo, q string, e untrackedEntry) error {
	target := filepath.Join(repo, filepath.FromSlash(e.Path))
	// Every existing parent was checked to be a real directory, so MkdirAll
	// only creates the missing ones.
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(target), ".my-workshop-*")
	if err != nil {
		return err
	}
	fail := func(err error) error {
		f.Close()
		os.Remove(f.Name())
		return err
	}
	if err := runGitTo(q, f, "cat-file", "blob", e.OID); err != nil {
		return fail(err)
	}
	perm := os.FileMode(0o644)
	if e.Mode == "100755" {
		perm = 0o755
	}
	if err := f.Chmod(perm); err != nil {
		return fail(err)
	}
	if err := f.Close(); err != nil {
		os.Remove(f.Name())
		return err
	}
	if err := os.Rename(f.Name(), target); err != nil {
		os.Remove(f.Name())
		return err
	}
	return nil
}
