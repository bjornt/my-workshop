package sandbox

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/bjornt/my-workshop/internal/workshop"
)

// Staged and unstaged edits cross the boundary as `git diff --binary
// [--cached]` output. On pull the host parses each patch with
// `git apply --summary` and refuses any entry that carries a symbolic-link or
// submodule mode, a Workshop definition or additions path, or any path the
// untracked transfer would refuse, then Git applies the patch itself. On push
// the patches are streamed into a constant receive script that checks
// applicability inside the workshop before writing anything. See
// docs/adr/0007-working-state-as-verified-patches.md.

// patchEntry is one file touched by a patch, as reported by
// `git apply --summary`.
type patchEntry struct {
	op   string // create, delete, mode, rename, copy, rewrite
	mode string // entry mode for create/delete; new mode for mode-change
	src  string // source path for rename/copy
	path string // the path for create/delete/mode/rewrite; destination for rename/copy
}

// patchSummary parses `git apply --summary` output. Every line is the path
// work Git itself parsed out of the patch; any other shape is refused, so a
// crafted patch cannot smuggle a path past enforcement by changing the text.
func patchSummary(out string) ([]patchEntry, error) {
	var entries []patchEntry
	for _, line := range strings.Split(out, "\n") {
		if line == "" {
			continue
		}
		s := strings.TrimPrefix(line, " ")
		switch {
		case strings.HasPrefix(s, "create mode "):
			mode, path, err := parseModePath(strings.TrimPrefix(s, "create mode "))
			if err != nil {
				return nil, err
			}
			entries = append(entries, patchEntry{op: "create", mode: mode, path: path})
		case strings.HasPrefix(s, "delete mode "):
			mode, path, err := parseModePath(strings.TrimPrefix(s, "delete mode "))
			if err != nil {
				return nil, err
			}
			entries = append(entries, patchEntry{op: "delete", mode: mode, path: path})
		case strings.HasPrefix(s, "mode change "):
			_, to, path, err := parseModeChange(strings.TrimPrefix(s, "mode change "))
			if err != nil {
				return nil, err
			}
			entries = append(entries, patchEntry{op: "mode", mode: to, path: path})
		case strings.HasPrefix(s, "rename "):
			src, dst, err := parseRenameCopy(strings.TrimPrefix(s, "rename "))
			if err != nil {
				return nil, err
			}
			entries = append(entries, patchEntry{op: "rename", src: src, path: dst})
		case strings.HasPrefix(s, "copy "):
			src, dst, err := parseRenameCopy(strings.TrimPrefix(s, "copy "))
			if err != nil {
				return nil, err
			}
			entries = append(entries, patchEntry{op: "copy", src: src, path: dst})
		case strings.HasPrefix(s, "rewrite "):
			path, err := parsePercentPath(strings.TrimPrefix(s, "rewrite "))
			if err != nil {
				return nil, err
			}
			entries = append(entries, patchEntry{op: "rewrite", path: path})
		default:
			return nil, fmt.Errorf("unrecognized git apply summary line %q", sanitize(line))
		}
	}
	return entries, nil
}

// parseModePath reads `MODE PATH` where MODE is exactly six octal digits.
func parseModePath(s string) (mode, path string, err error) {
	if len(s) < 8 || s[6] != ' ' || !modePattern.MatchString(s[:6]) {
		return "", "", fmt.Errorf("unrecognized git apply summary line")
	}
	return s[:6], cUnquote(s[7:]), nil
}

// parseModeChange reads `OLD => NEW PATH`.
func parseModeChange(s string) (from, to, path string, err error) {
	if len(s) < 17 || s[6:10] != " => " || s[16] != ' ' ||
		!modePattern.MatchString(s[:6]) || !modePattern.MatchString(s[10:16]) {
		return "", "", "", fmt.Errorf("unrecognized git apply summary line")
	}
	return s[:6], s[10:16], cUnquote(s[17:]), nil
}

