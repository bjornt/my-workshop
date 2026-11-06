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
  fetch [NAME]  Fetch the sandbox's branches into refs/remotes/sandbox/NAME/ after verifying them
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
	switch argv[0] {
	case "fetch":
		return runGitFetch(args, ws, log)
	default:
		return fmt.Errorf("unknown git command %q\n%s", argv[0], strings.TrimRight(gitUsage, "\n"))
	}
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
