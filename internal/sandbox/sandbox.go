package sandbox

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bjornt/my-workshop/internal/additions"
	"github.com/bjornt/my-workshop/internal/workshop"
	"github.com/bjornt/my-workshop/internal/worktree"
	"github.com/bjornt/my-workshop/internal/yamlconfig"
)

// Logger is the side-effect seam used for user-facing messages.
type Logger func(string)

// CreateOptions configures Create.
type CreateOptions struct {
	Name string // optional; the lowest free sandbox-N is chosen when empty
	From string // optional; HEAD when empty
	Base string // optional; overrides the additions base for a generated definition
	// HostBranch is the host branch the sandbox belongs to, recorded in its
	// state; "" for a sandbox that is not tied to a branch.
	HostBranch string
}

// Created describes a sandbox that Create made.
type Created struct {
	Name string
	Base string // the commit the sandbox was created from
	Host string // the workshop's hostname; "" when there is none
}

// shortSHA abbreviates a full commit SHA for display.
func shortSHA(commit string) string {
	if len(commit) > 7 {
		return commit[:7]
	}
	return commit
}

// hostAdditions loads the additions configuration that applies to the host
// definition at rel (a slash-separated path relative to the repository top
// level), logging which file it found. Additions are read only from the host
// side: beside the definition's location in the host repository, or the
// global file. An additions file inside the clone is never read.
func (p *Project) hostAdditions(rel string, log Logger) additions.Config {
	hostDef := filepath.Join(p.Repo, filepath.FromSlash(rel))
	addPath := additions.FindAdditions(hostDef)
	if addPath != "" {
		log("Using additions config: " + addPath)
	} else {
		log("No additions config found; running as noop.")
	}
	cfg, _ := additions.LoadAdditions(hostDef)
	return cfg
}

// Create clones the host repository at opts.From into a new sandbox, prepares
// and hides its Workshop definition from Git, keeps a trusted copy of it,
// launches and provisions the sandbox's workshop, and makes the sandbox
// active. It returns what the caller needs to print its own "ready" lines.
func (p *Project) Create(opts CreateOptions, ws workshop.Workshop, log Logger) (Created, error) {
	name := opts.Name
	if name == "" {
		chosen, err := p.nextName()
		if err != nil {
			return Created{}, err
		}
		name = chosen
	} else if err := ValidName(name); err != nil {
		return Created{}, err
	}

	stateDir := p.stateDir(name)
	tree := p.TreeDir(name)
	for _, path := range []string{stateDir, tree} {
		if _, err := os.Lstat(path); err == nil {
			return Created{}, fmt.Errorf("sandbox %q already exists", name)
		}
	}

	from := opts.From
	if from == "" {
		from = "HEAD"
	}
	// A branch with no commits has no base commit to clone at; fail with an
	// actionable message instead of naming --from, which the caller may not
	// have passed.
	if from == "HEAD" {
		if branch := CurrentBranch(p.Repo); branch != "" && !hasCommit(p.Repo, "HEAD") {
			return Created{}, fmt.Errorf("branch %q has no commits yet; make the first commit (an empty one works: git commit --allow-empty), then try again", branch)
		}
	}
	commit, err := resolveCommit(p.Repo, from)
	if err != nil {
		return Created{}, err
	}

	if err := os.MkdirAll(filepath.Join(p.Dir, "trees"), 0o700); err != nil {
		return Created{}, err
	}

	registered := false
	defer func() {
		if !registered {
			os.RemoveAll(tree)
			os.RemoveAll(stateDir)
		}
	}()

	log(fmt.Sprintf("Cloning %s at %s into %s", p.Repo, shortSHA(commit), tree))
	if err := cloneInto(p.Repo, commit, tree, "sandbox/"+name); err != nil {
		return Created{}, err
	}

	defs, err := yamlconfig.FindDefinitions(tree)
	if err != nil {
		return Created{}, err
	}
	var rel string
	switch {
	case len(defs) > 1:
		return Created{}, fmt.Errorf("sandbox projects with multiple workshop definitions are not supported: %s", strings.Join(defs, ", "))
	case len(defs) == 1:
		rel = defs[0]
	default:
		rel = "workshop.yaml"
	}

	cfg := p.hostAdditions(rel, log)

	base := opts.Base
	if base == "" {
		base = cfg.Base
	}
	if base == "" {
		base = "ubuntu@24.04"
	}

	if err := yamlconfig.EnsureYAML(filepath.Join(tree, filepath.FromSlash(rel)), base, cfg.SDKs, yamlconfig.Logger(log)); err != nil {
		return Created{}, err
	}

	if err := worktree.HideIn(tree, rel); err != nil {
		return Created{}, err
	}
	if err := worktree.HideIn(tree, ".workshop.lock"); err != nil {
		return Created{}, err
	}

	defData, err := os.ReadFile(filepath.Join(tree, filepath.FromSlash(rel)))
	if err != nil {
		return Created{}, err
	}
	if err := p.writeFileAtomic(p.trustedDefinition(name), defData); err != nil {
		return Created{}, err
	}
	if err := p.save(State{
		Name:       name,
		Branch:     "sandbox/" + name,
		HostBranch: opts.HostBranch,
		Base:       commit,
		BaseRef:    baseRefOf(p.Repo, from),
		Definition: rel,
		Created:    time.Now().UTC(),
	}); err != nil {
		return Created{}, err
	}
	if err := p.setActive(name); err != nil {
		return Created{}, err
	}
	registered = true

	host, err := workshop.Provision(ws.ForProject(tree), cfg.Provision)
	if err != nil {
		return Created{}, fmt.Errorf("sandbox %q was created at %s, but its workshop could not be set up: %w\n"+
			"Inspect it with 'workshop info --project %s', or remove it with 'my-workshop sandbox delete %s --force'.",
			name, tree, err, tree, name)
	}
	return Created{Name: name, Base: commit, Host: host}, nil
}

