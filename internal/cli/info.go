package cli

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/bjornt/my-workshop/internal/sandbox"
	"github.com/bjornt/my-workshop/internal/workshop"
	"github.com/bjornt/my-workshop/internal/yamlconfig"
)

// shortSHA abbreviates a full commit SHA for display.
func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// runInfo implements `my-workshop info [NAME|--all]`: the status report for
// one sandbox, or the table of every sandbox of this repository.
func runInfo(argv []string, ws workshop.Workshop, log yamlconfig.Logger) error {
	fs := flag.NewFlagSet("my-workshop info", flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprintf(fs.Output(), "usage: my-workshop info [NAME|--all]\n") }
	all := fs.Bool("all", false, "List every sandbox of this repository")
	if err := parseSandboxFlags(fs, argv); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil // the usage was printed to stdout, as the bare parser does
		}
		return err
	}
	if fs.NArg() > 1 || (*all && fs.NArg() == 1) {
		return errors.New("usage: my-workshop info [NAME|--all]")
	}

	p, err := sandbox.OpenProject(".")
	if err != nil {
		return err
	}
	if *all {
		return runInfoAll(p, ws, log)
	}

	name, err := p.ResolveName(fs.Arg(0))
	if err != nil {
		// A branch with no sandbox yet is a report, not a failure: print
		// where a workshop would live and exit successfully.
		if fs.Arg(0) == "" {
			if branch := sandbox.CurrentBranch(p.Repo); branch != "" {
				log(fmt.Sprintf("No workshop for branch %q.", branch))
				log(fmt.Sprintf("'my-workshop launch' creates it at %s", p.TreeDir(sandbox.BranchSandboxName(branch))))
				return nil
			}
		}
		return err
	}
	r, err := p.Status(name, ws)
	if err != nil {
		return err
	}
	for _, line := range formatStatus(r) {
		log(line)
	}
	return nil
}

// runInfoAll prints the table of every sandbox of the project; the BRANCH
// column shows each sandbox's recorded host branch ("-" when untied).
func runInfoAll(p *sandbox.Project, ws workshop.Workshop, log yamlconfig.Logger) error {
	entries, err := p.List(ws)
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		log(fmt.Sprintf("No sandboxes for %s. Create one with 'my-workshop launch'.", p.Repo))
		return nil
	}

	var out strings.Builder
	tw := tabwriter.NewWriter(&out, 0, 8, 2, ' ', 0)
	fmt.Fprintln(tw, "  NAME\tSTATUS\tBRANCH\tPATH")
	for _, e := range entries {
		marker := "  "
		if e.Active {
			marker = "* "
		}
		branch := e.HostBranch
		if branch == "" {
			branch = "-"
		}
		fmt.Fprintf(tw, "%s%s\t%s\t%s\t%s\n", marker, e.Name, e.Status, branch, e.Path)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	for _, line := range strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n") {
		log(line)
	}
	return nil
}

// statusField renders one labelled report line.
func statusField(label, value string) string {
	return fmt.Sprintf("  %-13s %s", label, value)
}

// oneLine replaces newlines so a multi-line value fits one report line.
func oneLine(s string) string { return strings.ReplaceAll(s, "\n", " ") }

