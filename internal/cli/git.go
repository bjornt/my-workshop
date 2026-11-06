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

// gitUsage is the help text for the git command family.
const gitUsage = `usage: my-workshop git <command> [options]

Move commits between this repository and a sandbox. NAME defaults to the active sandbox.

Commands:
  fetch [NAME]             Fetch the sandbox's branches into refs/remotes/sandbox/NAME/ after verifying them
  push [NAME [BRANCH...]]  Send host branches (default: the base branch) to refs/remotes/host/ in the sandbox
`

// runGitCommand dispatches the git command family.
func runGitCommand(argv []string, ws workshop.Workshop, log yamlconfig.Logger) error {
	if len(argv) == 0 {
		return errors.New(strings.TrimRight(gitUsage, "\n"))
	}
	switch argv[0] {
	case "-h", "--help", "help":
		fmt.Print(gitUsage)
		return nil
	}

	args := argv[1:]
	var err error
	switch argv[0] {
	case "fetch":
		err = runGitFetch(args, ws, log)
	case "push":
		err = runGitPush(args, ws, log)
	default:
		return fmt.Errorf("unknown git command %q\n%s", argv[0], strings.TrimRight(gitUsage, "\n"))
	}
	// parseSandboxFlags already printed the usage to stdout, as the bare
	// parser does; help is not an error.
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	return err
}

func runGitFetch(argv []string, ws workshop.Workshop, log yamlconfig.Logger) error {
	fs := flag.NewFlagSet("my-workshop git fetch", flag.ContinueOnError)
	if err := parseSandboxFlags(fs, argv); err != nil {
		return err
	}
	if fs.NArg() > 1 {
		return errors.New("usage: my-workshop git fetch [NAME]")
	}

	p, err := sandbox.OpenProject(".")
	if err != nil {
		return err
	}
	return p.Fetch(fs.Arg(0), ws, sandbox.Logger(log))
}

func runGitPush(argv []string, ws workshop.Workshop, log yamlconfig.Logger) error {
	fs := flag.NewFlagSet("my-workshop git push", flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprint(fs.Output(), "usage: my-workshop git push [NAME [BRANCH...]]\n") }
	if err := parseSandboxFlags(fs, argv); err != nil {
		return err
	}
	var branches []string
	if fs.NArg() > 1 {
		branches = fs.Args()[1:]
	}

	p, err := sandbox.OpenProject(".")
	if err != nil {
		return err
	}
	return p.Push(fs.Arg(0), branches, ws, sandbox.Logger(log))
}
