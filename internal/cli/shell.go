package cli

import (
	"errors"
	"flag"
	"fmt"

	"github.com/bjornt/my-workshop/internal/sandbox"
	"github.com/bjornt/my-workshop/internal/workshop"
	"github.com/bjornt/my-workshop/internal/yamlconfig"
)

// runShell implements `my-workshop shell [NAME]`.
func runShell(argv []string, ws workshop.Workshop, log yamlconfig.Logger) error {
	fs := flag.NewFlagSet("my-workshop shell", flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprintf(fs.Output(), "usage: my-workshop shell [NAME]\n") }
	if err := parseSandboxFlags(fs, argv); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() > 1 {
		return errors.New("usage: my-workshop shell [NAME]")
	}

	p, err := sandbox.OpenProject(".")
	if err != nil {
		return err
	}
	return p.Shell(fs.Arg(0), ws, sandbox.Logger(log))
}
