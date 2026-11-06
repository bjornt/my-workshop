# Sandboxes

[Documentation index](README.md) · [Usage and runtime behavior](usage.md) ·
[Configuration reference](configuration.md)

A **sandbox** is an independent clone of your repository with its own Workshop
environment. Coding agents run inside it without seeing your checkout's
`.git` directory, hooks, or config, and creating one never modifies your
checkout: its Workshop YAML and additions file are not edited or hidden, and
its Git state is left alone.

Sandboxes are the recommended way to run `my-workshop`; running
`my-workshop` without a command (the bare flow) is deprecated but still
works. See [usage](usage.md) for that flow.

## Requirements

- [Workshop](https://ubuntu.com/workshop) installed and configured, as for
  the bare flow.
- `git` on the host: sandbox commands run in your repository and `create`
  clones it.
- `git` inside the workshop for the agent. A clone is a real repository, so
  the usual Workshop base image must provide Git (the standard images do).

## Commands

```sh
my-workshop sandbox create [NAME] [--from REF] [--base IMAGE]
my-workshop sandbox list
my-workshop sandbox switch NAME
my-workshop sandbox delete NAME --force
my-workshop sandbox --help
```

All sandbox commands act on the Git repository that contains the current
working directory. Running them outside a Git repository fails with
`sandbox commands must be run inside a git repository`, and running them
inside a sandbox clone fails with a refusal message; my-workshop never runs
Git in its own data directory.

### Create

```console
$ my-workshop sandbox create fix-login
Cloning /home/me/src/app at 1a2b3c4 into /home/me/.local/share/my-workshop/projects/app-5d41402abc4b/trees/app-fix-login
Using additions config: /home/me/src/app/workshop.my.yaml
Updated SDKs in /home/me/.local/share/my-workshop/projects/app-5d41402abc4b/trees/app-fix-login/workshop.yaml: added omp
+ workshop launch --project /home/me/.local/share/my-workshop/projects/app-5d41402abc4b/trees/app-fix-login
+ tar -cf - -C /home/me/.omp . | workshop exec --project /home/me/…/app-fix-login -- tar -xf - -C /home/workshop/.omp
+ workshop connect --project /home/me/…/app-fix-login dev/omp:pi-auth-gateway dev/system:pi-auth-gateway
Sandbox fix-login is ready on branch sandbox/fix-login (base 1a2b3c4) and is now the active sandbox.
To connect, use 'workshop shell --project /home/me/…/app-fix-login' or 'ssh workshop@dev.app-fix-login.wp'
```

- `NAME` is optional: the first unused `sandbox-1`, `sandbox-2`, … is chosen.
  A name has 1–32 characters: lowercase letters, digits, and hyphens,
  starting and ending with a letter or digit.
- `--from REF` selects the commit to start from; the default is `HEAD`. Any
  ref or commit your repository can resolve is accepted.
- `--base IMAGE` sets the base image used only when a definition is
  generated. Without it, the additions file's `base` wins, then
  `ubuntu@24.04`. An existing definition keeps its base, as in the bare flow.

### List, switch

```console
$ my-workshop sandbox list
  NAME       STATUS   BRANCH             PATH
* fix-login  Ready    sandbox/fix-login  /home/me/.local/share/my-workshop/projects/app-5d41402abc4b/trees/app-fix-login
  spike      Stopped  sandbox/spike      /home/me/.local/share/my-workshop/projects/app-5d41402abc4b/trees/app-spike
```

`STATUS` is the Workshop status of that sandbox's project (`Ready`,
`Stopped`, `Off`). It is `Missing` when the clone directory no longer exists
and `Unknown` when Workshop cannot report a status. The active sandbox is
marked with `*`. With no sandboxes, the output suggests
`my-workshop sandbox create`.

`my-workshop sandbox switch NAME` makes NAME the active sandbox and prints
`Active sandbox: NAME`. The active sandbox is only a default for later
commands; switching starts, stops, or checks out nothing. An unknown name is
an error and changes nothing.

### Naming and hostnames

Workshop derives the environment's hostname from the sandbox directory, so
the clone lives in `trees/<project>-<name>` and the hostname is
`dev.<project>-<name>.wp` — for repository directory `app` and sandbox
`fix-login`: `dev.app-fix-login.wp`. When two host directories share a
basename, later projects get a short hash suffix in their directory names.

## What is cloned

`create` clones the committed content at `--from`:

- All objects and tags are copied; uncommitted and untracked files in your
  checkout are not copied.
- The clone is self-contained: its own `.git` directory, no remotes, and
  exactly one local branch `sandbox/NAME` at the requested commit.
- Object files are copies; none are shared (hardlinked) with your
  repository.

## Definition and additions