// formatStatus renders a StatusReport as the lines the info command prints,
// in the layout documented in docs/sandboxes.md.
func formatStatus(r sandbox.StatusReport) []string {
	title := "Sandbox " + r.Name
	if r.Active {
		title += " (active)"
	}
	lines := []string{title}

	dir := r.Path
	if r.Workshop == "Missing" {
		dir += fmt.Sprintf(" (missing; remove the sandbox with 'my-workshop sandbox delete %s')", r.Name)
	}
	lines = append(lines, statusField("Directory:", dir))

	switch {
	case r.Workshop == "Unknown":
		lines = append(lines, statusField("Workshop:", "Unknown ("+oneLine(r.WorkshopError)+")"))
	case r.Workshop == "Ready" && r.Hostname != "":
		lines = append(lines, statusField("Workshop:", "Ready, hostname "+r.Hostname))
	default:
		lines = append(lines, statusField("Workshop:", r.Workshop))
	}

	if r.Workshop != "Missing" {
		def := "matches the trusted copy"
		if r.DefinitionChange != "" {
			def = "changed in the sandbox (" + r.DefinitionChange + "); restored from the trusted copy"
		}
		lines = append(lines, statusField("Definition:", def))
	}

	base := shortSHA(r.Base)
	switch {
	case r.BaseRef == "":
		base += " (no base ref)"
	case r.BaseRefRemote:
		base += " (base ref " + r.BaseRef + ")"
	default:
		base += " (base branch " + r.BaseRef
		if r.HostAhead > 0 {
			noun := "commits"
			if r.HostAhead == 1 {
				noun = "commit"
			}
			base += fmt.Sprintf(", %d %s ahead", r.HostAhead, noun)
		}
		base += ")"
	}
	lines = append(lines, statusField("Base:", base))

	if r.SignedTip != "" {
		lines = append(lines, statusField("Signed tip:", shortSHA(r.SignedTip)))
	}

	at := r.LastFetch
	switch {
	case at == nil:
		lines = append(lines, statusField("Last fetch:", "never"))
	case at.Error == "":
		lines = append(lines, statusField("Last fetch:", at.At.UTC().Format("2006-01-02 15:04 UTC")+", passed verification"))
	default:
		lines = append(lines, statusField("Last fetch:", at.At.UTC().Format("2006-01-02 15:04 UTC")+", failed:"))
		for _, l := range strings.Split(at.Error, "\n") {
			lines = append(lines, "    "+l)
		}
	}

	lines = append(lines, formatEscrow(r)...)
	lines = append(lines, formatGit(r)...)
	if next := nextSteps(r); len(next) > 0 {
		lines = append(lines, "  Next:")
		for _, n := range next {
			lines = append(lines, "    "+n)
		}
	}
	return lines
}