// parseRenameCopy reads `SOURCE => TARGET (N%)`. Git emits the percentage
// suffix only for rename and copy lines, and it is always last.
func parseRenameCopy(s string) (src, dst string, err error) {
	idx := strings.Index(s, " => ")
	if idx < 0 {
		return "", "", fmt.Errorf("unrecognized git apply summary line")
	}
	src = cUnquote(s[:idx])
	rest, ok := stripPercentSuffix(s[idx+4:])
	if !ok {
		return "", "", fmt.Errorf("unrecognized git apply summary line")
	}
	return src, cUnquote(rest), nil
}

// parsePercentPath reads `PATH (N%)`, used by the rewrite form.
func parsePercentPath(s string) (path string, err error) {
	rest, ok := stripPercentSuffix(s)
	if !ok {
		return "", fmt.Errorf("unrecognized git apply summary line")
	}
	return cUnquote(rest), nil
}

// stripPercentSuffix removes the trailing ` (N%)` of a rename, copy, or
// rewrite summary line, returning the path that precedes it.
func stripPercentSuffix(s string) (string, bool) {
	if !strings.HasSuffix(s, ")") {
		return "", false
	}
	open := strings.LastIndexByte(s, '(')
	if open == 0 || open < 0 || s[open-1] != ' ' {
		return "", false
	}
	inner := s[open+1 : len(s)-1]
	if len(inner) < 2 || inner[len(inner)-1] != '%' {
		return "", false
	}
	for _, c := range inner[:len(inner)-1] {
		if c < '0' || c > '9' {
			return "", false
		}
	}
	return s[:open-1], true
}

// cUnquote reverses a C-style quoted path. `git apply --summary` prints paths
// verbatim today, so this is defensive only: a quoted path never reaches it
// unchanged.
func cUnquote(s string) string {
	if len(s) < 2 || s[0] != '"' {
		return s
	}
	var b strings.Builder
	i := 1
	for i < len(s)-1 {
		c := s[i]
		if c != '\\' {
			b.WriteByte(c)
			i++
			continue
		}
		i++
		if i >= len(s)-1 {
			b.WriteByte('\\')
			break
		}
		switch s[i] {
		case 'a':
			b.WriteByte('\a')
		case 'b':
			b.WriteByte('\b')
		case 't':
			b.WriteByte('\t')
		case 'n':
			b.WriteByte('\n')
		case 'v':
			b.WriteByte('\v')
		case 'f':
			b.WriteByte('\f')
		case 'r':
			b.WriteByte('\r')
		case '\\':
			b.WriteByte('\\')
		case '"':
			b.WriteByte('"')
		default:
			if s[i] >= '0' && s[i] <= '7' {
				v := 0
				for n := 0; n < 3 && i < len(s)-1 && s[i] >= '0' && s[i] <= '7'; n, i = n+1, i+1 {
					v = v*8 + int(s[i]-'0')
				}
				b.WriteByte(byte(v))
				i--
			} else {
				b.WriteByte('\\')
				b.WriteByte(s[i])
			}
		}
		i++
	}
	return b.String()
}

// sourceModeInRepo returns the index mode of a tracked path, used to refuse a
// rename or copy whose source entry is a symbolic link or submodule: a rename
// or copy summary line carries no mode of its own.
func sourceModeInRepo(repo, path string) (string, bool) {
	out, err := runGit(repo, "ls-files", "-s", "--", path)
	if err != nil {
		return "", false
	}
	for _, line := range strings.Split(out, "\n") {
		meta, rest, ok := strings.Cut(line, "\t")
		fields := strings.Fields(meta)
		if ok && len(fields) == 3 && rest == path && modePattern.MatchString(fields[0]) {
			return fields[0], true
		}
	}
	return "", false
}

// entryProblems maps one summary entry to the refusal reasons it names, or no
// lines when it is acceptable. Every named path gets the untracked path rule,
// and every mode the untracked mode rule.
func entryProblems(repo string, e patchEntry) []string {
	var problems []string
	add := func(path string, reasons ...string) {
		for _, r := range reasons {
			if r != "" {
				problems = append(problems, "  "+sanitize(path)+": "+r)
			}
		}
	}
	switch e.op {
	case "create", "delete":
		add(e.path, modeProblem(e.mode), pathProblem(e.path))
	case "mode":
		add(e.path, modeProblem(e.mode), pathProblem(e.path))
	case "rename", "copy":
		add(e.src, pathProblem(e.src))
		add(e.path, pathProblem(e.path))
		if mode, ok := sourceModeInRepo(repo, e.src); ok {
			add(e.src, modeProblem(mode))
		} else {
			add(e.src, "is not a regular file")
		}
	case "rewrite":
		add(e.path, pathProblem(e.path))
	}
	return problems
}

