package cli

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/bjornt/my-workshop/internal/sandbox"
	"github.com/bjornt/my-workshop/internal/workshop"
	"github.com/bjornt/my-workshop/internal/yamlconfig"
)

// changesUsage is the help text for the changes command family.
const changesUsage = `usage: my-workshop changes <command> [options]

Move commits and working-tree state between this repository and a sandbox. NAME
defaults to the current branch's sandbox, then the active sandbox.
pull integrates the sandbox's main branch into the current branch
(fast-forward-only; --force resets a rewritten chain; --re-sign re-creates
the sandbox's commits with your signature and moves the branch to the signed
tip).

Commands:
  fetch [NAME]                                             Fetch the sandbox's branches and working-tree state into its escrow after verifying them, and print the escrow's path
  exec [--force] [NAME --] CMD [ARG...]                    Run CMD on this host in the sandbox's escrow (not in the workshop; see 'my-workshop shell'), refusing while the escrow is out of date
  pull [NAME] [--force|--re-sign] [--commits-only] [--no-fetch]   Fetch into the escrow (--no-fetch: use it as last fetched), fast-forward the current branch from it, and copy the sandbox's working-tree state
  pull [NAME] --paths [--force] [PATH...]                  Copy the sandbox's untracked files (default: all) into this working tree
  push [NAME [REF...]] [--force]                           Send host branches or remote-tracking refs (default: the base ref) to refs/remotes/host/ in the sandbox, then copy this working tree's staged edits, unstaged edits, and untracked files
  push [NAME] --paths [--force] [PATH...]                  Copy this working tree's untracked files (default: all) into the sandbox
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
	case "fetch":
		err = runChangesFetch(args, ws, log)
	case "exec":
		err = runChangesExec(args, ws, log)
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
			return errors.New("'my-workshop git fetch' was replaced by 'my-workshop changes fetch'")
		case "push":
			return errors.New("'my-workshop git push' was replaced by 'my-workshop changes push'")
		}
	}
	return errors.New("'my-workshop git' was replaced by 'my-workshop changes'; use 'changes pull' and 'changes push'")
}

// untrackedTombstone reports that '--untracked' was absorbed into the
// working-state step, with '--paths' as the file-only spelling.
func untrackedTombstone(argv []string) error {
	for _, arg := range argv {
		if arg == "--untracked" || arg == "-untracked" {
			return errors.New("'--untracked' was replaced by working state: 'changes pull' and 'changes push' move staged edits, unstaged edits, and untracked files by default; use '--paths PATH...' to move only named untracked files")
		}
	}
	return nil
}

// splitPaths splits argv at the --paths separator. Arguments before it go to
// rest unchanged. After it, arguments starting with - are flags and go to
// rest; all others are PATH arguments. Without the separator, argv is
// returned unchanged.
func splitPaths(argv []string) (rest, paths []string, scoped bool) {
	for i, arg := range argv {
		if arg == "--paths" {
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

// runChangesFetch implements `my-workshop changes fetch [NAME]`: the
// verified fetch into the escrow. The report goes to standard error so
// that standard output carries only the escrow's path.
func runChangesFetch(argv []string, ws workshop.Workshop, log yamlconfig.Logger) error {
	const usage = "usage: my-workshop changes fetch [NAME]"
	fs := flag.NewFlagSet("my-workshop changes fetch", flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprint(fs.Output(), usage+"\n") }
	if err := parseSandboxFlags(fs, argv); err != nil {
		return err
	}
	if fs.NArg() > 1 {
		return errors.New(usage)
	}
	p, err := sandbox.OpenProject(".")
	if err != nil {
		return err
	}
	name, err := p.ResolveName(fs.Arg(0))
	if err != nil {
		return err
	}
	report := sandbox.Logger(func(s string) { fmt.Fprintln(os.Stderr, s) })
	if err := p.Fetch(name, ws, report); err != nil {
		return err
	}
	log(p.EscrowDir(name))
	return nil
}

// runChangesExec implements `my-workshop changes exec [--force]
// [NAME --] CMD [ARG...]`. It parses options only up to CMD, so CMD's
// own flags pass through untouched; a second argument of "--" makes the
// first one NAME.
func runChangesExec(argv []string, ws workshop.Workshop, log yamlconfig.Logger) error {
	const usage = "usage: my-workshop changes exec [--force] [NAME --] CMD [ARG...]"
	fs := flag.NewFlagSet("my-workshop changes exec", flag.ContinueOnError)
	force := fs.Bool("force", false, "run even when the escrow is out of date; never contacts the workshop")
	var buf bytes.Buffer
	fs.SetOutput(&buf)
	fs.Usage = func() { fmt.Fprint(fs.Output(), usage+"\n") }
	if err := fs.Parse(argv); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Print(buf.String())
			return flag.ErrHelp
		}
		return errors.New(strings.TrimRight(buf.String(), "\n"))
	}
	args := fs.Args()
	name := ""
	if len(args) >= 2 && args[1] == "--" {
		name, args = args[0], args[2:]
	}
	if len(args) == 0 {
		return errors.New(usage)
	}
	p, err := sandbox.OpenProject(".")
	if err != nil {
		return err
	}
	code, err := p.Exec(name, args, sandbox.ExecOptions{Force: *force, Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr}, ws)
	switch {
	case err != nil && code == 0:
		return err
	case err != nil || code != 0:
		return &ExitError{Code: code, Err: err}
	}
	return nil
}

