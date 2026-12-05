// Package cli parses argv and dispatches the my-workshop subcommands.
package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/bjornt/my-workshop/internal/workshop"
	"github.com/bjornt/my-workshop/internal/yamlconfig"
)

// usage is the top-level help text. It is printed to standard output for a
// bare invocation and for -h/--help/help, and embedded in the unknown-command
// error.
const usage = `usage: my-workshop <command> [options]

Work in isolated sandboxes: independent clones of this repository, each with
its own Workshop environment.

Commands:
  launch     Create or re-enter the current branch's sandbox
  shell      Enter the resolved sandbox
  info       Show a sandbox's workshop, Git, fetch, and definition state
  remove     Delete the resolved sandbox
  list       List this repository's Ready sandboxes
  sandbox    Manage isolated sandboxes (see 'my-workshop sandbox --help')
  changes    Move commits and working-tree state between this repository and a sandbox (see 'my-workshop changes --help')

Use 'my-workshop <command> --help' for command-specific options.
`

// ExitError asks Run's caller to exit with Code. Err, when non-nil, is
// printed to standard error first; changes exec uses it to pass on the
// command's exit status.
type ExitError struct {
	Code int
	Err  error
}

func (e *ExitError) Error() string {
	if e.Err != nil {
		return e.Err.Error()
	}
	return fmt.Sprintf("exit status %d", e.Code)
}

func (e *ExitError) Unwrap() error { return e.Err }

// Run implements the main entry point of the CLI. A nil ws selects the real
// workshop backend.
func Run(argv []string, ws workshop.Workshop, log yamlconfig.Logger) error {
	var backend workshop.Workshop = ws
	if backend == nil {
		backend = workshop.NewRealWorkshop(workshop.Logger(log))
	}

	if len(argv) == 0 {
		fmt.Print(usage)
		return nil
	}
	switch argv[0] {
	case "-h", "--help", "help":
		fmt.Print(usage)
		return nil
	case "launch":
		return runLaunch(argv[1:], backend, log)
	case "shell":
		return runShell(argv[1:], backend, log)
	case "info":
		return runInfo(argv[1:], backend, log)
	case "remove":
		return runRemove(argv[1:], backend, log)
	case "list":
		return runList(argv[1:], backend, log)
	case "sandbox":
		return runSandbox(argv[1:], backend, log)
	case "changes":
		return runChangesCommand(argv[1:], backend, log)
	case "git":
		return gitTombstone(argv[1:])
	case "status":
		return errors.New("'my-workshop status' was replaced by 'my-workshop info'")
	default:
		return fmt.Errorf("unknown command %q\n%s", argv[0], strings.TrimRight(usage, "\n"))
	}
}

// intersperseFlags moves all flag arguments (and their associated values)
// before positional arguments so that flags after a positional are handled
// like Python argparse. Each named value flag consumes the next argument when
// it is not written as --flag=value; both -x and --x spellings are matched.
func intersperseFlags(argv []string, valueFlags ...string) []string {
	consumesValue := make(map[string]bool, 2*len(valueFlags))
	for _, name := range valueFlags {
		consumesValue["--"+name] = true
		consumesValue["-"+name] = true
	}

	var flags, positional []string
	for i := 0; i < len(argv); i++ {
		arg := argv[i]
		if !strings.HasPrefix(arg, "-") {
			positional = append(positional, arg)
			continue
		}

		flags = append(flags, arg)
		if eq := strings.IndexByte(arg, '='); eq >= 0 {
			continue // --flag=value carries its own value
		}
		if consumesValue[arg] && i+1 < len(argv) {
			flags = append(flags, argv[i+1])
			i++
		}
	}
	return append(flags, positional...)
}