// parseNumstat reads `git apply --numstat` output, one line per touched file.
// The two leading columns are numbers (or "-" for binary); the path is the
// rest of the line after the second tab.
func parseNumstat(out string) []string {
	var paths []string
	for _, line := range strings.Split(out, "\n") {
		if line == "" {
			continue
		}
		_, rest, ok := strings.Cut(line, "\t")
		if !ok {
			continue
		}
		_, path, ok := strings.Cut(rest, "\t")
		if !ok || path == "" {
			continue
		}
		paths = append(paths, cUnquote(path))
	}
	return paths
}

// hostPatchCheck is the outcome of checking one patch without applying it.
type hostPatchCheck struct {
	files   []string
	already bool
}

// checkHostPatch enforces the path and mode rules, then checks the patch with
// `git apply --check` (with `--index` for a staged patch). A check failure
// that a `--reverse --check` accepts means the edit is already applied and is
// reported as satisfied; any other failure is a refusal. Nothing is written.
// problems is non-nil when the patch must be refused; err is a non-refusal
// failure of the host's own Git.
func checkHostPatch(repo, patch string, staged bool) (hostPatchCheck, []string, error) {
	if patch == "" {
		return hostPatchCheck{}, nil, nil
	}
	out, err := runGitInput(repo, patch, "apply", "--summary")
	if err != nil {
		return hostPatchCheck{}, []string{"  patch does not apply"}, nil
	}
	entries, err := patchSummary(out)
	if err != nil {
		return hostPatchCheck{}, []string{"  " + err.Error()}, nil
	}

	// The summary only names structural entries (create, delete, mode change,
	// rename, copy), so the report and the path rule also need every touched
	// file, including plain content edits, from `git apply --numstat`.
	numstatOut, err := runGitInput(repo, patch, "apply", "--numstat")
	if err != nil {
		return hostPatchCheck{}, []string{"  patch does not apply"}, nil
	}
	files := parseNumstat(numstatOut)

	var problems []string
	seen := make(map[string]bool, len(files)+len(entries))
	add := func(line string) {
		if !seen[line] {
			seen[line] = true
			problems = append(problems, line)
		}
	}
	for _, e := range entries {
		for _, line := range entryProblems(repo, e) {
			add(line)
		}
	}
	for _, p := range files {
		if reason := pathProblem(p); reason != "" {
			add("  " + sanitize(p) + ": " + reason)
		}
	}
	if len(problems) > 0 {
		return hostPatchCheck{}, problems, nil
	}

	checkArgs := []string{"apply"}
	if staged {
		checkArgs = append(checkArgs, "--index")
	}
	checkArgs = append(checkArgs, "--check")
	_, checkErr := runGitInput(repo, patch, checkArgs...)
	if checkErr == nil {
		return hostPatchCheck{files: files}, nil, nil
	}

	reverseArgs := []string{"apply"}
	if staged {
		reverseArgs = append(reverseArgs, "--index")
	}
	reverseArgs = append(reverseArgs, "--reverse", "--check")
	if _, err := runGitInput(repo, patch, reverseArgs...); err == nil {
		return hostPatchCheck{files: files, already: true}, nil, nil
	}

	refused := applyFailPaths(checkErr.Error(), files)
	reasons := make([]string, 0, len(refused))
	for _, p := range refused {
		reasons = append(reasons, "  "+sanitize(p)+": patch does not apply")
	}
	return hostPatchCheck{}, reasons, nil
}

// applyHostPatch applies a patch that checkHostPatch accepted. already means
// the receiving side already has it, so nothing is applied.
func applyHostPatch(repo, patch string, staged, already bool) error {
	if already || patch == "" {
		return nil
	}
	args := []string{"apply"}
	if staged {
		args = append(args, "--index")
	}
	_, err := runGitInput(repo, patch, args...)
	return err
}