func runChangesPull(argv []string, ws workshop.Workshop, log yamlconfig.Logger) error {
	const usage = "usage: my-workshop changes pull [NAME] [--force|--re-sign] [--commits-only] [--no-fetch] [--paths [--force] [PATH...]]"
	if err := untrackedTombstone(argv); err != nil {
		return err
	}
	for _, arg := range argv {
		if arg == "--no-integrate" || arg == "-no-integrate" {
			return errors.New("'--no-integrate' was replaced by 'my-workshop changes fetch'")
		}
	}
	rest, paths, scoped := splitPaths(argv)
	fs := flag.NewFlagSet("my-workshop changes pull", flag.ContinueOnError)
	force := fs.Bool("force", false, "reset a rewritten chain to the sandbox tip, or overwrite existing files (with --paths)")
	reSign := fs.Bool("re-sign", false, "re-create the sandbox's commits with your signature and move the branch to the signed tip (guarded)")
	commitsOnly := fs.Bool("commits-only", false, "fetch and integrate commits only; skip the working-state step")
	noFetch := fs.Bool("no-fetch", false, "integrate the escrow as last fetched; do not contact the sandbox")
	fs.Usage = func() {
		fmt.Fprint(fs.Output(), usage+"\n")
	}
	if err := parseSandboxFlags(fs, rest); err != nil {
		return err
	}
	if fs.NArg() > 1 {
		return errors.New(usage)
	}
	// With --paths this is the fetch-only untracked-file transfer:
	// --force means overwrite there, so the integrate flags do not apply.
	if !scoped && *force && *reSign {
		return errors.New("--force and --re-sign cannot be used together")
	}
	if scoped && *commitsOnly {
		return errors.New("--commits-only and --paths cannot be used together")
	}
	if scoped && *reSign {
		return errors.New("--re-sign and --paths cannot be used together")
	}
	if scoped && *noFetch {
		return errors.New("--no-fetch and --paths cannot be used together")
	}

	p, err := sandbox.OpenProject(".")
	if err != nil {
		return err
	}
	if scoped {
		return p.FetchUntracked(fs.Arg(0), sandbox.UntrackedOptions{Paths: paths, Force: *force}, ws, sandbox.Logger(log))
	}
	return p.Pull(fs.Arg(0), sandbox.PullOptions{Force: *force, ReSign: *reSign, CommitsOnly: *commitsOnly, NoFetch: *noFetch}, ws, sandbox.Logger(log))
}

func runChangesPush(argv []string, ws workshop.Workshop, log yamlconfig.Logger) error {
	const usage = "usage: my-workshop changes push [NAME [REF...]] [--force]\n       my-workshop changes push [NAME] --paths [--force] [PATH...]\n"
	if err := untrackedTombstone(argv); err != nil {
		return err
	}
	rest, paths, scoped := splitPaths(argv)
	fs := flag.NewFlagSet("my-workshop changes push", flag.ContinueOnError)
	force := fs.Bool("force", false, "overwrite existing files with different content (in the untracked half)")
	fs.Usage = func() {
		fmt.Fprint(fs.Output(), usage)
	}
	if err := parseSandboxFlags(fs, rest); err != nil {
		return err
	}

	p, err := sandbox.OpenProject(".")
	if err != nil {
		return err
	}
	if scoped {
		if fs.NArg() > 1 {
			return errors.New(usage)
		}
		return p.PushUntracked(fs.Arg(0), sandbox.UntrackedOptions{Paths: paths, Force: *force}, ws, sandbox.Logger(log))
	}
	var refs []string
	if fs.NArg() > 1 {
		refs = fs.Args()[1:]
	}
	return p.Push(fs.Arg(0), refs, sandbox.PushOptions{Force: *force}, ws, sandbox.Logger(log))
}
