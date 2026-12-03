package sandbox

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/bjornt/my-workshop/internal/workshop"
)

// LaunchOptions configures Launch.
type LaunchOptions struct {
	Name string // --name; unties the sandbox from the branch
	From string // --from; only when creating the sandbox
	Base string // --base; only when creating the sandbox
}

// Launch creates or re-enters the sandbox for the current branch: it derives
// the sandbox name from the branch, records the branch, and either creates the
// sandbox (as Create does) or re-enters the existing one — restoring the
// trusted definition, starting a Stopped workshop, and re-running the
// provisioning copies and connections. It is idempotent. Either way a dirty
// host working tree logs a warning, because the sandbox holds committed
// content only.
func (p *Project) Launch(opts LaunchOptions, ws workshop.Workshop, log Logger) error {
	branch := CurrentBranch(p.Repo)
	name := opts.Name
	hostBranch := ""
	switch {
	case name == "" && branch == "":
		return errors.New("cannot launch: HEAD is detached, so no branch gives the sandbox a name; name one with 'my-workshop launch --name NAME'")
	case name == "":
		name = BranchSandboxName(branch)
		hostBranch = branch
	default:
		if err := ValidName(name); err != nil {
			return err
		}
	}

	if _, err := os.Lstat(p.stateDir(name)); err == nil {
		if err := p.reenter(name, hostBranch, opts, ws, log); err != nil {
			return err
		}
	} else {
		if err := p.create(name, hostBranch, opts, ws, log); err != nil {
			return err
		}
	}

	// A dirty host tree is a warning on every launch, creating or
	// re-entering: the sandbox only ever holds committed content.
	if n := dirtyCount(p.Repo); n > 0 {
		noun := "paths"
		if n == 1 {
			noun = "path"
		}
		log(fmt.Sprintf("warning: %d uncommitted or untracked %s in %s are not in the sandbox; copy them with 'my-workshop changes push [--paths PATH...]'", n, noun, p.Repo))
	}
	return nil
}

// create makes the branch's sandbox and prints the ready lines.
func (p *Project) create(name, hostBranch string, opts LaunchOptions, ws workshop.Workshop, log Logger) error {
	created, err := p.Create(CreateOptions{Name: name, From: opts.From, Base: opts.Base, HostBranch: hostBranch}, ws, log)
	if err != nil {
		return err
	}
	logReady(log, created.Name, created.Base, created.Host)
	return nil
}

// reenter re-enters an existing sandbox: it adopts an untied sandbox, restores
// the trusted definition when it changed, reloads additions, and brings the
// workshop up before re-running provisioning.
func (p *Project) reenter(name, hostBranch string, opts LaunchOptions, ws workshop.Workshop, log Logger) error {
	st, err := p.load(name)
	if err != nil {
		return err
	}
	if hostBranch != "" && st.HostBranch != "" && st.HostBranch != hostBranch {
		return fmt.Errorf("cannot launch: branch %q derives the sandbox name %q, but that sandbox belongs to branch %q; name yours with 'my-workshop launch --name NAME'", hostBranch, name, st.HostBranch)
	}

	tree := p.TreeDir(name)
	if _, err := os.Lstat(tree); err != nil {
		if !os.IsNotExist(err) {
			return err
		}
		return fmt.Errorf("the clone of sandbox %q is missing; remove it with 'my-workshop remove %s' and launch again", name, name)
	}
	if opts.From != "" || opts.Base != "" {
		return fmt.Errorf("sandbox %q already exists; --from and --base apply only when creating it", name)
	}

	if st.HostBranch == "" && hostBranch != "" {
		st.HostBranch = hostBranch
		if err := p.save(st); err != nil {
			return err
		}
		log(fmt.Sprintf("Sandbox %q is now tied to branch %q.", name, hostBranch))
	}

	if err := p.restoreDefinitionIfChanged(name, st, log); err != nil {
		return err
	}

	cfg := p.hostAdditions(st.Definition, log)
	pw := ws.ForProject(tree)
	status, err := pw.Status()
	if err != nil {
		return err
	}
	var host string
	switch status {
	case "Stopped":
		if err := pw.Start(); err != nil {
			return err
		}
		host, err = workshop.Reprovision(pw, cfg.Provision)
	case "Ready", "Waiting":
		host, err = workshop.Reprovision(pw, cfg.Provision)
	case "Off":
		host, err = workshop.Provision(pw, cfg.Provision)
	default:
		return fmt.Errorf("cannot launch: the workshop of sandbox %q is %s", name, status)
	}
	if err != nil {
		return err
	}
	logReady(log, name, st.Base, host)
	return nil
}

// restoreDefinitionIfChanged restores the trusted definition into a sandbox's
// tree when it differs, logging that it did.
func (p *Project) restoreDefinitionIfChanged(name string, st State, log Logger) error {
	tree := p.TreeDir(name)
	trusted := p.trustedDefinition(name)
	change, err := definitionChange(tree, st.Definition, trusted)
	if err != nil {
		return err
	}
	if change == "" {
		return nil
	}
	if err := restoreDefinition(tree, st.Definition, trusted); err != nil {
		return fmt.Errorf("the definition of sandbox %q was changed in the sandbox (%s) and could not be restored: %w", name, change, err)
	}
	log(fmt.Sprintf("warning: the workshop definition of sandbox %q was changed in the sandbox; restored the trusted copy", name))
	return nil
}

// logReady prints the two lines that say a sandbox is ready, omitting the SSH
// hint when the workshop has no hostname.
func logReady(log Logger, name, base, host string) {
	log(fmt.Sprintf("Sandbox %s is ready on branch sandbox/%s (base %s).", name, name, shortSHA(base)))
	hint := "Enter it with 'my-workshop shell'"
	if host != "" {
		hint += " or 'ssh workshop@" + host + "'"
	}
	log(hint + ".")
}

// dirtyCount counts the repository's uncommitted and untracked paths, or 0
// when Git cannot answer.
func dirtyCount(repo string) int {
	out, err := runGit(repo, "status", "--porcelain")
	if err != nil {
		return 0
	}
	n := 0
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) != "" {
			n++
		}
	}
	return n
}