// applyFailPaths extracts the `PATH: patch does not apply` paths from Git's
// check failure, falling back to the summary's files when none can be read.
func applyFailPaths(gerr string, fallback []string) []string {
	var paths []string
	seen := make(map[string]bool, len(fallback))
	for _, line := range strings.Split(gerr, "\n") {
		const suffix = ": patch does not apply"
		if !strings.HasSuffix(line, suffix) {
			continue
		}
		p := strings.TrimPrefix(line, "error: ")
		p = strings.TrimSuffix(p, suffix)
		p = strings.TrimSpace(p)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		paths = append(paths, p)
	}
	if len(paths) == 0 {
		return fallback
	}
	return paths
}

// workingSnapshot is the sandbox's uncommitted state as one fetch captured
// it: the raw patches and the untracked-file bundle, before any check.
type workingSnapshot struct {
	Staged    string // `git diff --binary --cached` output; "" when none
	Unstaged  string // `git diff --binary` output; "" when none
	Untracked string // path of the untracked-file bundle; "" when none
}

// empty reports whether the snapshot holds no working state at all.
func (s workingSnapshot) empty() bool {
	return s.Staged == "" && s.Unstaged == "" && s.Untracked == ""
}

// workingDir is where the last fetch recorded the sandbox's working state.
func (p *Project) workingDir(name string) string {
	return filepath.Join(p.stateDir(name), "working")
}

// captureWorkingState reads the sandbox's staged and unstaged patches and
// bundles its untracked files inside the workshop, writing the bundle into
// tmp. Nothing is checked yet.
func (p *Project) captureWorkingState(name string, pw workshop.Workshop, objFmt, tmp string) (workingSnapshot, error) {
	var snap workingSnapshot
	var staged, unstaged bytes.Buffer
	if err := pw.ExecTo(&staged, "git", "-C", "/project", "diff", "--binary", "--cached"); err != nil {
		return snap, fmt.Errorf("could not read the staged edits of sandbox %q: %s", name, sanitize(err.Error()))
	}
	if err := pw.ExecTo(&unstaged, "git", "-C", "/project", "diff", "--binary"); err != nil {
		return snap, fmt.Errorf("could not read the unstaged edits of sandbox %q: %s", name, sanitize(err.Error()))
	}
	snap.Staged = staged.String()
	snap.Unstaged = unstaged.String()
	bundlePath, empty, err := p.fetchUntrackedBundle(name, pw, objFmt, nil, tmp)
	if err != nil {
		return snap, err
	}
	if !empty {
		snap.Untracked = bundlePath
	}
	return snap, nil
}

// storeWorkingState records snap in workingDir, replacing the previous
// record: staged.patch, unstaged.patch, and untracked.bundle when there is
// one. It writes a sibling directory first and renames it into place.
func (p *Project) storeWorkingState(name string, snap workingSnapshot) error {
	dir := p.workingDir(name)
	next := dir + ".new"
	if err := os.RemoveAll(next); err != nil {
		return err
	}
	if err := os.MkdirAll(next, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(next, "staged.patch"), []byte(snap.Staged), 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(next, "unstaged.patch"), []byte(snap.Unstaged), 0o600); err != nil {
		return err
	}
	if snap.Untracked != "" {
		src, err := os.Open(snap.Untracked)
		if err != nil {
			return err
		}
		dst, err := os.Create(filepath.Join(next, "untracked.bundle"))
		if err != nil {
			src.Close()
			return err
		}
		_, copyErr := io.Copy(dst, src)
		closeErr := dst.Close()
		if srcErr := src.Close(); srcErr != nil && copyErr == nil {
			copyErr = srcErr
		}
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
	}
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	return os.Rename(next, dir)
}

