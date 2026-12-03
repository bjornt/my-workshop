package cli

import (
	"errors"
	"flag"
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/bjornt/my-workshop/internal/sandbox"
	"github.com/bjornt/my-workshop/internal/workshop"
	"github.com/bjornt/my-workshop/internal/yamlconfig"
)

// runList implements `my-workshop list [--verbose]`: a table of every Ready
// workshop in the repository.
func runList(argv []string, ws workshop.Workshop, log yamlconfig.Logger) error {
	fs := flag.NewFlagSet("my-workshop list", flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprintf(fs.Output(), "usage: my-workshop list [--verbose]\n") }
	verbose := fs.Bool("verbose", false, "Include the clone path of each workshop")
	fs.BoolVar(verbose, "v", false, "Include the clone path of each workshop")
	if err := parseSandboxFlags(fs, argv); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() > 0 {
		return errors.New("usage: my-workshop list [--verbose]")
	}

	p, err := sandbox.OpenProject(".")
	if err != nil {
		return err
	}
	running, err := p.ListRunning(ws)
	if err != nil {
		return err
	}
	if len(running) == 0 {
		log("No running workshops.")
		return nil
	}

	var out strings.Builder
	tw := tabwriter.NewWriter(&out, 0, 8, 2, ' ', 0)
	if *verbose {
		fmt.Fprintln(tw, "  NAME\tHOSTNAME\tPATH")
	} else {
		fmt.Fprintln(tw, "  NAME\tHOSTNAME")
	}
	for _, e := range running {
		if *verbose {
			fmt.Fprintf(tw, "  %s\t%s\t%s\n", e.Name, e.Hostname, e.Path)
		} else {
			fmt.Fprintf(tw, "  %s\t%s\n", e.Name, e.Hostname)
		}
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	for _, line := range strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n") {
		log(line)
	}
	return nil
}
