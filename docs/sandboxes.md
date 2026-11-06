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
- `git` 2.31 or later on the host: `sandbox` commands run in your repository
  and `create` clones it, and `git fetch` uses `rev-parse --path-format` and
  `fetch --no-write-fetch-head`, which need 2.31.
- `git` inside the workshop for the agent. A clone is a real repository, so
  the usual Workshop base image must provide Git (the standard images do).
  Receiving pushes needs `git fetch --atomic` there, which requires Git 2.31.

## Commands

```sh
my-workshop sandbox create [NAME] [--from REF] [--base IMAGE]
my-workshop sandbox list
my-workshop sandbox switch NAME
my-workshop sandbox delete NAME [--force]
my-workshop git fetch [NAME]
my-workshop git push [NAME [BRANCH...]]
my-workshop sandbox --help
```

All `sandbox` and `git` commands act on the Git repository that contains the
current working directory. Running them outside a Git repository fails with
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

## Fetching work from a sandbox

`my-workshop git fetch [NAME]` brings every local branch of a sandbox into
your repository. `NAME` defaults to the active sandbox. The first argument
`git` selects this command family, so a workshop YAML literally named `git`
must be written as `./git` for the deprecated bare command.

```console
$ my-workshop git fetch
+ workshop list --project /home/me/.local/share/my-workshop/projects/app-5d41402abc4b/trees/app-fix-login --no-headers
Bundling the branches of sandbox fix-login inside its workshop
Fetched sandbox fix-login (base 1a2b3c4) into refs/remotes/sandbox/fix-login/:
  sandbox/fix-login/sandbox/fix-login: new, 3 commits since the base
    e4f5a6b Fix login redirect
    9c8d7e6 Merge branch 'parser' into sandbox/fix-login [merge]
    5d6e7f8 Add parser test [author: Bot <bot@example.com>]
  sandbox/fix-login/spike: rewritten since the last fetch (was 7a8b9c0), 1 commit since the base
    compare with: git range-diff 7a8b9c0...0a1b2c3
    0a1b2c3 Try a different parser
  sandbox/fix-login/old-idea: no longer in the sandbox; kept at 2b3c4d5
```

- Branch `B` of sandbox `NAME` lands at `refs/remotes/sandbox/NAME/B`, which
  Git shows and accepts as `sandbox/NAME/B`. Integrating the work stays a
  normal Git operation, for example
  `git merge sandbox/fix-login/sandbox/fix-login`. No host branch, tag,
  `HEAD`, index, or working-tree file changes, and `FETCH_HEAD` is not
  written. Each ref update is recorded in the reflog as
  `my-workshop: fetch from sandbox NAME`.
- Tags, detached commits, stashes, and other refs are not fetched.
- A fetch is all or nothing: every branch is checked before any ref moves, and
  a failed check leaves every host ref unchanged. Unreferenced objects may
  remain in the host object store until Git's normal garbage collection
  removes them.
- Each branch line shows its state relative to the previous successful fetch
  of this sandbox: `new`, `updated` (fast-forwarded), `unchanged`, or
  `rewritten since the last fetch (was OLD)` followed by a
  `compare with: git range-diff OLD...NEW` hint. The line also reports how
  many commits the branch has on top of the base.
- Below each branch, every commit in `base..tip` is listed newest first, with
  flags worth a closer look: `[merge]` for a commit with more than one parent,
  and `[author: NAME <EMAIL>]` / `[committer: NAME <EMAIL>]` when that
  identity's email differs from your repository's `user.email` (compared
  case-insensitively). Without `user.email` the flags are omitted and a final
  note says so.
- A branch an earlier fetch brought in but that no longer exists in the sandbox
  keeps its ref, reported as `no longer in the sandbox; kept at SHORT`.
  my-workshop never deletes refs under `refs/remotes/sandbox/NAME/`; delete
  them with `git update-ref -d` when you no longer need them.
- To keep the transfer small, the bundle leaves out history your repository
  already has from before the base: the base's parents and their ancestors. A
  branch whose tip lies entirely in that history is left out of the fetch. If
  every branch is like that, the full history is bundled instead, and the base
  rule rejects those branches.