// loadWorkingState returns the working state the last fetch recorded.
func (p *Project) loadWorkingState(name string) (workingSnapshot, error) {
	var snap workingSnapshot
	dir := p.workingDir(name)
	if _, err := os.Stat(dir); err != nil {
		if os.IsNotExist(err) {
			return snap, fmt.Errorf("sandbox %q has no recorded working state; run 'my-workshop changes fetch %s' first", name, name)
		}
		return snap, err
	}
	staged, err := os.ReadFile(filepath.Join(dir, "staged.patch"))
	if err != nil {
		return snap, err
	}
	unstaged, err := os.ReadFile(filepath.Join(dir, "unstaged.patch"))
	if err != nil {
		return snap, err
	}
	snap.Staged = string(staged)
	snap.Unstaged = string(unstaged)
	if _, err := os.Stat(filepath.Join(dir, "untracked.bundle")); err == nil {
		snap.Untracked = filepath.Join(dir, "untracked.bundle")
	} else if !os.IsNotExist(err) {
		return snap, err
	}
	return snap, nil
}

// applyWorkingStateToEscrow writes snap into the freshly checked-out escrow
// under the same rules as pullState: staged edits into its index and
// working tree, unstaged edits into its working tree, untracked files as
// regular files. A refusal is reported in the returned lines and leaves the
// refused part out; only a failure of host Git itself is an error. tmp is
// the fetch's scratch directory.
func (p *Project) applyWorkingStateToEscrow(esc, name string, snap workingSnapshot, objFmt, tmp string) ([]string, error) {
	if snap.empty() {
		return nil, nil
	}
	notApplied := func(problems []string) []string {
		lines := []string{fmt.Sprintf("Working state of sandbox %s was not applied in the escrow:", name)}
		lines = append(lines, problems...)
		lines = append(lines, "'my-workshop changes pull' checks it again against your repository.")
		return lines
	}

	stagedCheck, stagedProblems, err := checkHostPatch(esc, snap.Staged, true)
	if err != nil {
		return nil, err
	}
	if stagedProblems != nil {
		return notApplied(stagedProblems), nil
	}
	unstagedCheck, unstagedProblems, err := checkHostPatch(esc, snap.Unstaged, false)
	if err != nil {
		return nil, err
	}
	if unstagedProblems != nil {
		return notApplied(unstagedProblems), nil
	}

	if err := applyHostPatch(esc, snap.Staged, true, stagedCheck.already); err != nil {
		return nil, fmt.Errorf("could not apply the working state of sandbox %q in the escrow: %s", name, sanitize(err.Error()))
	}
	if err := applyHostPatch(esc, snap.Unstaged, false, unstagedCheck.already); err != nil {
		return nil, fmt.Errorf("could not apply the working state of sandbox %q in the escrow: %s", name, sanitize(err.Error()))
	}

	lines := []string{fmt.Sprintf("Working state of sandbox %s in the escrow:", name)}
	for _, f := range stagedCheck.files {
		lines = append(lines, "  "+sanitize(f)+": staged")
	}
	for _, f := range unstagedCheck.files {
		lines = append(lines, "  "+sanitize(f)+": unstaged")
	}

	if snap.Untracked != "" {
		// Never tmp itself: it already holds the branch quarantine the
		// bundle fetch built, and the untracked import must reinitialise
		// nothing there.
		dir := filepath.Join(tmp, "untracked-escrow")
		if err := os.Mkdir(dir, 0o700); err != nil {
			return nil, err
		}
		entries, _, err := p.importUntrackedEntries(esc, name, snap.Untracked, objFmt, dir, false)
		if err != nil {
			lines = append(lines, "  untracked files were not copied into the escrow:")
			for _, line := range strings.Split(err.Error(), "\n") {
				lines = append(lines, "    "+line)
			}
		} else {
			for _, e := range entries {
				lines = append(lines, "  "+sanitize(e.Path)+": untracked")
			}
		}
	}
	return lines, nil
}

