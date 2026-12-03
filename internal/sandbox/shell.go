package sandbox

import (
	"fmt"
	"os"

	"github.com/bjornt/my-workshop/internal/workshop"
)

// Shell enters the named sandbox — or the resolved default when name is ""
// (the current branch's sandbox, or the active one when detached) — restoring the trusted
// definition when it changed, starting a Stopped workshop, and handing the
// terminal to `workshop shell` with the process's standard streams attached.
func (p *Project) Shell(name string, ws workshop.Workshop, log Logger) error {
	resolved, err := p.ResolveName(name)
	if err != nil {
		if name == "" {
			if branch := CurrentBranch(p.Repo); branch != "" {
				return fmt.Errorf("no workshop for branch %q; create it with 'my-workshop launch'", branch)
			}
		}
		return err
	}
	st, err := p.load(resolved)
	if err != nil {
		return err
	}
	tree := p.TreeDir(resolved)
	if _, err := os.Lstat(tree); err != nil {
		if !os.IsNotExist(err) {
			return err
		}
		return fmt.Errorf("the clone of sandbox %q is missing; remove it with 'my-workshop remove %s'", resolved, resolved)
	}

	if err := p.restoreDefinitionIfChanged(resolved, st, log); err != nil {
		return err
	}

	pw := ws.ForProject(tree)
	status, err := pw.Status()
	if err != nil {
		return err
	}
	if status == "Stopped" {
		if err := pw.Start(); err != nil {
			return err
		}
	}
	log(fmt.Sprintf("Entering sandbox %q.", resolved))
	return pw.Shell()
}
