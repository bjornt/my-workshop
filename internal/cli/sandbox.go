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

// sandboxUsage is the help text for the sandbox command family.
const sandboxUsage = `usage: my-workshop sandbox <command> [options]

Work in isolated sandboxes: independent clones of this repository, each with its own workshop.

Commands:
  create [NAME] [--from REF] [--base IMAGE]  Clone the repository into a new sandbox and launch its workshop
  list                                       List this repository's sandboxes
  switch NAME                                Make NAME the active sandbox
  delete NAME [--force]                      Remove a sandbox's workshop, clone, and escrow (refuses while work is not integrated)
`

// runSandbox dispatches the sandbox command family.
func runSandbox(argv []string, ws workshop.Workshop, log yamlconfig.Logger) error {
	if len(argv) == 0 {
		return errors.New(strings.TrimRight(sandboxUsage, "\n"))
	}
	switch argv[0] {
	case "-h", "--help", "help":
		fmt.Print(sandboxUsage)
		return nil
	}

	args := argv[1:]
	switch argv[0] {
	case "create":
		return runSandboxCreate(args, ws, log)
	case "list":
		return runSandboxList(args, ws, log)
	case "status":
		return errors.New("'my-workshop sandbox status' was replaced by 'my-workshop info'")
	case "switch":
		return runSandboxSwitch(args, log)
	case "delete":
		return runSandboxDelete(args, ws, log)
	default:
		return fmt.Errorf("unknown sandbox command %q\n%s", argv[0], strings.TrimRight(sandboxUsage, "\n"))
	}
}

// parseSandboxFlags parses args with the given flag set, printing help like
// the bare parser and surfacing the captured output on errors.
func parseSandboxFlags(fs *flag.FlagSet, args []string, valueFlags ...string) error {
	var buf bytes.Buffer
	fs.SetOutput(&buf)
	if err := fs.Parse(intersperseFlags(args, valueFlags...)); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Print(buf.String())
			return flag.ErrHelp
		}
		return errors.New(strings.TrimRight(buf.String(), "\n"))
	}
	return nil
}

func runSandboxCreate(argv []string, ws workshop.Workshop, log yamlconfig.Logger) error {
	const synopsis = "create [NAME] [--from REF] [--base IMAGE]"
	fs := flag.NewFlagSet("my-workshop sandbox create", flag.ContinueOnError)
	var opts sandbox.CreateOptions
	fs.StringVar(&opts.From, "from", "", "Commit or ref to start from (default: HEAD)")
	fs.StringVar(&opts.Base, "base", "", "Base image for a generated definition (default: additions config, or ubuntu@24.04)")
	if err := parseSandboxFlags(fs, argv, "from", "base"); err != nil {
		return err
	}
	if n := fs.NArg(); n > 1 {
		return fmt.Errorf("usage: my-workshop sandbox %s", synopsis)
	}
	opts.Name = fs.Arg(0)

	p, err := sandbox.OpenProject(".")
	if err != nil {
		return err
	}
	created, err := p.Create(opts, ws, sandbox.Logger(log))
	if err != nil {
		return err
	}

	log(fmt.Sprintf("Sandbox %s is ready on branch sandbox/%s (base %s) and is now the active sandbox.", created.Name, created.Name, shortSHA(created.Base)))
	hint := "To connect, use 'workshop shell --project " + p.TreeDir(created.Name) + "'"
	if created.Host != "" {
		hint += " or 'ssh workshop@" + created.Host + "'"
	}
	log(hint)
	return nil
}

func runSandboxList(argv []string, ws workshop.Workshop, log yamlconfig.Logger) error {
	const synopsis = "list"
	fs := flag.NewFlagSet("my-workshop sandbox list", flag.ContinueOnError)
	if err := parseSandboxFlags(fs, argv); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("usage: my-workshop sandbox %s", synopsis)
	}

	p, err := sandbox.OpenProject(".")
	if err != nil {
		return err
	}
	entries, err := p.List(ws)
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		log(fmt.Sprintf("No sandboxes for %s. Create one with 'my-workshop sandbox create'.", p.Repo))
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
		fmt.Fprintf(tw, "%s%s\t%s\t%s\t%s\n", marker, e.Name, e.Status, e.Branch, e.Path)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	for _, line := range strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n") {
		log(line)
	}
	return nil
}

func runSandboxSwitch(argv []string, log yamlconfig.Logger) error {
	const synopsis = "switch NAME"
	fs := flag.NewFlagSet("my-workshop sandbox switch", flag.ContinueOnError)
	if err := parseSandboxFlags(fs, argv); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: my-workshop sandbox %s", synopsis)
	}
	name := fs.Arg(0)

	p, err := sandbox.OpenProject(".")
	if err != nil {
		return err
	}
	if err := p.Switch(name); err != nil {
		return err
	}
	log("Active sandbox: " + name)
	return nil
}

func runSandboxDelete(argv []string, ws workshop.Workshop, log yamlconfig.Logger) error {
	const synopsis = "delete NAME [--force]"
	fs := flag.NewFlagSet("my-workshop sandbox delete", flag.ContinueOnError)
	var force bool
	fs.BoolVar(&force, "force", false, "Delete even if the sandbox has unfetched commits or uncommitted changes")
	if err := parseSandboxFlags(fs, argv); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: my-workshop sandbox %s", synopsis)
	}
	name := fs.Arg(0)

	p, err := sandbox.OpenProject(".")
	if err != nil {
		return err
	}
	return p.Delete(name, force, ws, sandbox.Logger(log))
}