// pullState brings the state a fetch recorded — the sandbox's staged edits,
// unstaged edits, and untracked files — into the host, in that order. Both
// patches are checked before either is applied; refusals write nothing. The
// untracked half reuses the verified bundle transport. A transfer that moves
// nothing prints the empty note.
func (p *Project) pullState(name string, snap workingSnapshot, force bool, log Logger) error {
	staged, unstaged := snap.Staged, snap.Unstaged

	stagedCheck, stagedProblems, err := checkHostPatch(p.Repo, staged, true)
	if err != nil {
		return err
	}
	if stagedProblems != nil {
		return refusal(pullStateRefusal(name), stagedProblems, "Nothing was written to "+p.Repo+".", false)
	}
	unstagedCheck, unstagedProblems, err := checkHostPatch(p.Repo, unstaged, false)
	if err != nil {
		return err
	}
	if unstagedProblems != nil {
		return refusal(pullStateRefusal(name), unstagedProblems, "Nothing was written to "+p.Repo+".", false)
	}

	// Both checks passed; apply both before the untracked half.
	if err := applyHostPatch(p.Repo, staged, true, stagedCheck.already); err != nil {
		return fmt.Errorf("could not apply the staged edits of sandbox %q: %s", name, sanitize(err.Error()))
	}
	if err := applyHostPatch(p.Repo, unstaged, false, unstagedCheck.already); err != nil {
		return fmt.Errorf("could not apply the unstaged edits of sandbox %q: %s", name, sanitize(err.Error()))
	}

	var report []string
	appendReport := func(files []string, applied bool, kind string) {
		state := "applied (" + kind + ")"
		if applied {
			state = "already applied (" + kind + ")"
		}
		for _, f := range files {
			report = append(report, "  "+sanitize(f)+": "+state)
		}
	}
	if len(stagedCheck.files) > 0 {
		appendReport(stagedCheck.files, stagedCheck.already, "staged")
	}
	if len(unstagedCheck.files) > 0 {
		appendReport(unstagedCheck.files, unstagedCheck.already, "unstaged")
	}

	headerPrinted := false
	printHeader := func() {
		if headerPrinted {
			return
		}
		headerPrinted = true
		log(fmt.Sprintf("Working state from sandbox %s:", name))
	}
	for _, line := range report {
		printHeader()
		log(line)
	}

	// The untracked half runs under its own all-or-nothing rules after the
	// patches, exactly as today's file-only transfer does.
	objFmt, err := runGit(p.Repo, "rev-parse", "--show-object-format")
	if err != nil {
		return err
	}
	objFmt = strings.TrimSpace(objFmt)
	tmp, err := p.scratchDir("pull-state-" + name + "-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	if snap.Untracked != "" {
		entries, states, err := p.importUntrackedEntries(p.Repo, name, snap.Untracked, objFmt, tmp, force)
		if err != nil {
			return err
		}
		for i, e := range entries {
			printHeader()
			log("  " + sanitize(e.Path) + ": " + states[i])
		}
	}

	if !headerPrinted {
		log(fmt.Sprintf("No working-tree state in sandbox %s.", name))
	}
	return nil
}

func pullStateRefusal(name string) string {
	return fmt.Sprintf("working state from sandbox %q was not pulled:", name)
}

