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

// formatStatus renders a StatusReport as the lines the info command prints,
// in the layout documented in docs/sandboxes.md.
func formatStatus(r sandbox.StatusReport) []string {
	field := func(label, value string) string {
		return fmt.Sprintf("  %-13s %s", label, value)
	}
	spacey := func(s string) string { return strings.ReplaceAll(s, "\n", " ") }

	title := "Sandbox " + r.Name
	if r.Active {
		title += " (active)"
	}
	lines := []string{title}

	dir := r.Path
	if r.Workshop == "Missing" {
		dir += fmt.Sprintf(" (missing; remove the sandbox with 'my-workshop sandbox delete %s')", r.Name)
	}
	lines = append(lines, field("Directory:", dir))

	switch {
	case r.Workshop == "Unknown":
		lines = append(lines, field("Workshop:", "Unknown ("+spacey(r.WorkshopError)+")"))
	case r.Workshop == "Ready" && r.Hostname != "":
		lines = append(lines, field("Workshop:", "Ready, hostname "+r.Hostname))
	default:
		lines = append(lines, field("Workshop:", r.Workshop))
	}

	if r.Workshop != "Missing" {
		def := "matches the trusted copy"
		if r.DefinitionChange != "" {
			def = "changed in the sandbox (" + r.DefinitionChange + "); restored from the trusted copy"
		}
		lines = append(lines, field("Definition:", def))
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
	lines = append(lines, field("Base:", base))

	if r.SignedTip != "" {
		lines = append(lines, field("Signed tip:", shortSHA(r.SignedTip)))
	}

	at := r.LastFetch
	switch {
	case at == nil:
		lines = append(lines, field("Last fetch:", "never"))
	case at.Error == "":
		lines = append(lines, field("Last fetch:", at.At.UTC().Format("2006-01-02 15:04 UTC")+", passed verification"))
	default:
		lines = append(lines, field("Last fetch:", at.At.UTC().Format("2006-01-02 15:04 UTC")+", failed:"))
		for _, l := range strings.Split(at.Error, "\n") {
			lines = append(lines, "    "+l)
		}
	}

	if r.Workshop == "Missing" {
		return lines
	}

	var git string
	switch {
	case r.Workshop == "Unknown":
		git = "not available because Workshop could not report a status"
	case r.Workshop == "Stopped":
		git = "not available while the workshop is Stopped; start it with 'workshop start --project " + r.Path + "'"
	case r.Workshop != "Ready":
		git = "not available while the workshop is " + r.Workshop
	case r.Git == nil:
		git = "unavailable: " + spacey(r.GitError)
	}
	if git != "" {
		lines = append(lines, field("Git:", git))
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
	lines = append(lines, field("HEAD:", head))

	if r.WorkingDiff == nil {
		// Backward-compatible: sandbox-only display when comparison unavailable.
		const maxChanges = 20
		n := len(r.Git.Changes)
		switch n {
		case 0:
			lines = append(lines, field("Working tree:", "clean"))
		case 1:
			lines = append(lines, field("Working tree:", "1 changed or untracked path"))
		default:
			lines = append(lines, field("Working tree:", fmt.Sprintf("%d changed or untracked paths", n)))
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
			lines = append(lines, field("Working tree:", "clean (host and sandbox)"))
		} else {
			lines = append(lines, "  Working tree:")
			lines = append(lines, formatDiffCategory("Host", "not in sandbox", diff.HostOnly, maxChanges)...)
			lines = append(lines, formatDiffCategory("Sandbox", "not on host", diff.SandboxOnly, maxChanges)...)
			lines = append(lines, formatBothDiffer(diff.BothDiffer, maxChanges)...)
		}
	}

	if len(r.Git.Branches) == 0 {
		lines = append(lines, field("Branches:", "none"))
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
		case b.Unfetched == 1:
			state = "1 commit not fetched"
		default:
			state = fmt.Sprintf("%d commits not fetched", b.Unfetched)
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
		return append(lines, field("Branches:", "unavailable: "+err.Error()))
	}
	lines = append(lines, strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")...)
	return lines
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