// formatGit renders the Git-derived lines of the report.
func formatGit(r sandbox.StatusReport) []string {
	if r.Workshop == "Missing" {
		return nil
	}
	var lines []string

	var git string
	switch {
	case r.Workshop == "Unknown":
		git = "not available because Workshop could not report a status"
	case r.Workshop == "Stopped":
		git = "not available while the workshop is Stopped; start it with 'workshop start --project " + r.Path + "'"
	case r.Workshop != "Ready":
		git = "not available while the workshop is " + r.Workshop
	case r.Git == nil:
		git = "unavailable: " + oneLine(r.GitError)
	}
	if git != "" {
		lines = append(lines, statusField("Git:", git))
		return lines
	}

	head := "unknown"
	switch {
	case r.Git.HeadBranch != "" && r.Git.HeadCommit != "":
		head = r.Git.HeadBranch + " at " + shortSHA(r.Git.HeadCommit)
	case r.Git.HeadBranch != "":
		head = r.Git.HeadBranch + " (no commits yet)"
	case r.Git.HeadCommit != "":
		head = "detached at " + shortSHA(r.Git.HeadCommit)
	}
	lines = append(lines, statusField("HEAD:", head))

	if r.WorkingDiff == nil {
		// Backward-compatible: sandbox-only display when comparison unavailable.
		const maxChanges = 20
		n := len(r.Git.Changes)
		switch n {
		case 0:
			lines = append(lines, statusField("Working tree:", "clean"))
		case 1:
			lines = append(lines, statusField("Working tree:", "1 changed or untracked path"))
		default:
			lines = append(lines, statusField("Working tree:", fmt.Sprintf("%d changed or untracked paths", n)))
		}
		for _, c := range r.Git.Changes[:min(n, maxChanges)] {
			lines = append(lines, "    "+c)
		}
		if n > maxChanges {
			lines = append(lines, fmt.Sprintf("    … and %d more", n-maxChanges))
		}
	} else {
		diff := r.WorkingDiff
		if len(diff.HostOnly) == 0 && len(diff.SandboxOnly) == 0 && len(diff.BothDiffer) == 0 {
			lines = append(lines, statusField("Working tree:", "clean (host and sandbox)"))
		} else {
			lines = append(lines, "  Working tree:")
			lines = append(lines, formatDiffCategory("Host", "not in sandbox", diff.HostOnly, maxChanges)...)
			lines = append(lines, formatDiffCategory("Sandbox", "not on host", diff.SandboxOnly, maxChanges)...)
			lines = append(lines, formatBothDiffer(diff.BothDiffer, maxChanges)...)
		}
	}

	if len(r.Git.Branches) == 0 {
		lines = append(lines, statusField("Branches:", "none"))
		return lines
	}
	lines = append(lines, "  Branches:")
	var buf bytes.Buffer
	tw := tabwriter.NewWriter(&buf, 0, 8, 2, ' ', 0)
	for _, b := range r.Git.Branches {
		var state string
		switch {
		case !b.ContainsBase:
			state = "does not contain the base " + shortSHA(r.Base) + "; the next fetch will reject it"
			if r.BaseFromPush {
				state += " (rebase or merge it onto host/" + r.BaseRef + ")"
			}
		case b.Unfetched == 0:
			state = "nothing to fetch"
		default:
			state = commitsNotFetched(b.Unfetched, r.Escrow != nil)
		}
		if r.HostAhead > 0 && r.BaseRef != "" && b.Name == "sandbox/"+r.Name {
			noun := "commits"
			if r.HostAhead == 1 {
				noun = "commit"
			}
			state += fmt.Sprintf(" — merge host/%s to pick up %d host %s", r.BaseRef, r.HostAhead, noun)
		}
		fmt.Fprintf(tw, "    %s\t%s\t%s\n", b.Name, shortSHA(b.Tip), state)
	}
	if r.HostAhead > 0 && r.HostTip != "" && r.BaseRef != "" {
		noun := "commits"
		if r.HostAhead == 1 {
			noun = "commit"
		}
		fmt.Fprintf(tw, "    %s (host)\t%s\t%d %s ahead\n", r.BaseRef, shortSHA(r.HostTip), r.HostAhead, noun)
	}
	if err := tw.Flush(); err != nil {
		return append(lines, statusField("Branches:", "unavailable: "+err.Error()))
	}
	lines = append(lines, strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")...)
	return lines
}

// commitsNotFetched renders a branch's commit count that the next fetch
// would bring: "since the last fetch" once an escrow exists.
func commitsNotFetched(n int, fetched bool) string {
	noun := "commits"
	if n == 1 {
		noun = "commit"
	}
	if fetched {
		return fmt.Sprintf("%d %s since the last fetch", n, noun)
	}
	return fmt.Sprintf("%d %s not fetched", n, noun)
}

// formatEscrow renders the Escrow: line and the Fetched: block.
func formatEscrow(r sandbox.StatusReport) []string {
	if r.Escrow == nil {
		return []string{statusField("Escrow:", "none yet; 'my-workshop changes fetch' creates it")}
	}
	lines := []string{statusField("Escrow:", r.Escrow.Path)}
	switch {
	case r.EscrowError != "":
		return append(lines, statusField("Fetched:", "unavailable: "+oneLine(r.EscrowError)))
	case len(r.Escrow.Branches) == 0:
		return append(lines, statusField("Fetched:", "none"))
	}
	lines = append(lines, "  Fetched:")
	for _, b := range r.Escrow.Branches {
		line := fmt.Sprintf("    %s (%s): %s", b.Name, shortSHA(b.Tip), countSinceBase(b.Count))
		if b.Count > 0 {
			if b.Integrated {
				line += ", integrated"
			} else {
				line += ", not integrated"
			}
		}
		if r.Git != nil && !branchPresent(r.Git.Branches, b.Name) {
			line += ", no longer in the sandbox"
		}
		lines = append(lines, line)
		for _, c := range b.Commits {
			lines = append(lines, fmt.Sprintf("      %s %s%s %s",
				shortSHA(c.SHA), c.Subject, c.Flags, signatureFlag(c.Signature, c.Signer)))
		}
		if b.Count > len(b.Commits) {
			lines = append(lines, fmt.Sprintf("      … and %d more", b.Count-len(b.Commits)))
		}
		if b.Name == "sandbox/"+r.Name && b.Count > 0 && !b.Integrated && hasUnsigned(b.Commits) {
			lines = append(lines, "      unsigned: 'my-workshop changes pull --re-sign' signs these commits as they land")
		}
	}
	return lines
}

// countSinceBase renders the number of commits an escrow branch has beyond
// the base it was fetched against.
func countSinceBase(n int) string {
	switch n {
	case 0:
		return "no commits since the base"
	case 1:
		return "1 commit since the base"
	}
	return fmt.Sprintf("%d commits since the base", n)
}

// branchPresent reports whether the sandbox's branch list has name.
func branchPresent(branches []sandbox.BranchStatus, name string) bool {
	for _, b := range branches {
		if b.Name == name {
			return true
		}
	}
	return false
}

// hasUnsigned reports whether any listed commit is unsigned.
func hasUnsigned(commits []sandbox.EscrowCommit) bool {
	for _, c := range commits {
		if c.Signature == "N" {
			return true
		}
	}
	return false
}

// signatureFlag renders Git's %G? code as the bracketed flag info prints.
func signatureFlag(code, signer string) string {
	with := func(label string) string {
		if signer == "" {
			return "[" + label + "]"
		}
		return "[" + label + ": " + signer + "]"
	}
	switch code {
	case "G":
		return with("signed")
	case "U":
		return with("signed, unknown validity")
	case "X":
		return with("signed, signature expired")
	case "Y":
		return with("signed, key expired")
	case "R":
		return with("signed, key revoked")
	case "B":
		return "[bad signature]"
	case "E":
		return "[signature not checked: key or tool missing]"
	case "N":
		return "[unsigned]"
	}
	return "[signature status " + code + "]"
}

// nextSteps lists the commands info suggests, in order: fetch new sandbox
// commits, review and integrate the escrow's main branch, and bring in its
// other branches.
func nextSteps(r sandbox.StatusReport) []string {
	var steps []string
	if r.Git != nil {
		for _, b := range r.Git.Branches {
			if b.ContainsBase && b.Unfetched > 0 {
				steps = append(steps, "my-workshop changes fetch  (the sandbox has commits that are not in the escrow)")
				break
			}
		}
	}
	if r.Escrow == nil || r.EscrowError != "" {
		return steps
	}
	main := "sandbox/" + r.Name
	for _, b := range r.Escrow.Branches {
		if b.Name != main || b.Count == 0 || b.Integrated {
			continue
		}
		steps = append(steps, fmt.Sprintf("git -C %s log -p @{upstream}..  (review the fetched commits)", r.Escrow.QuotedPath))
		if r.HostBranch != "" {
			steps = append(steps, fmt.Sprintf("my-workshop changes pull --no-fetch  (integrate the fetched commits into %s)", r.HostBranch))
		} else {
			steps = append(steps, fmt.Sprintf("git fetch %s sandbox/%s && git merge FETCH_HEAD  (integrate by hand; the sandbox is not tied to a branch)", r.Escrow.QuotedPath, r.Name))
		}
		break
	}
	for _, b := range r.Escrow.Branches {
		if b.Name == main || b.Count == 0 || b.Integrated {
			continue
		}
		steps = append(steps, fmt.Sprintf("git fetch %s %s:%s  (bring in branch %s)", r.Escrow.QuotedPath, b.Name, b.Name, b.Name))
	}
	return steps
}

const maxChanges = 20

// formatDiffCategory formats one category of the working-tree diff.
func formatDiffCategory(label, qualifier string, entries []string, max int) []string {
	if len(entries) == 0 {
		return nil
	}
	var lines []string
	n := len(entries)
	noun := "paths"
	if n == 1 {
		noun = "path"
	}
	lines = append(lines, fmt.Sprintf("    %s (%d %s %s):", label, n, noun, qualifier))
	show := entries
	if n > max {
		show = entries[:max]
	}
	for _, e := range show {
		lines = append(lines, "      "+e)
	}
	if n > max {
		lines = append(lines, fmt.Sprintf("      … and %d more", n-max))
	}
	return lines
}

// formatBothDiffer formats the both-differ category of the working-tree diff.
func formatBothDiffer(entries []sandbox.BothDiffEntry, max int) []string {
	if len(entries) == 0 {
		return nil
	}
	n := len(entries)
	noun := "paths"
	if n == 1 {
		noun = "path"
	}

	// Determine the age label.
	hostNewer, sandboxNewer, ageUnknown := 0, 0, 0
	for _, e := range entries {
		if !e.AgeKnown {
			ageUnknown++
		} else if e.HostNewer {
			hostNewer++
		} else {
			sandboxNewer++
		}
	}
	ageLabel := ""
	switch {
	case ageUnknown > 0 && hostNewer == 0 && sandboxNewer == 0:
		ageLabel = "age unknown"
	case ageUnknown > 0:
		ageLabel = "ages vary"
	default:
		if hostNewer > 0 && sandboxNewer == 0 {
			ageLabel = "host newer"
		} else if sandboxNewer > 0 && hostNewer == 0 {
			ageLabel = "sandbox newer"
		} else {
			ageLabel = "ages vary"
		}
	}

	var lines []string
	lines = append(lines, fmt.Sprintf("    Both modified (%d %s, %s):", n, noun, ageLabel))
	show := entries
	if n > max {
		show = entries[:max]
	}
	for _, e := range show {
		lines = append(lines, "      "+e.Line)
	}
	if n > max {
		lines = append(lines, fmt.Sprintf("      … and %d more", n-max))
	}
	return lines
}
