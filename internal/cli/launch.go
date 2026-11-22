package cli

import (
	"flag"
	"fmt"

	"github.com/bjornt/my-workshop/internal/sandbox"
	"github.com/bjornt/my-workshop/internal/workshop"
	"github.com/bjornt/my-workshop/internal/yamlconfig"
)

// runLaunch implements `my-workshop launch [--from REF] [--base IMAGE]
// [--name NAME]`.
func runLaunch(argv []string, ws workshop.Workshop, log yamlconfig.Logger) error {
	const synopsis = "launch [--from REF] [--base IMAGE] [--name NAME]"
	fs := flag.NewFlagSet("my-workshop launch", flag.ContinueOnError)
	var opts sandbox.LaunchOptions
	fs.StringVar(&opts.From, "from", "", "Commit or ref to start a new sandbox from (default: HEAD)")
	fs.StringVar(&opts.Base, "base", "", "Base image for a generated definition (default: additions config, or ubuntu@24.04)")
	fs.StringVar(&opts.Name, "name", "", "Sandbox name (default: derived from the current branch)")
	if err := parseSandboxFlags(fs, argv, "from", "base", "name"); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("usage: my-workshop %s", synopsis)
	}

	p, err := sandbox.OpenProject(".")
	if err != nil {
		return err
	}
	return p.Launch(opts, ws, sandbox.Logger(log))
}
