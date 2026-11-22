package cli

import (
	"errors"
	"flag"
	"fmt"

	"github.com/bjornt/my-workshop/internal/sandbox"
	"github.com/bjornt/my-workshop/internal/workshop"
	"github.com/bjornt/my-workshop/internal/yamlconfig"
)

// runRemove implements `my-workshop remove [NAME] [--force]`: it deletes the
// resolved sandbox with the semantics of `sandbox delete`.
func runRemove(argv []string, ws workshop.Workshop, log yamlconfig.Logger) error {
	fs := flag.NewFlagSet("my-workshop remove", flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprintf(fs.Output(), "usage: my-workshop remove [NAME] [--force]\n") }
	force := fs.Bool("force", false, "Delete even if the sandbox has unfetched commits or uncommitted changes")
	if err := parseSandboxFlags(fs, argv); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() > 1 {
		return errors.New("usage: my-workshop remove [NAME] [--force]")
	}

	p, err := sandbox.OpenProject(".")
	if err != nil {
		return err
	}
	name, err := p.ResolveName(fs.Arg(0))
	if err != nil {
		return err
	}
	return p.Delete(name, *force, ws, sandbox.Logger(log))
}