The sandbox's Workshop definition is taken from the clone: the root
`workshop.yaml` or a single `.workshop/*.yaml`/`*.yml` file. If the clone
has none, `workshop.yaml` is generated. The definition is then augmented
exactly as the bare command does, with the same additive SDK/plug/slot merge
and base precedence.

- **Additions are read from the host side only**: `workshop.my.yaml` beside
  the definition's location in your repository, or
  `~/.config/my-workshop/my.yaml`. A `workshop.my.yaml` inside the clone is
  never read. The same `Using additions config: …` /
  `No additions config found; running as noop.` lines are printed.
- The definition is hidden from Git inside the clone: `skip-worktree` for a
  tracked definition, a local exclude for an untracked one; Workshop's
  `.workshop.lock` is excluded too. `git status` in the sandbox is clean
  right after creation.
- A clone that defines more than one workshop (root `workshop.yaml` plus a
  `.workshop/` file, or several `.workshop/` files) is rejected; nothing is
  left behind.
- A trusted copy of the generated definition is kept outside the clone.
  Deleting a sandbox uses it to restore the definition before the workshop
  is removed.

## Where the data lives

Everything lives under `$XDG_DATA_HOME/my-workshop`, defaulting to
`~/.local/share/my-workshop` when `XDG_DATA_HOME` is unset, empty, or not an
absolute path. Each host repository gets its own project directory:

```text
<data>/my-workshop/
  projects/<repo>-<hash12>/      one per host repository
    project.json                 which sandbox is active
    sandboxes/<name>/state.json  name, branch, base commit, definition, created
    sandboxes/<name>/definition.yaml   trusted copy of the generated definition
    trees/<repo>-<name>/         the clone == Workshop project directory
```

The registry and trusted copies sit outside every clone, so an agent cannot
alter them. The clones are the only directories mounted into workshops.

## Safety rules

The trust model is: your checkout and the data directory are trusted; a
sandbox is **untrusted after its first launch**, because its contents are
under the agent's control.

- **Do not run host `git`, IDEs, or Git-aware tools in a clone directory.**
  A clone's Git config and hooks execute on the host; a tampered sandbox
  could run commands there. Git commands that inspect a sandbox run inside
  its workshop.
- **Do not run `workshop launch` or `workshop refresh` in a clone after
  editing its definition** unless you have reviewed the file: you would be
  launching agent-authored configuration on the host.
- **Sandboxes are not backups.** `delete --force` removes the workshop and
  the clone permanently, including commits that were never copied out.

## Deleting a sandbox

`my-workshop sandbox delete NAME` refuses until you add `--force`:

```text
Deleting sandbox "NAME" permanently removes its workshop and its clone at PATH,
including any commits and files that have not been copied out of it.
Re-run with --force to delete it.
```

With `--force`, my-workshop: restores the trusted definition and removes any
other definition files in the clone (an agent cannot block removal by
deleting, replacing, symlinking, or adding them, and the restore never
writes through a symlink); starts a stopped workshop and resets ownership of
`/project` so agent-created root-owned files do not block deletion; removes
the workshop; then deletes the clone and forgets the sandbox. The output is
`Deleted sandbox "NAME".`

A stopped workshop is started first; a never-launched workshop (`Off`) is
not removed.

## Recovery

- **Setup failed after the clone was made** (launch, copy, or connect
  error): the sandbox stays registered and active. Inspect it with
  `workshop info --project PATH`, fix the cause, and remove it with
  `my-workshop sandbox delete NAME --force`.
- **`delete --force` could not delete the directory**: files created inside
  the workshop can be owned by root on the host and block `rm -rf`. Remove
  the directory manually (for example `sudo rm -rf PATH`), then run
  `my-workshop sandbox delete NAME --force` again; the second run only
  forgets the sandbox.
- **The clone directory is already gone**: deletion succeeds, and the output
  suggests checking `workshop list --global` for an orphaned workshop.
- **Orphaned workshops** (a workshop whose project directory was deleted
  outside my-workshop) are listed by `workshop list --global`; see
  [Workshop's purge guide](https://ubuntu.com/workshop/docs/how-to/fix-workshops/purge/)
  for cleaning them up.

## Limits

- Commits do not move by themselves yet. Moving work between a sandbox and
  your repository (`git fetch`/`git push` with verification) is a later
  change; until then, treat everything in a sandbox as deletable.
- One workshop per sandbox; no sharing.
- Projects whose clone defines more than one workshop are rejected.
- Sandboxes are tied to the repository's absolute path; moving the
  repository orphans them.
- Uncommitted or untracked host files are not copied into a sandbox, and
  submodules and Git LFS objects get no special handling.
- Restarting or reprovisioning an existing sandbox is not a my-workshop
  command; use the Workshop CLI directly, for example
  `workshop start --project PATH`.