// Entry is one sandbox in a List.
type Entry struct {
	Name string
	// Status is the workshop status, or "Missing"/"Unknown".
	Status string
	// Branch is the in-sandbox branch (sandbox/<name>), for 'sandbox list'.
	Branch string
	// HostBranch is the host branch the sandbox is tied to; "" when untied.
	HostBranch string
	Path       string
	Active     bool
}

// List returns the repository's sandboxes sorted by name. A sandbox whose
// clone directory is gone reports Missing; one whose status cannot be
// determined reports Unknown.
func (p *Project) List(ws workshop.Workshop) ([]Entry, error) {
	names, err := p.names()
	if err != nil {
		return nil, err
	}
	active, err := p.active()
	if err != nil {
		return nil, err
	}
	entries := make([]Entry, 0, len(names))
	for _, name := range names {
		st, err := p.load(name)
		if err != nil {
			return nil, err
		}
		path := p.TreeDir(name)
		status := "Missing"
		if _, err := os.Lstat(path); err == nil {
			if s, err := ws.ForProject(path).Status(); err == nil {
				status = s
			} else {
				status = "Unknown"
			}
		}
		entries = append(entries, Entry{
			Name:       name,
			Status:     status,
			Branch:     st.Branch,
			HostBranch: st.HostBranch,
			Path:       path,
			Active:     name == active,
		})
	}
	return entries, nil
}

// RunningEntry is one sandbox in a ListRunning result.
type RunningEntry struct {
	Name     string
	Hostname string // "-" when unavailable
	Path     string
}

// ListRunning returns every sandbox whose workshop is Ready, sorted by name,
// with its hostname and clone path.
func (p *Project) ListRunning(ws workshop.Workshop) ([]RunningEntry, error) {
	entries, err := p.List(ws)
	if err != nil {
		return nil, err
	}
	var running []RunningEntry
	for _, e := range entries {
		if e.Status != "Ready" {
			continue
		}
		hostname := "-"
		if info, ok := ws.ForProject(e.Path).Info(); ok {
			if h := workshop.ParseHostname(info); h != "" {
				hostname = h
			}
		}
		running = append(running, RunningEntry{
			Name:     e.Name,
			Hostname: hostname,
			Path:     e.Path,
		})
	}
	return running, nil
}

// Switch makes name the active sandbox. It starts, stops, or checks out
// nothing.
func (p *Project) Switch(name string) error {
	if _, err := p.load(name); err != nil {
		return err
	}
	return p.setActive(name)
}