// pushState moves the host's staged edits, unstaged edits, and untracked files
// into the sandbox after the commits, in that order. The patch stream is
// framed with its two byte sizes as arguments and the raw concatenation of the
// patches on stdin, so the receive script can split arbitrary binary patches
// exactly. A refused patch writes nothing in the sandbox and skips the
// untracked half.
func (p *Project) pushState(name string, pw workshop.Workshop, force bool, log Logger) error {
	tmp, err := p.scratchDir("push-state-" + name + "-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	stagedPath := filepath.Join(tmp, "staged.patch")
	unstagedPath := filepath.Join(tmp, "unstaged.patch")
	if err := writePatch(p.Repo, stagedPath, "diff", "--binary", "--cached"); err != nil {
		return err
	}
	if err := writePatch(p.Repo, unstagedPath, "diff", "--binary"); err != nil {
		return err
	}
	stagedN, err := fileLen(stagedPath)
	if err != nil {
		return err
	}
	unstagedN, err := fileLen(unstagedPath)
	if err != nil {
		return err
	}

	// Enumerate the untracked half first, so a host-side refusal or the
	// unscoped warning always precedes anything sent to the workshop.
	entries, problems, err := p.hostUntrackedEntries(nil)
	if err != nil {
		return err
	}
	if len(problems) > 0 {
		return refusal(fmt.Sprintf("untracked files were not pushed to sandbox %q:", name), problems, "Nothing was sent to the sandbox.", false)
	}
	if len(entries) > 0 {
		log(fmt.Sprintf("warning: pushing every untracked, non-ignored file to sandbox %s; keep secrets ignored, or select files with '--paths PATH...'", name))
	}

	if stagedN > 0 || unstagedN > 0 {
		stream, err := os.Create(filepath.Join(tmp, "state.stream"))
		if err != nil {
			return err
		}
		if err := copyFileInto(stream, stagedPath); err != nil {
			stream.Close()
			return err
		}
		if err := copyFileInto(stream, unstagedPath); err != nil {
			stream.Close()
			return err
		}
		if err := stream.Close(); err != nil {
			return err
		}
		f, err := os.Open(stream.Name())
		if err != nil {
			return err
		}
		var answer bytes.Buffer
		execErr := pw.ExecFrom(f, &answer,
			"sh", "-c", stateReceiveScript, "sh", "/project", fmt.Sprintf("%d", stagedN), fmt.Sprintf("%d", unstagedN))
		closeErr := f.Close()
		if execErr != nil {
			if paths := applyFailPaths(execErr.Error(), nil); len(paths) > 0 {
				var reasons []string
				for _, path := range paths {
					reasons = append(reasons, "  "+sanitize(path)+": patch does not apply")
				}
				return refusal(fmt.Sprintf("working state was not pushed to sandbox %q:", name), reasons, "Nothing was written in the sandbox.", false)
			}
			return fmt.Errorf("could not deliver working state to sandbox %q: %s", name, sanitize(execErr.Error()))
		}
		if closeErr != nil {
			return closeErr
		}
		if err := checkStateAnswer(name, answer.String()); err != nil {
			return err
		}
	}

	if len(entries) > 0 {
		return p.deliverUntrackedPush(name, entries, force, pw, log)
	}
	return nil
}

// writePatch writes `git args...` stdout into path.
func writePatch(repo, path string, args ...string) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	if err := runGitTo(repo, f, args...); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// fileLen returns the size of path in bytes.
func fileLen(path string) (int64, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	return fi.Size(), nil
}

// copyFileInto appends src's bytes to w.
func copyFileInto(w io.Writer, src string) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(w, f)
	return err
}

// checkStateAnswer verifies the receive script's verdict line: one token per
// patch, each one of ok, already, or empty.
func checkStateAnswer(name, out string) error {
	tokens := strings.Fields(strings.TrimSpace(out))
	unexpected := func() error {
		return fmt.Errorf("sandbox %q gave an unexpected answer while receiving working state; files in the sandbox may have changed", name)
	}
	if len(tokens) != 2 {
		return unexpected()
	}
	for _, t := range tokens {
		switch t {
		case "ok", "already", "empty":
		default:
			return unexpected()
		}
	}
	return nil
}

// stateReceiveScript runs inside the workshop as
// `sh -c stateReceiveScript sh /project STAGED UNSTAGED` with the raw
// concatenation of the staged and unstaged patches on stdin. It splits them
// by byte count, checks both before applying either (with the same reverse
// probe the pull side uses), and prints one verdict per patch: ok, already,
// or empty. A genuine mismatch prints the failing paths to stderr, writes
// nothing, and exits nonzero.
const stateReceiveScript = `cd "$1" || exit 1
n=$2; m=$3
t=$(mktemp -d) || exit 1
trap 'rm -rf "$t"' EXIT
cat > "$t/stream"
head -c "$n" "$t/stream" > "$t/staged"
tail -c +"$((n + 1))" "$t/stream" > "$t/unstaged"
check_one() {
	if [ ! -s "$1" ]; then echo empty; return 0; fi
	if git apply $2 --check "$1" 2>"$t/err"; then echo ok; return 0; fi
	if git apply $2 --reverse --check "$1" 2>"$t/err"; then echo already; return 0; fi
	cat "$t/err" >&2
	return 1
}
s=; u=; failed=
s=$(check_one "$t/staged" --index) || failed=1
u=$(check_one "$t/unstaged" "") || failed=1
if [ -n "$failed" ]; then exit 1; fi
if [ "$s" = ok ]; then git apply --index "$t/staged"; fi
if [ "$u" = ok ]; then git apply "$t/unstaged"; fi
echo "$s $u"`