- **The base rule:** every fetched branch must contain the sandbox's trusted
  base commit: the commit the sandbox was created from, or the tip of a later
  push of its base branch (see
  [Pushing host commits to a sandbox](#pushing-host-commits-to-a-sandbox)).
  A branch whose history was rewritten or that dropped the base is rejected,
  together with the whole fetch:

  ```text
  sandbox "NAME" was not fetched: these branches do not contain its base commit 1a2b3c4:
    sandbox/NAME (e4f5a6b)
  Their history was rewritten or the base was dropped. Inspect them inside the workshop; nothing was changed in REPO.
  ```

  When the current base is the tip recorded by the last push of the base
  branch, the rejection names the push and the rebase or merge target instead:

  ```text
  sandbox "NAME" was not fetched: these branches do not contain its base commit e625166:
    sandbox/NAME (4d5e6f7)
  Their history was rewritten, the base was dropped, or they do not include the latest push of main: rebase or merge them onto host/main inside the workshop. Nothing was changed in REPO.
  ```

- All text that comes from the sandbox — branch names, commit subjects, author
  and committer identities, error output — is printed with control characters
  replaced, so a sandbox cannot inject terminal escape sequences.

Failures — in every case no host ref and no recorded state changes:

- The sandbox's directory is gone:
  `sandbox "NAME" has no directory at PATH; delete it with 'my-workshop sandbox delete NAME'`.
- The workshop is not `Ready` (for example `Stopped` or `Off`):
  `the workshop of sandbox "NAME" is STATUS; start it with 'workshop start --project PATH' and retry`.
  my-workshop does not start it.
- Your repository has a remote literally named `sandbox`: its remote-tracking
  refs would collide with `refs/remotes/sandbox/`; rename it with
  `git remote rename sandbox OTHER`.
- The base commit no longer exists in your repository: an error naming the
  base commit.
- The sandbox has no local branches:
  `could not create a bundle in sandbox "NAME": the sandbox has no branches`.
- Bundle creation fails inside the workshop, or the bundle is malformed or
  needs commits your repository does not have: an error naming the sandbox
  with the sanitized Git error output.
- An object in the bundle fails Git's object checks (`fsck`), for example a
  commit with a malformed author line:
  `objects from sandbox "NAME" failed verification: …`. The bad objects are
  not stored in your repository.
- A namespace ref cannot be written, for example because a kept
  `sandbox/NAME/a` blocks a new branch `a/b`: the error from the ref update;
  deleting the kept ref with `git update-ref -d refs/remotes/sandbox/NAME/a`
  resolves it.

Before the fetch, the sandbox's trusted Workshop definition is restored, as
`sandbox delete --force` already does, so a sandbox cannot break the fetch by
deleting, replacing, symlinking, or adding definition files.

Under the hood, the commits leave the sandbox as a Git bundle created by Git
inside its workshop and streamed out through `workshop exec`. The host
unpacks the bundle into a scratch quarantine repository, verifies the objects
there, and only then moves refs (see
[ADR 0002](adr/0002-verified-bundle-fetch.md)).

## Pushing host commits to a sandbox

`my-workshop git push [NAME [BRANCH...]]` sends host branches into a sandbox
as remote-tracking refs, so an agent that is already working there can rebase
or merge onto them with normal Git. `NAME` defaults to the active sandbox;
the first positional argument is always the sandbox, so name it when naming
branches. A branch is written as `main` or `refs/heads/main`; several
branches can be pushed at once, and duplicates are pushed once.

```console
$ my-workshop git push
+ workshop list --project /home/me/.local/share/my-workshop/projects/app-5d41402abc4b/trees/app-fix-login --no-headers
Bundling main for sandbox fix-login
Pushed to sandbox fix-login under refs/remotes/host/:
  host/main: updated, now e625166 (was 1a2b3c4)
The base of sandbox fix-login moved from 1a2b3c4 to e625166. Every sandbox branch must contain it to be fetched; rebase or merge them onto host/main inside the workshop.
```

Inside the workshop the pushed branches appear under `refs/remotes/host/`,
for example as the target of `git rebase host/main`. A push changes nothing
else in the sandbox — not `HEAD`, local branches, index, or working tree —
and nothing in your repository: the bundle is created from your repository
and streamed into the workshop, where Git receives it, so no sandbox hook or
configuration ever runs on the host.

**The base branch.** `sandbox create` records the branch that `--from` named
(`HEAD` while a branch is checked out, `main`, or `refs/heads/main`). Without
`BRANCH...`, that branch is pushed. A sandbox created from a detached `HEAD`,
a tag, a commit ID, or an expression such as `HEAD~1` has no base branch; it
can still receive branches named explicitly, but its base never moves.

Each pushed branch is reported with its state relative to the previous
successful push of that branch to this sandbox:

| State | Meaning |
| --- | --- |
| `new, now SHORT` | First push of this branch to the sandbox. |
| `unchanged, at SHORT` | Same tip as the previous push. |
| `updated, now SHORT (was OLD)` | The previous pushed tip is an ancestor of the new tip. |
| `rewritten since the last push, now SHORT (was OLD)` | The host branch was rewritten since the previous push. |

**The base moves.** Pushing the base branch moves the sandbox's trusted base
to its tip whenever the tip differs from the current base — even when the
host branch was rewritten or reset to an older commit, because the host is
trusted. From then on `git fetch` requires every sandbox branch to contain
the new base, exactly as it required the original base. Branches that predate
the move must be rebased or merged onto `host/BRANCH` before the next fetch,
so fetch before pushing when branches should not need a rebase. The base line
is printed only when the base actually moves: not when the base branch was
not pushed, and not when its tip already is the base.

Failures — in every case the recorded base and pushed tips stay as they were:

- No `BRANCH` given and the sandbox has no base branch:
  `sandbox "NAME" has no base branch because it was not created from a branch; name the branches to push: my-workshop git push NAME BRANCH...`.
- A named branch does not exist in your repository:
  `no branch named "BRANCH" in REPO`. Nothing is sent.
- The sandbox's directory is gone, or its workshop is not `Ready`: the same
  messages as `git fetch`. my-workshop does not start the workshop.
- Git inside the workshop cannot receive the bundle, for example because the
  sandbox no longer has history that the bundle builds on, or a sandbox ref
  blocks `refs/remotes/host/BRANCH`:
  `could not deliver branches to sandbox "NAME": …` with Git's sanitized
  error output. Refs inside the sandbox may have moved, depending on how far
  Git got; re-running the push after fixing the sandbox is safe.

Before the transfer, the sandbox's trusted Workshop definition is restored,
as `git fetch` does.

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
    sandboxes/<name>/state.json  name, branch, base commit and base branch, definition, created, fetched and pushed tips
    sandboxes/<name>/definition.yaml   trusted copy of the generated definition
    tmp/                         scratch space for transfers, removed after each
    trees/<repo>-<name>/         the clone == Workshop project directory
```

The registry and trusted copies sit outside every clone, so an agent cannot
alter them. The clones are the only directories mounted into workshops.
`state.json` records the tip of every branch of the last successful fetch
(`fetched`) and of every host branch of the last successful push (`pushed`),
outside the clone so the agent cannot alter it; branches that no longer exist
in the sandbox keep their earlier record. It also records the base branch
(`base_branch`) that `sandbox create --from` named, which the default push
targets.

## Safety rules

The trust model is: your checkout and the data directory are trusted; a
sandbox is **untrusted after its first launch**, because its contents are
under the agent's control.

- **Do not run host `git`, IDEs, or Git-aware tools in a clone directory.**
  A clone's Git config and hooks execute on the host; a tampered sandbox
  could run commands there. Git commands that inspect a sandbox run inside
  its workshop.
- **Fetched commits are agent-authored.** `git fetch` verifies object
  integrity and that every branch still contains the base; it does not judge
  intent. Review the flagged commits before merging, building, or running
  them on the host. Fetching never runs anything from the sandbox on the
  host.
- **Do not run `workshop launch` or `workshop refresh` in a clone after
  editing its definition** unless you have reviewed the file: you would be
  launching agent-authored configuration on the host.
- **Sandboxes are not backups.** `delete --force` removes the workshop and
  the clone permanently, including commits that were never copied out.

## Deleting a sandbox

`my-workshop sandbox delete NAME` (without `--force`) checks the sandbox from
inside its workshop and deletes it when nothing would be lost:

- every sandbox branch tip is a commit your repository already has and that is
  an ancestor of (or equal to) the base, a tip recorded by a previous
  successful fetch, or a tip recorded by a previous successful push of this
  sandbox; and
- `git status --porcelain` inside the workshop prints nothing. That means no
  uncommitted changes and no untracked, non-ignored files.

A fresh sandbox that nobody changed can therefore be deleted without
`--force`. The check needs a running workshop: when it is not `Ready`, delete
refuses with
`cannot check sandbox "NAME" for unfetched work because its workshop is STATUS; start it with 'workshop start --project PATH', or re-run with --force to delete it anyway.`
and never starts it.

Otherwise it refuses and changes nothing:

```text
Sandbox "fix-login" has work that has not been fetched:
  branch sandbox/fix-login (e4f5a6b) has commits that have not been fetched
  the working tree has uncommitted changes or untracked files
Fetch commits with 'my-workshop git fetch fix-login', or re-run with --force to delete it anyway.
```

With `--force`, my-workshop deletes regardless: it restores the trusted
definition and removes any other definition files in the clone (an agent
cannot block removal by deleting, replacing, symlinking, or adding them, and
the restore never writes through a symlink); starts a stopped workshop and
resets ownership of `/project` so agent-created root-owned files do not block
deletion; removes the workshop; then deletes the clone and forgets the
sandbox. The output is `Deleted sandbox "NAME".`

A stopped workshop is started first (only with `--force`); a never-launched
workshop (`Off`) is not removed. When the clone directory is already gone,
nothing can be lost, so deletion succeeds without `--force`. Namespace refs
and objects fetched from the sandbox stay in your repository after the
sandbox is deleted.

## Recovery

- **Setup failed after the clone was made** (launch, copy, or connect
  error): the sandbox stays registered and active. Inspect it with
  `workshop info --project PATH`, fix the cause, and remove it with
  `my-workshop sandbox delete NAME --force`.
- **`git fetch` rejected: a branch does not contain the base**: inspect the
  sandbox's history from inside its workshop
  (`workshop exec --project PATH -- git -C /project log --oneline --graph --all`),
  fix the branch there or delete it, then fetch again. Nothing in your
  repository was changed.
- **`git fetch` rejected: verification failed** (`objects from sandbox …
  failed verification`): the sandbox produced Git objects that fail `fsck`.
  Treat the sandbox as compromised; the objects were not stored.
- **`git push` could not deliver branches** (`could not deliver branches to
  sandbox …`): a ref inside the sandbox blocks `refs/remotes/host/BRANCH`, or
  the sandbox no longer has the history the bundle builds on. Fix the
  blocking ref or the missing history inside the workshop, then re-run the
  push.
- **`git fetch` rejected after a push** (the rejection names `host/BRANCH`):
  the sandbox's branches do not include the latest push of the base branch.
  Rebase or merge them onto `host/BRANCH` inside the workshop, or delete the
  branch, then fetch again.
- **`git fetch` rejected: a ref update conflict**: a kept namespace ref
  blocks the update. Delete it with
  `git update-ref -d refs/remotes/sandbox/NAME/BRANCH` and fetch again.
- **`git fetch` says the workshop is not `Ready`**: start it with
  `workshop start --project PATH` and retry; my-workshop does not start it.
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

- my-workshop fetches commits out of a sandbox into a remote-tracking
  namespace and pushes host branches into one, but does not transfer untracked
  files. Only branches are pushed, and `refs/remotes/host/` is never pruned;
  tags and detached commits are not fetched.
- One workshop per sandbox; no sharing.
- Projects whose clone defines more than one workshop are rejected.
- Sandboxes are tied to the repository's absolute path; moving the
  repository orphans them.
- Uncommitted or untracked host files are not copied into a sandbox, and
  submodules and Git LFS objects get no special handling.
- Restarting or reprovisioning an existing sandbox is not a my-workshop
  command; use the Workshop CLI directly, for example
  `workshop start --project PATH`.
