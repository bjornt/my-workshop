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

Move commits and untracked files between this repository and a sandbox. NAME defaults to the active sandbox.

Commands:
  fetch [NAME]                                   Fetch the sandbox's branches into refs/remotes/sandbox/NAME/ after verifying them
  fetch [NAME] --untracked [--force] [PATH...]   Copy the sandbox's untracked files (default: all) into this working tree
  push [NAME [REF...]]                           Send host branches or remote-tracking refs (default: the base ref) to refs/remotes/host/ in the sandbox
  push [NAME] --untracked [--force] [PATH...]    Copy this working tree's untracked files (default: all) into the sandbox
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

func runGitFetch(argv []string, ws workshop.Workshop, log yamlconfig.Logger) error {
	rest, paths, untracked := splitUntracked(argv)
	fs := flag.NewFlagSet("my-workshop git fetch", flag.ContinueOnError)
	force := fs.Bool("force", false, "overwrite existing files with different content (with --untracked)")
	fs.Usage = func() {
		fmt.Fprint(fs.Output(), "usage: my-workshop git fetch [NAME] [--untracked [--force] [PATH...]]\n")
	}
	if err := parseSandboxFlags(fs, rest); err != nil {
		return err
	}
	if fs.NArg() > 1 {
		return errors.New("usage: my-workshop git fetch [NAME] [--untracked [--force] [PATH...]]")
	}
	if *force && !untracked {
		return errors.New("--force is only valid with --untracked")
	}

	p, err := sandbox.OpenProject(".")
	if err != nil {
		return err
	}
	if untracked {
		return p.FetchUntracked(fs.Arg(0), sandbox.UntrackedOptions{Paths: paths, Force: *force}, ws, sandbox.Logger(log))
	}
	return p.Fetch(fs.Arg(0), ws, sandbox.Logger(log))
}

func runGitPush(argv []string, ws workshop.Workshop, log yamlconfig.Logger) error {
	rest, paths, untracked := splitUntracked(argv)
	fs := flag.NewFlagSet("my-workshop git push", flag.ContinueOnError)
	force := fs.Bool("force", false, "overwrite existing files with different content (with --untracked)")
	fs.Usage = func() {
		fmt.Fprint(fs.Output(), "usage: my-workshop git push [NAME [REF...]]\n       my-workshop git push [NAME] --untracked [--force] [PATH...]\n")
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
			return errors.New("usage: my-workshop git push [NAME] --untracked [--force] [PATH...]")
		}
		return p.PushUntracked(fs.Arg(0), sandbox.UntrackedOptions{Paths: paths, Force: *force}, ws, sandbox.Logger(log))
	}
	var refs []string
	if fs.NArg() > 1 {
		refs = fs.Args()[1:]
	}
	return p.Push(fs.Arg(0), refs, ws, sandbox.Logger(log))
}