// Delete removes a sandbox's workshop and its clone. Without force it deletes
// only when no work would be lost: every branch tip in the sandbox or its
// escrow is integrated into the host repository (an ancestor of the base, a
// pushed tip, reachable from a host ref, or an ancestor of a re-signed tip),
// and the sandbox's working tree is clean. With force it deletes regardless:
// it restores the trusted definition, resets file ownership, removes the
// workshop, then deletes the clone and the sandbox's state (including its
// escrow).
func (p *Project) Delete(name string, force bool, ws workshop.Workshop, log Logger) error {
	st, err := p.load(name)
	if err != nil {
		return err
	}
	tree := p.TreeDir(name)
	stateDir := p.stateDir(name)

	// A missing tree still leaves the escrow and its recorded work to check.
	if _, err := os.Lstat(tree); err != nil {
		if !os.IsNotExist(err) {
			return err
		}
		if !force {
			if err := p.checkIntegrated(name, st, nil); err != nil {
				return err
			}
		}
		if err := os.RemoveAll(stateDir); err != nil {
			return err
		}
		if active, err := p.active(); err == nil && active == name {
			if err := p.setActive(""); err != nil {
				return err
			}
		}
		log(fmt.Sprintf("Deleted sandbox %q. Its directory %s was already gone; check 'workshop list --global' for an orphaned workshop.", name, tree))
		return nil
	}

	if err := restoreDefinition(tree, st.Definition, p.trustedDefinition(name)); err != nil {
		return err
	}

	pw := ws.ForProject(tree)
	status, err := pw.Status()
	if err != nil {
		return fmt.Errorf("cannot determine the workshop status of sandbox %q: %w", name, err)
	}
	if !force {
		if status != "Ready" {
			return fmt.Errorf("cannot check sandbox %q for work that is not integrated because its workshop is %s; start it with 'workshop start --project %s', or re-run with --force to delete it anyway.", name, status, tree)
		}
		if err := p.checkIntegrated(name, st, pw); err != nil {
			return err
		}
	}
	if status == "Stopped" {
		if err := pw.Start(); err != nil {
			return err
		}
		status = "Ready"
	}
	if status == "Ready" || status == "Waiting" {
		if err := pw.ResetOwnership(); err != nil {
			log(fmt.Sprintf("Warning: could not reset file ownership in sandbox %q: %v", name, err))
		}
	}
	if status != "Off" {
		if err := pw.Remove(); err != nil {
			return fmt.Errorf("could not remove the workshop of sandbox %q: %w", name, err)
		}
	}
	if err := os.RemoveAll(tree); err != nil {
		return fmt.Errorf("the workshop of sandbox %q was removed, but deleting %s failed: %w\n"+
			"Files created inside the workshop can block deletion; remove the directory manually (for example: sudo rm -rf %s), then run 'my-workshop sandbox delete %s --force' again.",
			name, tree, err, tree, name)
	}
	if err := os.RemoveAll(stateDir); err != nil {
		return err
	}
	if active, err := p.active(); err == nil && active == name {
		if err := p.setActive(""); err != nil {
			return err
		}
	}
	log(fmt.Sprintf("Deleted sandbox %q.", name))
	return nil
}

// restoreDefinition restores the trusted definition into the tree and removes
// any other workshop definition in it, so that a sandbox cannot block its own
// removal by deleting, replacing, symlinking, or adding definition files.
// It never follows symlinks, so it never writes outside the tree.
func restoreDefinition(tree, rel, trusted string) error {
	// Remove the root definition first; os.Remove does not follow symlinks.
	if err := os.Remove(filepath.Join(tree, "workshop.yaml")); err != nil && !os.IsNotExist(err) {
		return err
	}

	switch fi, err := os.Lstat(filepath.Join(tree, ".workshop")); {
	case err == nil && fi.IsDir():
		// Remove each definition candidate; os.Remove on a symlink entry
		// removes the link, never its target.
		for _, pattern := range []string{"*.yaml", "*.yml"} {
			matches, err := filepath.Glob(filepath.Join(tree, ".workshop", pattern))
			if err != nil {
				return err
			}
			for _, match := range matches {
				if err := os.Remove(match); err != nil && !os.IsNotExist(err) {
					return err
				}
			}
		}
	case err == nil:
		// A symlink or regular file in place of the directory: remove the
		// entry itself.
		if err := os.Remove(filepath.Join(tree, ".workshop")); err != nil {
			return err
		}
	case os.IsNotExist(err):
		// Nothing to clean.
	default:
		return err
	}

	if dir := filepath.Dir(rel); dir != "." {
		if err := os.Mkdir(filepath.Join(tree, dir), 0o755); err != nil && !os.IsExist(err) {
			return err
		}
	}

	data, err := os.ReadFile(trusted)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(tree, filepath.FromSlash(rel)), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
