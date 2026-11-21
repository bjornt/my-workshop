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

// runStatus implements `my-workshop status` and `my-workshop sandbox status`;
// prog is the command name used in usage messages.
func runStatus(argv []string, ws workshop.Workshop, log yamlconfig.Logger, prog string) error {
	fs := flag.NewFlagSet(prog, flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprintf(fs.Output(), "usage: %s [NAME]\n", fs.Name()) }
	if err := parseSandboxFlags(fs, argv); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil // the usage was printed to stdout, as the bare parser does
		}
		return err
	}
	if fs.NArg() > 1 {
		return fmt.Errorf("usage: %s [NAME]", prog)
	}

	p, err := sandbox.OpenProject(".")
	if err != nil {
		return err
	}
	r, err := p.Status(fs.Arg(0), ws)
	if err != nil {
		return err
	}
	for _, line := range formatStatus(r) {
		log(line)
	}
	return nil
}

// formatStatus renders a StatusReport as the lines the status command
// prints, in the layout documented in docs/sandboxes.md.
func formatStatus(r sandbox.StatusReport) []string {
	field := func(label, value string) string {
		return fmt.Sprintf("  %-13s %s", label, value)
	}
	short := func(sha string) string {
		if len(sha) > 7 {
			return sha[:7]
		}
		return sha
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

	base := short(r.Base)
	switch {
	case r.BaseRef == "":
		base += " (no base ref)"
	case r.BaseRefRemote:
		base += " (base ref " + r.BaseRef + ")"
	default:
		base += " (base branch " + r.BaseRef + ")"
	}
	lines = append(lines, field("Base:", base))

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
		head = r.Git.HeadBranch + " at " + short(r.Git.HeadCommit)
	case r.Git.HeadBranch != "":
		head = r.Git.HeadBranch + " (no commits yet)"
	case r.Git.HeadCommit != "":
		head = "detached at " + short(r.Git.HeadCommit)
	}
	lines = append(lines, field("HEAD:", head))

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
			state = "does not contain the base " + short(r.Base) + "; the next fetch will reject it"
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
		fmt.Fprintf(tw, "    %s\t%s\t%s\n", b.Name, short(b.Tip), state)
	}
	if err := tw.Flush(); err != nil {
		return append(lines, field("Branches:", "unavailable: "+err.Error()))
	}
	lines = append(lines, strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")...)
	return lines
}
