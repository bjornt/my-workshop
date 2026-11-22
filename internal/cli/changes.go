package cli

import (
	"errors"
	"flag"
	"fmt"
	"strings"

	"github.com/bjornt/my-workshop/internal/sandbox"
	"github.com/bjornt/my-workshop/internal/workshop"
	"github.com/bjornt/my-workshop/internal/yamlconfig"
)

// changesUsage is the help text for the changes command family.
const changesUsage = `usage: my-workshop changes <command> [options]

Move commits and untracked files between this repository and a sandbox. NAME defaults to the current branch's sandbox, then the active sandbox.
pull integrates the sandbox's main branch into the current branch (fast-forward-only; --force resets a rewritten chain).

Commands:
  pull [NAME]                                   Fetch the sandbox's branches into refs/remotes/sandbox/NAME/ after verifying them, then fast-forward the current branch
  pull [NAME] --untracked [--force] [PATH...]   Copy the sandbox's untracked files (default: all) into this working tree
  push [NAME [REF...]]                           Send host branches or remote-tracking refs (default: the base ref) to refs/remotes/host/ in the sandbox
  push [NAME] --untracked [--force] [PATH...]    Copy this working tree's untracked files (default: all) into the sandbox
`

// runChangesCommand dispatches the changes command family.
func runChangesCommand(argv []string, ws workshop.Workshop, log yamlconfig.Logger) error {
	if len(argv) == 0 {
		return errors.New(strings.TrimRight(changesUsage, "\n"))
	}
	switch argv[0] {
	case "-h", "--help", "help":
		fmt.Print(changesUsage)
		return nil
	}

	args := argv[1:]
	var err error
	switch argv[0] {
	case "pull":
		err = runChangesPull(args, ws, log)
	case "push":
		err = runChangesPush(args, ws, log)
	default:
		return fmt.Errorf("unknown changes command %q\n%s", argv[0], strings.TrimRight(changesUsage, "\n"))
	}
	// parseSandboxFlags already printed the usage to stdout, as the bare
	// parser does; help is not an error.
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	return err
}

// gitTombstone reports that a 'my-workshop git ...' invocation was replaced by
// the 'changes' family.
func gitTombstone(argv []string) error {
	if len(argv) > 0 {
		switch argv[0] {
		case "fetch":
			return errors.New("'my-workshop git fetch' was replaced by 'my-workshop changes pull'")
		case "push":
			return errors.New("'my-workshop git push' was replaced by 'my-workshop changes push'")
		}
	}
	return errors.New("'my-workshop git' was replaced by 'my-workshop changes'; use 'changes pull' and 'changes push'")
}

// splitUntracked splits argv at the first --untracked (or -untracked)
// separator. Arguments before it go to rest unchanged. After it, arguments
// starting with - are flags and go to rest; all others are PATH arguments.
// Without the separator, argv is returned unchanged.
func splitUntracked(argv []string) (rest, paths []string, untracked bool) {
	for i, arg := range argv {
		if arg == "--untracked" || arg == "-untracked" {
			rest = append(rest, argv[:i]...)
			for _, p := range argv[i+1:] {
				if strings.HasPrefix(p, "-") {
					rest = append(rest, p)
				} else {
					paths = append(paths, p)
				}
			}
			return rest, paths, true
		}
	}
	return argv, nil, false
}

func runChangesPull(argv []string, ws workshop.Workshop, log yamlconfig.Logger) error {
	const usage = "usage: my-workshop changes pull [NAME] [--force|--no-integrate] [--untracked [--force] [PATH...]]"
	rest, paths, untracked := splitUntracked(argv)
	fs := flag.NewFlagSet("my-workshop changes pull", flag.ContinueOnError)
	force := fs.Bool("force", false, "reset a rewritten chain to the sandbox tip, or overwrite existing files (with --untracked)")
	noIntegrate := fs.Bool("no-integrate", false, "fetch only; never move the current branch")
	fs.Usage = func() {
		fmt.Fprint(fs.Output(), usage+"\n")
	}
	if err := parseSandboxFlags(fs, rest); err != nil {
		return err
	}
	if fs.NArg() > 1 {
		return errors.New(usage)
	}
	// With --untracked this is the fetch-only untracked-file transfer:
	// --force means overwrite there, so the integrate flags do not apply.
	if !untracked && *force && *noIntegrate {
		return errors.New("--force and --no-integrate cannot be used together")
	}

	p, err := sandbox.OpenProject(".")
	if err != nil {
		return err
	}
	if untracked {
		return p.FetchUntracked(fs.Arg(0), sandbox.UntrackedOptions{Paths: paths, Force: *force}, ws, sandbox.Logger(log))
	}
	return p.Pull(fs.Arg(0), sandbox.PullOptions{Force: *force, NoIntegrate: *noIntegrate}, ws, sandbox.Logger(log))
}

func runChangesPush(argv []string, ws workshop.Workshop, log yamlconfig.Logger) error {
	rest, paths, untracked := splitUntracked(argv)
	fs := flag.NewFlagSet("my-workshop changes push", flag.ContinueOnError)
	force := fs.Bool("force", false, "overwrite existing files with different content (with --untracked)")
	fs.Usage = func() {
		fmt.Fprint(fs.Output(), "usage: my-workshop changes push [NAME [REF...]]\n       my-workshop changes push [NAME] --untracked [--force] [PATH...]\n")
	}
	if err := parseSandboxFlags(fs, rest); err != nil {
		return err
	}
	if *force && !untracked {
		return errors.New("--force is only valid with --untracked")
	}

	p, err := sandbox.OpenProject(".")
	if err != nil {
		return err
	}
	if untracked {
		if fs.NArg() > 1 {
			return errors.New("usage: my-workshop changes push [NAME] --untracked [--force] [PATH...]")
		}
		return p.PushUntracked(fs.Arg(0), sandbox.UntrackedOptions{Paths: paths, Force: *force}, ws, sandbox.Logger(log))
	}
	var refs []string
	if fs.NArg() > 1 {
		refs = fs.Args()[1:]
	}
	return p.Push(fs.Arg(0), refs, ws, sandbox.Logger(log))
}
