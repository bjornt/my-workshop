# Sandboxes

[Documentation index](README.md) · [Usage and runtime behavior](usage.md) ·
[Configuration reference](configuration.md)

A **sandbox** is an independent clone of your repository with its own Workshop
environment. Coding agents run inside it without seeing your checkout's
`.git` directory, hooks, or config, and creating one never modifies your
checkout: its Workshop YAML and additions file are not edited or hidden, and
its Git state is left alone.

Sandboxes are the recommended way to run `my-workshop`. On a branch, the
porcelain covers the loop: [`my-workshop launch`](#launch-shell) creates or
re-enters that branch's sandbox, `my-workshop shell` enters it,
`my-workshop info` reports on it, and `my-workshop remove` deletes it. The
explicit-name plumbing (`sandbox …`, `changes pull`, `changes push`) stays
underneath for cases the porcelain does not cover. Running `my-workshop` without a command
(the bare flow) is deprecated but still works; see [usage](usage.md) for that
flow.

## Requirements

- [Workshop](https://ubuntu.com/workshop) installed and configured, as for
  the bare flow.
- `git` 2.31 or later on the host: `sandbox` commands run in your repository
  and `create` clones it, and the `changes` transfers use
  `rev-parse --path-format` and `fetch --no-write-fetch-head`, which need
  2.31.
- `git` inside the workshop for the agent. A clone is a real repository, so
  the usual Workshop base image must provide Git (the standard images do).
  Receiving pushes needs `git fetch --atomic` there, which requires Git 2.31.
  The untracked-file transfer also needs `sh`, `mktemp`, `dirname`, `chmod`,
  `mv`, and `cat`, and the working-state patch transfer needs `head` and
  `tail`, inside the workshop (standard images provide them).

## Commands

The porcelain derives its sandbox from the branch you are on:

```sh
my-workshop launch [--from REF] [--base IMAGE] [--name NAME]
my-workshop shell [NAME]
my-workshop info [NAME|--all]
my-workshop list [--verbose]
my-workshop remove [NAME] [--force]
```

The plumbing names the sandbox explicitly:

```sh
my-workshop sandbox create [NAME] [--from REF] [--base IMAGE]
my-workshop sandbox list
my-workshop sandbox switch NAME
my-workshop sandbox delete NAME [--force]
my-workshop changes fetch [NAME]
my-workshop changes exec [--force] [NAME --] CMD [ARG...]
my-workshop changes pull [NAME] [--force|--re-sign] [--commits-only] [--no-fetch]
my-workshop changes push [NAME [REF...]] [--force]
my-workshop changes pull [NAME] --paths [--force] [PATH...]
my-workshop changes push [NAME] --paths [--force] [PATH...]
my-workshop sandbox --help
```

All these commands act on the Git repository that contains the current working
directory. Running them outside a Git repository fails with
`sandbox commands must be run inside a git repository`, and running them
inside a sandbox clone fails with a refusal message; my-workshop never runs
Git in its own data directory.

## Branches and sandboxes

There is one sandbox per branch. Branch `B` maps to the sandbox name `slug(B)`:
lowercase, every run of characters outside `[a-z0-9]` collapsed to a single
hyphen, leading and trailing hyphens trimmed, truncated to 30 bytes — the same
rule that maps repository directory names to directory slugs.
`fix-login` → `fix-login`; `feature/oauth_fix` → `feature-oauth-fix`.

A sandbox records the host branch it belongs to in its state. A sandbox created
with `launch --name NAME`, or by the plumbing (`sandbox create`), records no
branch, so it is never a branch-derived default.

**Default resolution.** When no `NAME` is given, `shell`, `info`, `remove`, and
a bare `changes pull`/`changes push` resolve the sandbox in this order:

1. the sandbox derived from the current branch — a name match whose recorded
   branch is the current branch or is unrecorded;
2. otherwise an error naming the situation and what exists:

   ```text
   no sandbox for branch "fix-login"; launch one with 'my-workshop launch' or name one: oauth-fix, spike
   ```

   On a detached `HEAD` step 1 does not apply; commands fall to the active
   sandbox, then to the error:
   `no active sandbox; launch one with 'my-workshop launch --name NAME' or name one: oauth-fix, spike`.
   When no sandboxes exist at all, the `or name one: …` part is omitted.

A name match recorded for a *different* branch does not resolve. Slug
truncation or punctuation can collide — `feature/x` and `feature-x` both derive
`feature-x` — and when that happens `launch` refuses and names both branches:

```text
cannot launch: branch "feature/x" derives the sandbox name "feature-x", but that sandbox belongs to branch "feature-x"; name yours with 'my-workshop launch --name NAME'
```

A sandbox that carries no recorded branch (one created by the plumbing before
this rule, or with `--name`) is adopted instead: `launch` records the branch,
logs `Sandbox "fix-login" is now tied to branch "fix-login".`, and re-enters it.

## The porcelain

### Launch, shell

`my-workshop launch` is idempotent. On branch `fix-login` with no sandbox yet,
it clones the repository at the branch's tip, prepares and hides the Workshop
definition, launches and provisions the workshop (additions, copies,
connections — exactly as `sandbox create` does today), records the branch, and
makes the sandbox active:

```console
$ my-workshop launch
Cloning /home/me/src/app at 1a2b3c4 into /home/me/.local/share/my-workshop/projects/app-5d41402abc4b/trees/app-fix-login
Using additions config: /home/me/src/app/workshop.my.yaml
Updated SDKs in /home/me/…/app-fix-login/workshop.yaml: added omp
+ workshop launch --project /home/me/…/app-fix-login
+ tar -cf - -C /home/me/.omp . | workshop exec --project /home/me/…/app-fix-login -- tar -xf - -C /home/workshop/.omp
+ workshop connect --project /home/me/…/app-fix-login dev/omp:pi-auth-gateway dev/system:pi-auth-gateway
Sandbox fix-login is ready on branch sandbox/fix-login (base 1a2b3c4).
Enter it with 'my-workshop shell' or 'ssh workshop@dev.app-fix-login.wp'.
```

When the branch's sandbox already exists, `launch` never re-clones: it restores
the trusted definition if it was changed in the sandbox (logging that it did),
starts the workshop when it is `Stopped`, re-runs the provisioning copies and
connections, and prints the same two ready lines. A workshop that is `Off` is
launched and provisioned from scratch. The dirty-tree warning below fires on
every launch, creating or re-entering.

- `--from REF` selects the start commit and records the base ref as given;
  `--base IMAGE` sets the generated definition's base. Both apply only while
  creating the sandbox — on an existing one they are a usage error:
  `sandbox "fix-login" already exists; --from and --base apply only when creating it`.
- `--name NAME` overrides the derived name and unties the sandbox from the
  branch (no branch is recorded, so it never becomes a branch-derived default).
  It is the escape from a collision and from a detached `HEAD`, which otherwise
  refuses: `cannot launch: HEAD is detached, so no branch gives the sandbox a name; name one with 'my-workshop launch --name NAME'`.
- A branch with no commits yet cannot be the sandbox's base, so launch
  refuses before anything is cloned:
  `branch "main" has no commits yet; make the first commit (an empty one works: git commit --allow-empty), then try again`.
- A dirty host working tree is a warning, not a refusal — the clone holds
  committed content only:

  ```text
  warning: 3 uncommitted or untracked paths in /home/me/src/app are not in the sandbox; copy them with 'my-workshop changes push [--paths PATH...]'
  ```

  `1 uncommitted or untracked path` is used in the singular.
- A clone directory that was deleted externally while the state remains refuses
  with the recovery:
  `the clone of sandbox "fix-login" is missing; remove it with 'my-workshop remove fix-login' and launch again`.

`my-workshop shell [NAME]` enters the resolved sandbox: it restores the trusted
definition when it was changed (logging
`warning: the workshop definition of sandbox "fix-login" was changed in the sandbox; restored the trusted copy`),
starts the workshop when it is `Stopped`, prints
`Entering sandbox "fix-login".`, then runs `workshop shell --project <tree>`
with the terminal's stdin/stdout/stderr attached, so the session behaves exactly
like Workshop's own. When no sandbox resolves while on a branch:

```text
no workshop for branch "fix-login"; create it with 'my-workshop launch'
```

When the active pointer resolves instead, `shell` enters that sandbox and the
`Entering sandbox …` line makes the fallthrough visible.

### Info

`my-workshop info [NAME|--all]` reports on the resolved sandbox; see
[Checking a sandbox's status](#checking-a-sandboxs-status). `--all` prints the
table of every sandbox of this repository, with the BRANCH column showing each
sandbox's recorded host branch (`-` when untied):

```console
$ my-workshop info --all
  NAME       STATUS   BRANCH      PATH
* fix-login  Ready    fix-login   /home/me/.local/share/my-workshop/projects/app-5d41402abc4b/trees/app-fix-login
  oauth-fix  Stopped  -           /home/me/.local/share/my-workshop/projects/app-5d41402abc4b/trees/app-oauth-fix
```

With no sandboxes at all: `No sandboxes for /home/me/src/app. Create one with
'my-workshop launch'.` A bare `info` on a branch with no sandbox yet is a
report, not a failure (exit status 0), because the path is derivable:

```text
No workshop for branch "fix-login".
'my-workshop launch' creates it at /home/me/.local/share/my-workshop/projects/app-5d41402abc4b/trees/app-fix-login
```

`--all` and a `NAME` together are a usage error
(`usage: my-workshop info [NAME|--all]`).

### List

`my-workshop list [--verbose]` prints a table of every Ready workshop in the
repository — the workshops that are currently running and reachable:

```console
$ my-workshop list
  NAME       HOSTNAME
  fix-login  dev.app-fix-login.wp
  oauth-fix  dev.app-oauth-fix.wp
```

Stopped, Missing, and Unknown workshops are omitted. When no workshops are
running it prints `No running workshops.` (exit status 0). `--verbose` /
`-v` adds a PATH column with the clone directory of each workshop.

Use [`info --all`](#info) for the full inventory including stopped workshops,
and `info NAME` for the detailed status of one sandbox.

### Remove

`my-workshop remove [NAME] [--force]` deletes the resolved sandbox with the
semantics of [`sandbox delete`](#deleting-a-sandbox): without `--force` it
refuses while any branch tip is not integrated or the working tree is dirty; with
`--force` it deletes regardless. The plumbing keeps `sandbox delete NAME`.

## The plumbing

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

- The clone's local Git config receives the host repository's effective
  `user.name` and `user.email`, so commits inside the workshop use the same
  identity. The first fetch gives the escrow repository the same identity.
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

## Pulling work from a sandbox

`my-workshop changes pull [NAME]` fetches every local branch of a sandbox into
its **escrow** — a separate Git repository outside your checkout — integrates
the sandbox's main branch (`sandbox/NAME`) into the branch you are on, and then
copies the sandbox's working-tree state.
`NAME` defaults to the [resolved sandbox](#branches-and-sandboxes) (the
current branch's sandbox, then the active one). The first argument `changes`
selects this command family, so a workshop YAML literally named `changes` must
be written as `./changes` for the deprecated bare command. `my-workshop git …`
is a removed command: `my-workshop git fetch` fails with a pointer to
`my-workshop changes fetch`, and `my-workshop git push` with one to
`changes push`.

The command has three steps. The **fetch** is the verified bundle transfer:
every sandbox branch lands in the escrow, all-or-nothing, with the base rule
enforced and every commit flagged, and the sandbox's working state is captured
and recorded. The **integrate** then moves your branch, but only when the
sandbox belongs to it (see [Integrate](#integrate) below), sourcing the sandbox
tip from the escrow. The **working-state step** then applies the staged
edits, unstaged edits, and untracked files that the fetch recorded (see
[Working-state step](#working-state-step)). `changes pull --commits-only`
skips the working-state step.

Reviewing before anything lands on your branch is
`my-workshop changes fetch [NAME]`: it runs the same verified fetch into the
escrow and prints the escrow's path as its only standard-output line. The
escrow is a normal Git repository with a working tree, so plain Git and
Git-aware tools can inspect the agent's work before it integrates. The escrow
also holds the sandbox's staged edits in its index, its unstaged edits in its
working tree, and its untracked files, so `git -C ESCROW status` and
`git -C ESCROW diff` show everything a pull would land, not just the commits:

```sh
git -C "$(my-workshop changes fetch)" log -p @{upstream}..
```

`@{upstream}` of `sandbox/NAME` is the sandbox's trusted base, so
`@{upstream}..` is exactly the agent's commits. `changes pull --no-integrate`
is gone; its job is `changes fetch`. The old flag is a usage error:
`'--no-integrate' was replaced by 'my-workshop changes fetch'`.

The reviewed flow, so that exactly what you reviewed lands even if the agent
keeps working meanwhile:

```sh
my-workshop changes fetch \
  && my-workshop changes exec git log -p @{upstream}.. \
  && my-workshop changes pull --no-fetch
```

`--no-fetch` integrates the escrow and the recorded working state as the last
`changes fetch` left them — the integrate and working-state output is that of
a plain pull — and never contacts the sandbox, so it also works with the
workshop stopped. It combines with `--force`, `--re-sign`, and
`--commits-only` as a plain pull does, but it cannot be combined with
`--paths`. Without a fetch it refuses:

```text
sandbox "fix-login" has no escrow yet; run 'my-workshop changes fetch fix-login' first
```

When the last fetch attempt failed, the escrow still holds the last
successful fetch, and the pull says so after its first line:

```text
Note: the last fetch from sandbox fix-login failed; the escrow holds the last successful fetch.
```

### Reviewing the escrow with `changes exec`

`my-workshop changes exec [--force] [NAME --] CMD [ARG...]` runs `CMD` on
this host with the sandbox's escrow as its working directory, so any tool —
`git log`, tig, an editor — reviews exactly what `changes pull --no-fetch`
would land. `NAME` defaults to the
[resolved sandbox](#branches-and-sandboxes); a named sandbox is written
before `--`. Options come before `CMD`; everything from `CMD` on is passed
to it untouched, so `my-workshop changes exec git log -p @{upstream}..`
works as typed. A leading `--` without `NAME` is accepted and ignored, and
a command whose own first argument is `--` must be written with an explicit
name. Shell parsing is yours to ask for:
`my-workshop changes exec sh -c '…'`.

The command sees the caller's environment plus:

| Variable | Value |
| --- | --- |
| `MY_WORKSHOP_SANDBOX` | the sandbox name |
| `MY_WORKSHOP_BASE` | full commit ID of the base the escrow was fetched against (`@{upstream}`) |
| `MY_WORKSHOP_TIP` | full commit ID of the escrow's `sandbox/NAME`, or empty when the sandbox had no such branch |

Standard input, output, and error are the caller's, so interactive tools
work. Ctrl-C reaches the command as it would without `my-workshop` in
between; `SIGTERM` and `SIGHUP` sent to `my-workshop` are passed on to the
command, and `my-workshop` waits for the command instead of exiting first.
The exit status is the command's: `128 + signal number` when a signal killed
it, 127 when it was not found, and 126 when it could not be started — the
last two with a message on standard error — so it gates a shell chain.

It runs on the host. To work inside the sandbox, use `my-workshop shell`.

Before running `CMD`, `changes exec` checks that the escrow still matches
the sandbox: the same branches at the same tips, the same checked-out
branch, the same staged and unstaged edits, and the same untracked files
with the same contents. The check reads the sandbox inside its workshop
without writing anything there. It refuses in these cases, and changes
nothing:

```text
the escrow of sandbox "fix-login" is out of date: the sandbox has changed since the last fetch; run 'my-workshop changes fetch fix-login' first, or re-run with --force to use the escrow as last fetched
```

```text
cannot check whether the escrow of sandbox "fix-login" is up to date because its workshop is Stopped; start it with 'workshop start --project PATH', or re-run with --force to use the escrow as last fetched
```

```text
cannot check whether the escrow of sandbox "fix-login" is up to date: ERROR
Re-run with --force to use the escrow as last fetched.
```

An escrow fetched by a version without this check counts as out of date
until the next fetch. `--force` skips the check entirely and never contacts
the workshop. Without an escrow, `--force` cannot help:

```text
sandbox "fix-login" has no escrow yet; run 'my-workshop changes fetch fix-login' first
```

The check is advisory, like `info`'s Git lines: the sandbox reports its own
state, so a sandbox that lies can only make a review look at an older
escrow. What lands is still decided by `changes pull --no-fetch`, which
integrates the escrow as fetched.

### The verified fetch step

```console
$ my-workshop changes fetch
Bundling the branches of sandbox fix-login inside its workshop
Fetched sandbox fix-login (base 1a2b3c4) into its escrow /home/me/.local/share/my-workshop/projects/app-5d41402abc4b/sandboxes/fix-login/escrow:
  sandbox/fix-login: new, 2 commits since the base
    e4f5a6b Fix login redirect
    5d6e7f8 Add parser test [author: Bot <bot@example.com>]
  spike: rewritten since the last fetch (was 7a8b9c0), 1 commit since the base
    compare with: git -C '/home/me/.local/share/my-workshop/projects/app-5d41402abc4b/sandboxes/fix-login/escrow' range-diff 7a8b9c0...0a1b2c3
    0a1b2c3 Try a different parser
  old-idea: no longer in the sandbox; kept in the escrow at 2b3c4d5
Working state of sandbox fix-login in the escrow:
  src/login.go: staged
  src/parser.go: unstaged
  notes.md: untracked
/home/me/.local/share/my-workshop/projects/app-5d41402abc4b/sandboxes/fix-login/escrow
```

Everything except the last line goes to standard error; the last line is the
only standard output. `changes pull` prints the same report to its usual
output and then integrates.

- The fetch step changes nothing in your repository: it writes only the
  escrow, which lives outside your checkout. Branch `B` of sandbox `NAME`
  becomes local branch `B` of the escrow, and `FETCH_HEAD` is not written;
  each ref update is recorded in the escrow's reflog as
  `my-workshop: fetch from sandbox NAME`. The integrate step is what moves
  your branch.
- The escrow is a normal repository with a working tree: `sandbox/NAME` is
  checked out at its fetched tip with a clean working tree, and `@{upstream}`
  of `sandbox/NAME` is the sandbox's trusted base. When the sandbox has no
  `sandbox/NAME` branch, the escrow is checked out at the base with a detached
  `HEAD`, and the report says so.
- The fetch also moves the sandbox's uncommitted work into the escrow and
  reports it under `Working state of sandbox NAME in the escrow:`. The
  capture uses the same commands as the [working-state
  step](#working-state-step): `git diff --binary --cached` for the staged
  edits, `git diff --binary` for the unstaged edits, and the verified
  bundle transport for the untracked files. After the escrow's refs move
  and it is checked out fresh, the staged edits are applied to the escrow's
  index, the unstaged edits to its working tree, and the untracked files
  are written as regular files — so the escrow's index, working tree, and
  untracked files mirror the sandbox's (ignored files excluded), and
  `git -C ESCROW status`, `git -C ESCROW diff`, and `git -C ESCROW diff
  --cached` show what a pull would land.
- The same rules that the working-state step enforces on your repository
  decide what may enter the escrow. When they refuse, the fetch still
  succeeds — the commits are fetched as usual — and the report names what
  was left out:

  ```text
  Working state of sandbox fix-login was not applied in the escrow:
    link: is a symbolic link
  'my-workshop changes pull' checks it again against your repository.
  ```

  ```text
  Working state of sandbox fix-login in the escrow:
    src/login.go: staged
    untracked files were not copied into the escrow:
      untracked files from sandbox "fix-login" were not fetched:
        link: is a symbolic link
      Nothing was written to /home/me/…/sandboxes/fix-login/escrow.
  ```

  A sandbox with no uncommitted work adds no lines to the report. Each
  fetch checks the escrow out fresh before applying, so the working state
  it holds is replaced by every fetch, and work that vanished from the
  sandbox vanishes from the escrow too. The captured files are also
  recorded in the sandbox's state directory; the working-state step of a
  later pull applies that record, not the escrow's contents.
- The capture runs before any escrow ref moves, so a capture failure — the
  workshop stops returning output, a patch cannot be read — fails the
  fetch like a bundle failure, leaving the escrow unchanged.
- Tags, detached commits, stashes, and other refs are not fetched.
- A fetch is all or nothing: every branch is checked before any escrow ref
  moves, and a failed check leaves the escrow unchanged. Unreferenced objects
  may remain in the escrow until Git's normal garbage collection removes them.
- Each branch line shows its state relative to the previous successful fetch
  of this sandbox: `new`, `updated` (fast-forwarded), `unchanged`, or
  `rewritten since the last fetch (was OLD)` followed by a
  `compare with: git -C ESCROW range-diff OLD...NEW` hint naming the escrow
  path, quoted so it pastes into a shell. The line also reports how many
  commits the branch has on top of the base.
- Below each branch, every commit in `base..tip` is listed newest first, with
  flags worth a closer look: `[merge]` for a commit with more than one parent,
  and `[author: NAME <EMAIL>]` / `[committer: NAME <EMAIL>]` when that
  identity's email differs from your repository's `user.email` (compared
  case-insensitively). Without `user.email` the flags are omitted and a final
  note says so.
- A branch an earlier fetch brought in but that no longer exists in the sandbox
  stays in the escrow, reported as
  `no longer in the sandbox; kept in the escrow at SHORT`. my-workshop never
  deletes an escrow branch; it is removed with the sandbox.
- To keep the transfer small, the bundle leaves out history your repository
  already has from before the base: the base's parents and their ancestors. A
  branch whose tip lies entirely in that history is left out of the fetch. If
  every branch is like that, the full history is bundled instead, and the base
  rule rejects those branches.
- **The base rule:** every fetched branch must contain the sandbox's trusted
  base commit: the commit the sandbox was created from, or the tip of a later
  push of its base ref (see
  [Pushing host commits to a sandbox](#pushing-host-commits-to-a-sandbox)).
  A branch whose history was rewritten or that dropped the base is rejected,
  together with the whole fetch:

  ```text
  sandbox "NAME" was not fetched: these branches do not contain its base commit 1a2b3c4:
    sandbox/NAME (e4f5a6b)
  Their history was rewritten or the base was dropped. Inspect them inside the workshop; nothing was changed in REPO.
  ```

  When the current base is the tip recorded by the last push of the base ref,
  the rejection names the push and the rebase or merge target instead:

  ```text
  sandbox "NAME" was not fetched: these branches do not contain its base commit e625166:
    sandbox/NAME (4d5e6f7)
  Their history was rewritten, the base was dropped, or they do not include the latest push of origin/main: rebase or merge them onto host/origin/main inside the workshop. Nothing was changed in REPO.
  ```

- All text that comes from the sandbox — branch names, commit subjects, author
  and committer identities, error output — is printed with control characters
  replaced, so a sandbox cannot inject terminal escape sequences.

Failures — in every case no escrow ref, base, or fetched tip changes. A
failure detected before the transfer starts — the directory is gone, the
workshop is not `Ready`, a missing base, an escrow that cannot be created — is
not recorded, because it says nothing about the sandbox's contents. Every
failure after that point — a failed bundle creation, an unreadable bundle,
objects that fail verification, a branch rejected by the base rule, a ref
update conflict, a checkout that fails after the refs move — is recorded as
the sandbox's last fetch outcome, which `my-workshop info` shows; the next
successful fetch replaces it:

- The sandbox's directory is gone:
  `sandbox "NAME" has no directory at PATH; delete it with 'my-workshop sandbox delete NAME'`.
- The workshop is not `Ready` (for example `Stopped` or `Off`):
  `the workshop of sandbox "NAME" is STATUS; start it with 'workshop start --project PATH' and retry`.
  my-workshop does not start it.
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
  not stored in the escrow.
- The escrow cannot be created, for example because the data directory is
  not writable: the Git error is shown and nothing is recorded, as for the
  other failures before the transfer.
- An escrow ref cannot be written, for example because a kept escrow branch
  `a` blocks a new branch `a/b`: the error from the ref update; deleting the
  kept branch with `git -C ESCROW branch -D a` resolves it.
- The escrow cannot be checked out after its refs moved: the error is shown
  and recorded as the last fetch outcome; the next fetch retries.

Before the fetch, the sandbox's trusted Workshop definition is restored, as
`sandbox delete` does, so a sandbox cannot break the fetch by deleting,
replacing, symlinking, or adding definition files.

Under the hood, the commits leave the sandbox as a Git bundle created by Git
inside its workshop and streamed out through `workshop exec`. The host
unpacks the bundle into a scratch quarantine repository that borrows the
escrow's objects, verifies them there, and only then moves the escrow's refs
(see [ADR 0002](adr/0002-verified-bundle-fetch.md) and
[ADR 0009](adr/0009-escrow-repository.md)).

### Integrate

When the resolved sandbox's recorded branch is the branch you are on, its main
branch integrates into your branch after the fetch. Host Git runs against your
repository; the sandbox is never invoked for the integrate itself.

- **Fast-forward** (your tip is an ancestor of the sandbox tip): `git merge
  --ff-only` semantics, working tree updated. The undo tip is your branch's tip
  before the pull. The `undo with:` line prints after the working-state step,
  so the undo command undoes the whole transfer.

  ```text
  Integrated into fix-login: fast-forwarded to b647084 (2 commits)
  undo with: git reset --hard de1dbfe
  ```

  `1 commit` is used in the singular.
- **Already current** (your tip is the sandbox tip):
  `Integrated into fix-login: already up to date` — no undo line, nothing
  moved. The working-state step still runs, so a re-run after a partial
  transfer still brings the rest.
- **Diverged** (you committed, the agent committed): the integrate refuses;
  your branch is never merged or rebased for you. The fetch results stand; only
  the integrate is refused:

  ```text
  your branch has commits the sandbox does not; integrate by hand (git merge e4f5a6b) or discard your commits and take the sandbox's chain with 'my-workshop changes pull --force'
  ```
- **`--force`** for a rewritten chain (the agent rebased): resets your branch
  to the sandbox tip, but only when your current tip is the sandbox's recorded
  base, one of its recorded fetched tips, the tip the last integrate moved
  your branch to, or its recorded signed tip. Any other tip may hold your own
  unpublished commits, and `--force` refuses too:

  ```text
  Integrated into fix-login: reset to b647084 with --force (was de1dbfe)
  undo with: git reset --hard de1dbfe
  ```

  ```text
  refusing to reset branch "fix-login": its tip de1dbfe is neither the sandbox's base, a fetched or integrated tip, nor the recorded signed tip, so resetting could discard your own commits; integrate by hand with 'git merge e4f5a6b'
  ```

  The integrated tip is what lets `--force` work after a separate
  `changes fetch`: that fetch replaces the recorded fetched tips, but the tip
  the last integrate put on your branch is still accepted.
- **Merge failure** (for example your dirty tree blocks the fast-forward):
  Git's own error is shown, the fetch results stand, and re-running the pull
  after committing or stashing re-attempts the integrate.

The escrow is updated and your branch is left untouched — review with plain
Git — when integrate does not apply. Each case prints one note with a command
that works on its own:

```text
integrate skipped: HEAD is detached; integrate by hand with: git fetch '/home/me/…/sandboxes/fix-login/escrow' sandbox/fix-login && git merge FETCH_HEAD
integrate skipped: sandbox "oauth-fix" is not tied to a branch; integrate by hand with: git fetch '/home/me/…/sandboxes/oauth-fix/escrow' sandbox/oauth-fix && git merge FETCH_HEAD
integrate skipped: sandbox "fix-login" belongs to branch "fix-login", not "spike"; integrate by hand with: git fetch '/home/me/…/sandboxes/fix-login/escrow' sandbox/fix-login && git merge FETCH_HEAD
integrate skipped: sandbox "fix-login" has no branch "sandbox/fix-login"
```

`--commits-only` skips the working-state step; `--commits-only` and `--paths`
together are also a usage error (`--commits-only and --paths cannot be used
together`).

### Re-sign

`--re-sign` re-creates the sandbox's commits with your signature and moves
your branch to the signed tip. It is a third integrate mode: it conflicts with
`--force` and has no meaning under `--paths`.

The command performs the usual verified fetch, then builds the signed chain
with host Git against your repository only. The sandbox is never invoked for
the signing step. The signed chain preserves each commit's tree, author,
author date, and message; the committer and committer date are yours. Every
commit carries a valid signature from your configured key.

```text
Fetched sandbox fix-login (base de1dbfe) into its escrow /home/me/…/sandboxes/fix-login/escrow:
  sandbox/fix-login: new, 2 commits since the base
    b647084 Address edge case [author: Agent <agent@bot>] [committer: Agent <agent@bot>]
    243a0d7 Add oauth fix [author: Agent <agent@bot>] [committer: Agent <agent@bot>]
Re-signed 2 commits onto de1dbfe (author preserved; committer and signature yours)
Integrated into fix-login: reset to 92b3ecf with --re-sign (was de1dbfe)
undo with: git reset --hard de1dbfe
```

The unsigned originals stay in the escrow as the audit trail until the sandbox
is deleted.
Re-signs are not SHA-stable: re-running on unchanged input produces a new
signed tip. The first publish is a plain `git push origin fix-login`; after a
later re-sign round replaces published signed commits, publish with
`git push --force-with-lease origin fix-login`.

After a re-sign the sandbox's own history still holds the unsigned chain —
`changes pull` never writes into the sandbox. To keep working in the same
sandbox, hand the signed chain back: `my-workshop changes push` lands it
inside as `host/fix-login` (and moves the trusted base to the signed tip),
and the agent rebases onto it with `git rebase host/fix-login`. The rebase
drops each unsigned original as already upstream, because the signed commit
carries the identical change. The moved base makes the rebase mandatory: the
next `changes pull` refuses a sandbox branch that does not contain it.
Delaying the push is safe — the sandbox keeps working on the unsigned chain,
and the next `--re-sign` simply signs the same content again.

The guard admits only the recorded base or the recorded signed tip. Anything
else may hold your own commits and is refused:

```text
refusing to re-sign branch "fix-login": its tip 48fde31 is neither the sandbox's base nor the recorded signed tip, so moving it could discard your own commits; re-sign by hand:
  git checkout -B re-sign b647084
  git rebase -S --force-rebase --onto de1dbfe de1dbfe re-sign
  git checkout fix-login && git reset --hard re-sign
```

A chain containing merge commits is refused with the manual recipe including
`--rebase-merges`:

```text
refusing to re-sign: the chain de1dbfe..b647084 contains merge commits; re-sign by hand:
  git checkout -B re-sign b647084
  git rebase -S --force-rebase --rebase-merges --onto de1dbfe de1dbfe re-sign
  git checkout fix-login && git reset --hard re-sign
```

A branch already at the base reports `Integrated into fix-login: already up to
date` and nothing moves. A branch at the previous signed tip is reset to the
base under the same guard, and the recorded signed tip is cleared:

```text
Integrated into fix-login: reset to de1dbfe with --re-sign (was 92b3ecf)
undo with: git reset --hard 92b3ecf
```

The preflights fail before anything is fetched:

```text
re-signing needs a signing key: set user.signingkey (and commit.gpgsign if you want your own commits signed)
--re-sign needs the sandbox's branch checked out: HEAD is detached
--re-sign integrates into the sandbox's branch: sandbox "oauth-fix" is not tied to a branch; pull without --re-sign and integrate by hand
--re-sign integrates into the sandbox's branch: sandbox "fix-login" belongs to branch "fix-login", not "main"; run it from that branch or pull without --re-sign
```

Only the sandbox's **main branch** is re-signed. A stack is re-signed with the
manual recipe bottom-up: for each branch above the signed one, run
`git checkout -B re-sign <branch>`, `git rebase -S --force-rebase --onto
<signed tip> <signed tip> re-sign`, then `git checkout <branch> && git reset
--hard re-sign`. A merge-heavy chain is also manual. See
[ADR 0008](adr/0008-changes-pull-re-sign.md).

### Working-state step

When the integrate step actually integrated — fast-forwarded, reset with
`--force`, or reported already up to date — and `--commits-only` was not
given, `changes pull` brings the working state that its own fetch captured
and recorded in the sandbox's state directory, in order — not the escrow's
contents, so any edit you make in the escrow while reviewing never lands.
Under `--no-fetch` that record is the one the last `changes fetch` captured,
so the state that lands is the last fetch's:

1. **Staged edits**, applied with `git apply --index`, so they land staged
   (`git status --porcelain` shows `M `, not ` M`).
2. **Unstaged edits**, applied with plain `git apply`, so they land unstaged.
3. **Untracked files**, through the verified bundle transport, unchanged.

```text
Fetched sandbox fix-login (base de1dbfe) into its escrow /home/me/…/sandboxes/fix-login/escrow:
  sandbox/fix-login: new, 2 commits since the base
    92b3ecf Address edge case [author: Agent <agent@bot>] [committer: Agent <agent@bot>]
    243a0d7 Add oauth fix [author: Agent <agent@bot>] [committer: Agent <agent@bot>]
Integrated into fix-login: fast-forwarded to 92b3ecf (2 commits)
Working state from sandbox fix-login:
  fix.txt: applied (staged)
  notes.md: applied (unstaged)
  NOTES.md: new
undo with: git reset --hard de1dbfe
```

Every applied or written file is listed. A patch that is already applied (a
re-run) is reported as `already applied` and counts as satisfied. When the
sandbox has no working state at all, the step prints
`No working-tree state in sandbox fix-login.`

The `undo with:` line is the last line of a pull that moved the branch, after
the working-state report — and it is still printed when the working-state step
fails afterward.

**Enforcement.** Every non-empty patch is parsed by Git (`git apply
--summary` plus `git apply --numstat`) before anything is applied. An entry
that is a symbolic link, a submodule entry, a Workshop definition or additions
path, or any path the untracked rules refuse is rejected, as is a path Git
itself rejects (traversal, `.git`). Both patches are checked before either is
applied, so a refusal leaves the host tree and index untouched:

```text
working state from sandbox "fix-login" was not pulled:
  link: is a symbolic link
  notes/workshop.my.yaml: is a Workshop definition or additions file
Nothing was written to /home/me/src/app.
```

A patch whose context no longer matches (the user edited the same lines) is
rejected:

```text
working state from sandbox "fix-login" was not pulled:
  fix.txt: patch does not apply
Nothing was written to /home/me/src/app.
```

The untracked half then runs under its own all-or-nothing rules
([Transferring untracked and scoped files](#transferring-untracked-and-scoped-files));
its refusal can follow already-applied patches, and re-running with `--force`
converges because applied patches are recognized instead of re-rejected.

When the integrate step was skipped (detached `HEAD`, an untied or
cross-branch sandbox, or a missing main branch), the working-state step is
skipped too, with one line after the integrate note:

```text
working-tree state not pulled: your branch is not at the sandbox's tip
```

`--commits-only` skips the step silently: the output is exactly the fetch and
integrate report.

## Pushing host commits to a sandbox

`my-workshop changes push [NAME [REF...]]` sends host refs — local branches and
remote-tracking refs — into a sandbox as remote-tracking refs, so an agent
that is already working there can rebase or merge onto them with normal Git.
`NAME` defaults to the [resolved sandbox](#branches-and-sandboxes); the first
positional argument is
always the sandbox, so name it when naming refs. A local branch is written as
`main` or `refs/heads/main`, a remote-tracking ref as `origin/main` or
`refs/remotes/origin/main`; several refs can be pushed at once, and
duplicates are pushed once.

```console
$ my-workshop changes push
+ workshop list --project /home/me/.local/share/my-workshop/projects/app-5d41402abc4b/trees/app-fix-login --no-headers
Bundling origin/main for sandbox fix-login
Pushed to sandbox fix-login under refs/remotes/host/:
  host/origin/main: updated, now e625166 (was 1a2b3c4)
The base of sandbox fix-login moved from 1a2b3c4 to e625166. Every sandbox branch must contain it to be fetched; rebase or merge them onto host/origin/main inside the workshop.
```

Inside the workshop the pushed refs appear under `refs/remotes/host/`, for
example as the target of `git rebase host/origin/main` or `git merge
host/main`. The commit push changes nothing else in the sandbox — not `HEAD`,
local branches, index, or working tree — and nothing in your repository: the
bundle is created from your repository and streamed into the workshop, where
Git receives it, so no sandbox hook or configuration ever runs on the host.
The working-state step then moves the host's uncommitted work, below.

**The base ref.** `sandbox create` records the ref that `--from` named: a
local branch (`HEAD` while a branch is checked out, `main`, or
`refs/heads/main`) or a remote-tracking ref (`origin/main` or
`refs/remotes/origin/main`), stored without its prefix. Without `REF...`,
that ref is pushed. A sandbox created from a detached `HEAD`, a tag, a commit
ID, or an expression such as `HEAD~1` has no base ref; it can still receive
refs named explicitly, but its base never moves.

Each pushed ref is reported with its state relative to the previous
successful push of that ref to this sandbox:

| State | Meaning |
| --- | --- |
| `new, now SHORT` | First push of this ref to the sandbox. |
| `unchanged, at SHORT` | Same tip as the previous push. |
| `updated, now SHORT (was OLD)` | The previous pushed tip is an ancestor of the new tip. |
| `rewritten since the last push, now SHORT (was OLD)` | The host ref was rewritten since the previous push. |

**The base moves.** Pushing the base ref moves the sandbox's trusted base to
its tip whenever the tip differs from the current base — even when the host
ref was rewritten or reset to an older commit, because the host is trusted.
From then on `changes pull` requires every sandbox branch to contain the new
base, exactly as it required the original base. Branches that predate the
move must be rebased or merged onto `host/REF` before the next fetch, so
fetch before pushing when branches should not need a rebase. The base line is
printed only when the base actually moves: not when the base ref was not
pushed, and not when its tip already is the base.

**Stale local branches.** Before bundling, a pushed local branch that is
behind its configured upstream prints a warning and the push proceeds:

```text
warning: main is 3 commits behind origin/main; the sandbox will rebase onto stale history — push origin/main instead
```

`1 commit behind` is used in the singular. Branches without an upstream,
remote-tracking refs, and upstream queries that fail do not warn. The base
still moves, because the host is trusted.

Failures — in every case the recorded base and pushed refs stay as they were:

- No `REF` given and the sandbox has no base ref:
  `sandbox "NAME" has no base ref because it was not created from a branch or a remote-tracking ref; name the refs to push: my-workshop changes push NAME REF...`.
- A named ref does not exist in your repository:
  `no branch or remote-tracking ref named "REF" in REPO`. Nothing is sent.
- The sandbox's directory is gone, or its workshop is not `Ready`: the same
  messages as `changes pull`. my-workshop does not start the workshop.
- Git inside the workshop cannot receive the bundle, for example because the
  sandbox no longer has history that the bundle builds on, or a sandbox ref
  blocks `refs/remotes/host/REF`:
  `could not deliver branches to sandbox "NAME": …` with Git's sanitized
  error output. Refs inside the sandbox may have moved, depending on how far
  Git got; re-running the push after fixing the sandbox is safe.

Before the transfer, the sandbox's trusted Workshop definition is restored,
as `changes pull` does.

### Working-state step

After the commit push, a default `changes push` hands over the host's
uncommitted work, in order: **staged edits**, **unstaged edits**, and every
**untracked, non-ignored file**. Staging is preserved inside the sandbox. The
diffs are relative to the host branch tip, so they apply cleanly at hand-off
time; applicability is checked inside the workshop before applying, and a
mismatch refuses the whole working-state step — nothing is written in the
sandbox, and the untracked files are not attempted:

```text
working state was not pushed to sandbox "fix-login":
  fix.txt: patch does not apply
Nothing was written in the sandbox.
```

An unscoped, non-empty untracked selection warns before anything is sent:

```text
warning: pushing every untracked, non-ignored file to sandbox fix-login; keep secrets ignored, or select files with '--paths PATH...'
```

`--force` means overwrite-existing for the untracked half. Patches never
overwrite by force — a mismatch is always a refusal. A default push with no
staged edits, unstaged edits, or untracked files sends nothing beyond the
commits and prints nothing about working state. The commit push has already
happened when the working-state step refuses, because commits and working
state are separate syncable steps.

## Transferring untracked and scoped files

`my-workshop changes push [NAME] --paths [--force] [PATH...]` copies the
selected untracked, non-ignored files of your checkout into the sandbox, and
`my-workshop changes pull [NAME] --paths [--force] [PATH...]` copies the
sandbox's untracked files into your working tree. This is the file-only
spelling: it never fetches, integrates, pushes commits, or moves diffs. The
default `changes pull` / `changes push` runs this same untracked transfer as
the last part of its working-state step (see the sections above), selecting
every untracked, non-ignored file. Specs, change plans, and an agent's notes
can round-trip without throwaway commits:

```console
$ my-workshop changes push --paths epics/login
+ workshop list --project /home/me/.local/share/my-workshop/projects/app-5d41402abc4b/trees/app-fix-login --no-headers
Bundling 2 untracked files for sandbox fix-login
Pushed untracked files to sandbox fix-login:
  epics/login/PLAN.md: new
  epics/login/SPEC.md: new
```

```console
$ my-workshop changes pull --paths epics/login
+ workshop list --project /home/me/.local/share/my-workshop/projects/app-5d41402abc4b/trees/app-fix-login --no-headers
Bundling untracked files of sandbox fix-login inside its workshop
Fetched untracked files from sandbox fix-login into /home/me/src/app:
  epics/login/NOTES.md: new
  epics/login/PLAN.md: unchanged
  epics/login/SPEC.md: overwritten
```

- `NAME` defaults to the [resolved sandbox](#branches-and-sandboxes) and must
  come before `--paths`; every positional argument after `--paths` is a
  `PATH`. There is no `--untracked` spelling anymore: it fails with a pointer
  to the working-state default and `--paths`.
- `PATH` is relative to the top level of the repository, whatever the current
  directory is. It is matched literally: `*` and `?` are ordinary characters.
  A directory selects every untracked file below it, and `.` selects
  everything. Without `PATH`, every untracked, non-ignored file of the
  sending side is selected.
- Inside the sandbox, the files appear in `/project` at the same relative
  paths and stay untracked there. The sandbox's `HEAD`, branches, refs,
  index, and tracked files do not change, and neither do your repository's:
  no ref, `HEAD`, index entry, or object changes, and fetched files stay
  untracked. `changes pull --paths` does not fetch branches and does not
  change the recorded last fetch that `my-workshop info` shows.

Each transferred file is listed in Git's path order with one state:

| State | Meaning |
| --- | --- |
| `new` | The path did not exist on the receiving side and was written. |
| `unchanged` | A regular file with the same content and executable bit already existed. Nothing was written. |
| `overwritten` | A regular file with different content or executable bit existed and was replaced because of `--force`. |

Files are written with mode `0644`, or `0755` when the sender's file was
executable. Missing parent directories are created. Other permission bits,
timestamps, and ownership are not transferred.

**Refusals.** The selection is checked in full before anything is written.
When any selected file is refused, nothing is written on the receiving side,
and the command fails with every refused path:

```text
untracked files from sandbox "fix-login" were not fetched:
  link: is a symbolic link
  README.md: is tracked in /home/me/src/app
  notes/workshop.my.yaml: is a Workshop definition or additions file
  epics/login/SPEC.md: exists with different content
Nothing was written to /home/me/src/app.
Re-run with --force to overwrite files that exist with different content.
```

The last line appears only when at least one file `exists with different
content`. For push, the header is `untracked files were not pushed to sandbox
"NAME":` and the closing line is `Nothing was written in the sandbox.` A push
refused by host-side checks (symbolic links, non-regular files, unsafe paths,
definitions) contacts no workshop, and its closing line is
`Nothing was sent to the sandbox.`

Reasons, in the order they are checked:

| Reason | When |
| --- | --- |
| `is not a safe path` | A path component is empty, `.`, `..`, or `.git` in any letter case, or the path contains control characters. |
| `is a Workshop definition or additions file` | The path is `workshop.yaml` or `.workshop.lock` at the top level, anything under the top-level `.workshop/` directory, or any file named `workshop.my.yaml`. |
| `is a symbolic link` | The sender's entry is a symbolic link. |
| `is a submodule or nested repository` | The sender's entry is a Git submodule entry. |
| `is not a regular file` | Any other non-regular entry. |
| `is tracked in REPO` / `is tracked in the sandbox` | The receiving side tracks the path. `--force` does not change this. |
| `has a parent that is a symbolic link or not a directory` | On the host, a parent path of the file is a symbolic link or a file. |
| `exists and is not a regular file` | On the host, a directory, symbolic link, or other non-regular file is at the path. |
| `is blocked by a symbolic link or non-regular file in the sandbox` | The sandbox's equivalent of the two previous reasons. |
| `exists with different content` | A regular file with different content or executable bit exists and `--force` was not given. |

Untracked nested Git repositories on the sending side are skipped, as Git
itself skips them when adding files. They are not listed and do not cause a
refusal. Ignored files are never selected, even when named by `PATH`.

**Empty selections.** When nothing is selected, the command succeeds, changes
nothing, and prints `No untracked files to push to sandbox NAME.` or
`No untracked files to fetch from sandbox NAME.` A push with an empty
selection does not contact the workshop.

**Other failures** — in every case below, nothing is written on the receiving
side unless the message says otherwise:

- Invalid `PATH` (absolute, empty, or escaping the repository after
  normalization):
  `PATH "X" must be relative to the top level of the repository and stay inside it`.
  This error appears before any workshop is contacted.
- No active sandbox, an unknown `NAME`, a missing clone directory, or a
  workshop that is not `Ready`: the same messages as `changes pull` and
  `changes push` today. my-workshop does not start the workshop.
- The sandbox fails to bundle its files:
  `could not bundle untracked files in sandbox "NAME": …` with sanitized
  output.
- The sandbox sends data that is not a readable bundle with the expected
  content: `sandbox "NAME" sent untracked files that could not be read: …`.
- The sandbox's objects fail Git's strict object checks, for example a tree
  with a `..` or `.git` entry:
  `untracked files from sandbox "NAME" failed verification: …`.
- Git inside the workshop cannot receive pushed files:
  `could not deliver untracked files to sandbox "NAME": …`.
- The sandbox answers a push with output my-workshop does not understand:
  `sandbox "NAME" gave an unexpected answer while receiving untracked files; files in the sandbox may have changed`.
- Writing fails part-way on the host, for example because the disk is full:
  the files already listed were written, and the error names the file that
  failed.

All text that comes from the sandbox, including paths and error output, is
printed with control characters replaced, as `changes pull` does today. Before
every transfer, the sandbox's trusted Workshop definition is restored, as
`changes pull` and `changes push` already do.

Under the hood, the files cross the boundary as a Git bundle of a single
commit built in a scratch repository on each side; the host verifies
sandbox-provided bundles in a quarantine and writes only regular files
itself (see
[ADR 0004](adr/0004-untracked-files-as-single-commit-bundles.md)).

## Checking a sandbox's status

`my-workshop info [NAME]` reports how one sandbox is doing: whether its
workshop is running, what the agent is working on, whether work has not been
fetched yet, what the escrow holds with commit subjects and signature status,
which command to run next, whether the last fetch passed verification, and
whether the agent changed the sandbox's Workshop definition. `NAME` defaults
to the [resolved sandbox](#branches-and-sandboxes); `my-workshop info --all`
lists every sandbox instead (see [Info](#info)). The first argument `info` selects
this command, so a workshop YAML literally named `info` must be written as
`./info` for the deprecated bare command. `my-workshop status` and
`my-workshop sandbox status` are gone — a clean cutover, no alias — and fail
with `'my-workshop status' was replaced by 'my-workshop info'` and
`'my-workshop sandbox status' was replaced by 'my-workshop info'`.

```console
$ my-workshop info
Sandbox fix-login (active)
  Directory:    /home/me/.local/share/my-workshop/projects/app-5d41402abc4b/trees/app-fix-login
  Workshop:     Ready, hostname dev.app-fix-login.wp
  Definition:   matches the trusted copy
  Base:         1a2b3c4 (base branch fix-login)
  Last fetch:   2026-12-04 10:15 UTC, passed verification
  Escrow:       /home/me/.local/share/my-workshop/projects/app-5d41402abc4b/sandboxes/fix-login/escrow
  Fetched:
    sandbox/fix-login (e4f5a6b): 2 commits since the base, not integrated
      e4f5a6b Fix login redirect [author: Agent <agent@example.com>] [unsigned]
      5d6e7f8 Add parser test [author: Agent <agent@example.com>] [unsigned]
      unsigned: 'my-workshop changes pull --re-sign' signs these commits as they land
    spike (0a1b2c3): 1 commit since the base, not integrated
      0a1b2c3 Try a different parser [signed: Test User <test@example.com>]
    old-idea (2b3c4d5): 1 commit since the base, integrated, no longer in the sandbox
      2b3c4d5 Old approach [unsigned]
  HEAD:         sandbox/fix-login at f00ba12
  Working tree: clean (host and sandbox)
  Branches:
    sandbox/fix-login  f00ba12  1 commit since the last fetch
    spike              0a1b2c3  nothing to fetch
  Next:
    my-workshop changes fetch  (the sandbox has commits that are not in the escrow)
    my-workshop changes exec git log -p @{upstream}..  (review the fetched commits)
    my-workshop changes pull --no-fetch  (integrate the fetched commits into fix-login)
    git fetch '/home/me/.local/share/my-workshop/projects/app-5d41402abc4b/sandboxes/fix-login/escrow' spike:spike  (bring in branch spike)
```

Line by line:

| Line | Values |
| --- | --- |
| `Directory:` | The clone directory. When it is gone: `PATH (missing; remove the sandbox with 'my-workshop sandbox delete NAME')`. |
| `Workshop:` | `Ready, hostname HOST`; `Ready` when Workshop reports no hostname; any other Workshop status verbatim (`Stopped`, `Off`, …); `Missing` when the directory is gone; `Unknown (ERROR)` when Workshop cannot report a status. |
| `Definition:` | `matches the trusted copy`, or `changed in the sandbox (REASON); restored from the trusted copy`. Omitted when the directory is gone. |
| `Base:` | The trusted base commit with `(base branch REF)`, `(base ref REF)` for a remote-tracking base ref, or `(no base ref)`. When the host's base-ref branch has moved past the sandbox base it adds `, N commit(s) ahead`. |
| `Signed tip:` | The signed tip recorded by `changes pull --re-sign`, when one exists. |
| `Last fetch:` | `never`; `DATE UTC, passed verification`; or `DATE UTC, failed:` followed by the recorded error, indented. |
| `Escrow:` | The escrow repository's path. Before the first fetch: `none yet; 'my-workshop changes fetch' creates it`. |
| `Fetched:` | `none`, `unavailable: ERROR`, or one line per escrow branch: `NAME (SHORT): N commits since the base`, then `, integrated` or `, not integrated` when it has commits, and `, no longer in the sandbox` when the workshop is `Ready` and the branch no longer exists there. Up to 20 commit lines follow each branch, newest first, as `SHORT SUBJECT FLAGS`, then `… and N more` when there are more. When the main branch is not integrated and any listed commit is unsigned, an `unsigned: …` line follows its commits. |
| `HEAD:` | `BRANCH at SHORT`, `detached at SHORT`, or `BRANCH (no commits yet)`. |
| `Working tree:` | `clean (host and sandbox)`, or a three-category comparison of files dirty on the host, in the sandbox, or on both sides. Each category lists up to 20 `git status --porcelain` lines. When the same path is dirty on both sides, the category includes an age indicator: `host newer`, `sandbox newer`, or `age unknown` when the workshop is not Ready or the mtime lookup fails. |
| `Branches:` | `none`, or one row per local sandbox branch: name, short tip, and state. When the sandbox's host branch is ahead of the sandbox base, an additional `REF (host)` row shows the host tip and how many commits ahead it is. |
| `Next:` | The commands for the next step, in order: `my-workshop changes fetch` when the sandbox has commits that are not in the escrow; the `my-workshop changes exec` review command and `my-workshop changes pull --no-fetch` (or a by-hand fetch and merge when the sandbox is not tied to a branch) while the escrow's main branch is not integrated; and a `git fetch` per other unintegrated escrow branch. Omitted when there is nothing to do. |

The `Fetched:` block lists `sandbox/NAME` first, then the other escrow
branches by name. "Since the base" means since the commit the escrow was
fetched against; "integrated" uses the same rule as
[deleting a sandbox](#deleting-a-sandbox), so a branch the agent deleted
after a fetch still counts. Each commit line is `SHORT SUBJECT FLAGS`, newest
first, at most 20 per branch, followed by `… and N more` when the branch has
more. `[merge]`, `[author: NAME <EMAIL>]`, and `[committer: NAME <EMAIL>]`
mean the same as in the fetch report (see
[the verified fetch step](#the-verified-fetch-step)); a signature flag is
always present:

| Flag | Meaning (Git's `%G?`) |
| --- | --- |
| `[signed: SIGNER]` | Good signature from a trusted key (`G`). |
| `[signed, unknown validity: SIGNER]` | Good signature, key not trusted (`U`). |
| `[signed, signature expired: SIGNER]` | `X`. |
| `[signed, key expired: SIGNER]` | `Y`. |
| `[signed, key revoked: SIGNER]` | `R`. |
| `[bad signature]` | `B`. |
| `[signature not checked: key or tool missing]` | `E`. |
| `[unsigned]` | `N`. |

`: SIGNER` is left out when Git reports no signer. Signature status is
checked by Git on the host with your repository's configuration (including
repository-local `gpg.*` settings) and your keyring, against the verified
objects in the escrow. When the escrow's main branch is not integrated and
any listed commit is unsigned, the block ends with
`unsigned: 'my-workshop changes pull --re-sign' signs these commits as they land`.
Control characters in commit subjects, identities, signers, and branch names
are replaced, as in the fetch report.

The `Next:` block is printed last and lists, in order, the commands for the
next step: `my-workshop changes fetch` when a branch that contains the base
has commits since the last fetch; `my-workshop changes exec git log -p
@{upstream}..` and
`my-workshop changes pull --no-fetch` while the escrow's main branch is not
integrated
(a by-hand `git fetch` and merge when the sandbox is not tied to a branch);
and a `git fetch` for every other escrow branch that is not integrated.

Branch states:

- `nothing to fetch`: every commit on the branch is already in the base, a
  previously fetched tip, or a previously pushed tip. When the host is ahead
  of the sandbox base, the primary sandbox branch appends
  `— merge host/REF to pick up N host commit(s)`.
- `1 commit since the last fetch` / `N commits since the last fetch`:
  commits that the next `changes fetch` or `changes pull` would bring in,
  once the escrow exists.
- `1 commit not fetched` / `N commits not fetched`: the same, before the
  first fetch.
- `does not contain the base SHORT; the next fetch will reject it`: the
  branch's history was rewritten or the base was dropped. When the base was
  last moved by a push of the base ref, the line ends with
  `(rebase or merge it onto host/REF)`.

A `REF (host)` row appears when the host's base-ref branch has advanced
past the sandbox base: `main (host)  5ea013e  1 commit ahead`. It is not
a sandbox branch — it is the state of the host repository — and is included
so the ahead count is visible without scanning the Base line.

The `HEAD`, working-tree, and branch details come from Git running inside
the workshop, and they are advisory: a sandbox could report anything.
`changes pull` remains the authoritative check — it verifies the transferred
objects and the base rule before any ref moves. The `Escrow:` and `Fetched:`
lines are different: they are read on the host from the verified objects the
fetch landed in the escrow, and they are not advisory.

When the workshop is not `Ready`, the report keeps every line that needs no
running workshop (directory, workshop state, definition, base, last fetch,
escrow, fetched commits, and next steps) and replaces the Git lines with one
line:

```text
  Git:          not available while the workshop is Stopped; start it with 'workshop start --project PATH'
```

For any other state the hint is omitted
(`not available while the workshop is Off`). When Workshop cannot report a
status, the line is `not available because Workshop could not report a status`.
Info never starts, stops, or launches a workshop, and never runs Git with
the sandbox clone as the repository. (Only the porcelain `launch` and `shell`
manage the lifecycle; `info` reports.)

When the workshop is `Ready` but the Git details cannot be gathered or are
not understood (Git missing inside the workshop, unexpected output), the Git
lines are replaced with `  Git:          unavailable: ERROR`.

A missing clone directory is reported without a Definition line:

```text
Sandbox fix-login (active)
  Directory:    /home/me/…/app-fix-login (missing; remove the sandbox with 'my-workshop sandbox delete fix-login')
  Workshop:     Missing
  Base:         1a2b3c4 (base branch main)
  Last fetch:   2026-12-04 10:15 UTC, passed verification
  Escrow:       /home/me/…/sandboxes/fix-login/escrow
  Fetched:
    sandbox/fix-login (e4f5a6b): 1 commit since the base, not integrated
      e4f5a6b Fix login redirect [author: Agent <agent@example.com>] [unsigned]
      unsigned: 'my-workshop changes pull --re-sign' signs these commits as they land
  Next:
    my-workshop changes exec git log -p @{upstream}..  (review the fetched commits)
    my-workshop changes pull --no-fetch  (integrate the fetched commits into fix-login)
```

Info exits 0 whenever it prints a report, including reports of a stopped,
missing, or tampered sandbox (and the no-sandbox-on-a-branch report above). It
fails with a message and a nonzero exit for:

- usage errors (more than one `NAME`, or `--all` with a `NAME`):
  `usage: my-workshop info [NAME|--all]`;
- no `NAME` and nothing resolvable — except on a branch, which prints the
  report above — and an unknown `NAME`: the same messages as `changes pull`;
- running outside a Git repository or inside a sandbox clone: the same
  messages as every sandbox command;
- a changed definition that cannot be restored:
  `the definition of sandbox "NAME" was changed in the sandbox (REASON) and could not be restored: ERROR`.

Like `changes pull`, info restores a definition that differs from the trusted
copy before any Workshop command runs, and reports that it did.

## What is cloned

`create` — and `launch`, on its create path — clones the committed content at
`--from` (for `launch`, the branch tip unless `--from` overrides it):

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
  `changes pull`, `changes push`, `status`, and `sandbox delete` use it to restore
  the definition before any Workshop command runs against the sandbox; see
  [Safety rules](#safety-rules).

## Where the data lives

Everything lives under `$XDG_DATA_HOME/my-workshop`, defaulting to
`~/.local/share/my-workshop` when `XDG_DATA_HOME` is unset, empty, or not an
absolute path. Each host repository gets its own project directory:

```text
<data>/my-workshop/
  projects/<repo>-<hash12>/      one per host repository
    project.json                 which sandbox is active
    sandboxes/<name>/state.json  name, branch, base commit and base ref, definition, created, fetched and pushed tips, signed tip, integrated tip, fingerprint, last fetch result
    sandboxes/<name>/definition.yaml   trusted copy of the generated definition
    sandboxes/<name>/escrow/     the sandbox's escrow repository (created by the first fetch)
    sandboxes/<name>/working/    staged.patch, unstaged.patch, untracked.bundle: the working state the last fetch captured
    tmp/                         scratch space for transfers, removed after each
    trees/<repo>-<name>/         the clone == Workshop project directory
```

The registry and trusted copies sit outside every clone, so an agent cannot
alter them. The clones are the only directories mounted into workshops.
`state.json` records the tip of every branch of the last successful fetch
(`fetched`) and of every host ref of the last successful push (`pushed`),
outside the clone so the agent cannot alter it; branches that no longer exist
in the sandbox keep their earlier record. Its `pushed` keys are the host refs
as given (`main`, `origin/main`). It also records the signed tip (`signed_tip`)
and the sandbox tip that `--re-sign` re-created it from (`signed_from`); the
delete check counts commits up to `signed_from` as integrated, because their
signed copies are. It also records the tip that the last integrate moved your
branch to (`integrated_tip`), which the `--force` guard accepts so a separate
`changes fetch` cannot make it refuse a tip my-workshop put on the branch
itself. It also records the sandbox's fingerprint (`fingerprint`) — a hash
of its branch tips, checked-out branch, staged and unstaged edits, and
untracked files, read inside the workshop by the last successful fetch —
which `changes exec` compares with a fresh reading to refuse a review of an
out-of-date escrow. The base ref (`base_ref`) that `sandbox create --from`
named is recorded too, which the default push targets; a state
file written by an older version with `base_branch` loads as a branch base
ref and is saved back with `base_ref`. `last_fetch` records when the last
fetch got as far as transferring
the sandbox's branches and whether it passed verification or failed, with its
error; `my-workshop info` reports it.

`sandboxes/<name>/escrow/` is the sandbox's escrow: a normal Git repository
that the first fetch creates from your repository with `git clone --local`, so
its objects are hardlinked to yours where the filesystem allows and copied
once where it does not (a different filesystem). It holds the sandbox's
fetched branches — each a local branch of the same name, with `sandbox/NAME`
checked out at its tip and `@{upstream}` at the sandbox's trusted base — plus
branches that disappeared from the sandbox. Its configuration disables hooks
and the filesystem monitor and enables object checks on fetch; my-workshop
writes it and never mounts it into a workshop. It is deleted with the sandbox.

`sandboxes/<name>/working/` is the record of the working state the last fetch
captured — the raw `staged.patch`, `unstaged.patch`, and `untracked.bundle`
files, replaced by every fetch and deleted with the sandbox. It lives outside
the escrow and the clone, so the pull's working-state step applies what was
captured, whatever the escrow's contents.

## Safety rules

The trust model is: your checkout and the data directory are trusted; a
sandbox is **untrusted after its first launch**, because its contents are
under the agent's control.

- **Do not run host `git`, IDEs, or Git-aware tools in a clone directory.**
  A clone's Git config and hooks execute on the host; a tampered sandbox
  could run commands there. Git commands that inspect a sandbox run inside
  its workshop.
- **The escrow is safe for host Git; its files are still agent-authored.**
  The escrow is my-workshop's own repository, not the sandbox clone:
  my-workshop writes its `.git`, and its configuration disables hooks and the
  filesystem monitor, so your global hooks never run in it. Its files are
  still whatever the sandbox produced, though, so filters configured in your
  global Git configuration — Git LFS's smudge filter selected by an in-tree
  `.gitattributes`, for example — run when the escrow checks them out, just as
  they would after you integrated the commits.
- **`changes exec` runs on the host.** It runs your command with your
  rights, in the escrow, whose files the agent wrote — review them before
  running anything that executes. `PATH` lookups never resolve to the
  escrow itself.
- **Fetched commits are agent-authored.** `changes pull` verifies object
  integrity and that every branch still contains the base; it does not judge
  intent. Review the flagged commits before merging, building, or running
  them on the host. Fetching never runs anything from the sandbox on the
  host.
- **Fetched patches and untracked files are agent-authored too.**
  `changes pull` verifies each patch's parse and applies the path rules, and
  verifies the untracked bundle, but the content is whatever the sandbox sent.
  Files that tools run automatically — `.envrc`, editor task files, build
  scripts — need review before you let anything execute them.
- **Re-signing is a deliberate endorsement.** `changes pull --re-sign` moves
  your branch only when its tip is the sandbox's recorded base or its
  recorded signed tip; the signed chain is built with your key on the host.
  The sandbox never holds credentials. See [ADR 0008](adr/0008-changes-pull-re-sign.md).
- **A default `changes push` sends every untracked, non-ignored host file**
  (a default pull does the same in the other direction); both warn before an
  unscoped, non-empty push selection. Name the `PATH`s you mean to send with
  `--paths`, and keep secrets such as `.env` out of the selection by ignoring
  them (`git ls-files --others --exclude-standard` lists exactly what would be
  sent).
- **Do not run `workshop launch` or `workshop refresh` in a clone after
  editing its definition** unless you have reviewed the file: you would be
  launching agent-authored configuration on the host. `my-workshop info`
  reports a definition changed in the sandbox and restores the trusted copy;
  `launch`, `shell`, `changes pull`, `changes push`, and `sandbox delete` restore it
  silently. Run `info` first to see whether the definition was changed.
- **Sandboxes are not backups.** `delete --force` removes the workshop and
  the clone permanently, including commits that were never copied out.

## Deleting a sandbox

`my-workshop remove [NAME] [--force]` is the porcelain spelling: it resolves
the sandbox (the current branch's sandbox, then the active one) and deletes it
with the semantics below. `my-workshop sandbox delete NAME` is the plumbing
spelling and takes the name explicitly.

`my-workshop sandbox delete NAME` (without `--force`) checks the sandbox and
deletes it when nothing would be lost. It reads the branches the sandbox has
now, from inside its workshop, and the branches in its escrow, on the host, so
a fetched branch the agent later deleted still counts. A branch tip counts as
**integrated** when any of these holds:

- your repository has the commit and it is reachable from any of your refs —
  branches, remote-tracking refs, tags, and refs earlier versions fetched
  under `refs/remotes/sandbox/` all count;
- your repository has the commit and it is an ancestor of (or equal to) the
  sandbox's base or a tip recorded by a `changes push` (it is your own work);
- it is an ancestor of (or equal to) the sandbox tip the last
  `changes pull --re-sign` re-signed (the signed copies are integrated; the
  originals stay in the escrow).

The check also requires that `git status --porcelain` inside the workshop
prints nothing. That means no uncommitted changes and no untracked,
non-ignored files — including files that were transferred there with a
working-state `changes push`, `changes pull`, or a `--paths` transfer.

A fresh sandbox that nobody changed can therefore be deleted without
`--force`. The check needs a running workshop: when it is not `Ready`, delete
refuses with
`cannot check sandbox "NAME" for work that is not integrated because its workshop is STATUS; start it with 'workshop start --project PATH', or re-run with --force to delete it anyway.`
and never starts it.

Otherwise it refuses and changes nothing:

```text
Sandbox "fix-login" has work that is not integrated into /home/me/src/app:
  branch sandbox/fix-login (e4f5a6b) has commits that are not integrated
  branch spike (0a1b2c3) has commits that are not integrated
  the working tree has uncommitted changes or untracked files
Integrate the sandbox's branch with 'my-workshop changes pull fix-login', bring in another branch with: git fetch '/home/me/…/sandboxes/fix-login/escrow' BRANCH:BRANCH, or re-run with --force to delete it anyway.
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
deletion refuses while an escrow branch is not integrated, and succeeds
otherwise (there is no working tree to check). The escrow is deleted with the
sandbox. Refs under `refs/remotes/sandbox/` in your repository, written by
versions that predate the escrow, are neither read nor written for
integration, and they count as integrated for delete; delete them with
`git update-ref -d` when you no longer need them.

## Recovery

- **`info` reports `Definition: changed in the sandbox …`**: the trusted
  copy is back in place. Treat the agent as having tried to change its
  environment: review what it did inside the workshop, and do not run
  `workshop launch`/`refresh` on a definition you have not reviewed.
- **Setup failed after the clone was made** (launch, copy, or connect
  error): the sandbox stays registered and active. Inspect it with
  `workshop info --project PATH`, fix the cause, and remove it with
  `my-workshop sandbox delete NAME --force`.
- **`branch "main" has no commits yet`**: the sandbox is cloned at a commit,
  so the repository needs at least one. Make a first commit — an empty one
  works: `git commit --allow-empty` — and launch again. Nothing was created.
- **`changes pull` rejected: a branch does not contain the base**: inspect the
  sandbox's history from inside its workshop
  (`workshop exec --project PATH -- git -C /project log --oneline --graph --all`),
  fix the branch there or delete it, then fetch again. Nothing in your
  repository was changed.
- **`changes pull` rejected: verification failed** (`objects from sandbox …
  failed verification`): the sandbox produced Git objects that fail `fsck`.
  Treat the sandbox as compromised; the objects were not stored.
- **A working-state or untracked transfer refused files**: the refusal lists
  every refused path and wrote nothing. Remove or rename the conflict, re-run
  with `--force` to overwrite files that exist with different content (the
  untracked half), or name `PATH`s that leave the refused files out. Patches
  never overwrite by force — a mismatch always refuses.
- **A fetch of untracked files rejected: verification failed**
  (`untracked files from sandbox … failed verification`): the sandbox sent
  Git objects that fail `fsck`. Treat the sandbox as compromised; nothing
  was written.
- **`changes pull --re-sign` refused**: without a signing key the command
  fails before the fetch. Set `user.signingkey` in your Git configuration.
  The applicability refusals (detached HEAD, untied sandbox, wrong branch)
  also fail before the fetch. After the fetch, the merge and guard refusals
  leave the branch untouched and print the manual recipe. See
  [ADR 0008](adr/0008-changes-pull-re-sign.md).
- **`could not deliver untracked files to sandbox …`**: Git inside the
  workshop could not receive the files; fix the cause inside the workshop,
  then re-run. With a very large selection the argument list itself can
  overflow — narrow the `PATH`s instead.
- **`working state was not pushed to sandbox …`**: the patches did not apply
  at hand-off time (the agent has since edited or committed over those files);
  commit, stash, or resolve the sandbox's state, then re-run. Nothing was
  written in the sandbox for the working state.
- **`changes push` could not deliver branches** (`could not deliver branches to
  sandbox …`): a ref inside the sandbox blocks `refs/remotes/host/REF`, or
  the sandbox no longer has the history the bundle builds on. Fix the
  blocking ref or the missing history inside the workshop, then re-run the
  push.
- **`changes pull` rejected after a push** (the rejection names `host/REF`):
  the sandbox's branches do not include the latest push of the base ref.
  Rebase or merge them onto `host/REF` inside the workshop, or delete the
  branch, then fetch again.
- **`changes pull` rejected: a ref update conflict**: a kept escrow branch
  blocks the update. Delete it with `git -C <escrow> branch -D BRANCH` and
  fetch again.
- **`changes pull` says the workshop is not `Ready`**: start it with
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

- my-workshop fetches commits out of a sandbox into its escrow repository and
  pushes host refs into the sandbox, and moves staged edits, unstaged
  edits, and untracked files in either direction with `changes pull` /
  `changes push` (or untracked files only with `--paths`). Only host branches
  and remote-tracking refs are pushed, and `refs/remotes/host/` is never
  pruned; tags and detached commits are not fetched. Working-state and
  untracked transfers carry regular files only: not ignored files, empty
  directories, symbolic links, nested repositories, submodule contents, file
  ownership, timestamps, or permission bits other than the executable bit.
  They neither delete files the sender no longer has nor sync directories,
  `--paths` never mixes with commits or diffs, `PATH` is always relative to
  the repository top level with no glob patterns, and there is no size limit
  or confirmation prompt for large or sensitive selections.
- One workshop per sandbox; no sharing.
- Projects whose clone defines more than one workshop are rejected.
- Sandboxes are tied to the repository's absolute path; moving the
  repository orphans them.
- Uncommitted or untracked host files are not copied into a sandbox, and
  submodules and Git LFS objects get no special handling.
- `launch` re-enters an existing sandbox (start if `Stopped`, re-run
  provisioning) and `shell` starts a `Stopped` one, but neither restarts a
  running workshop nor refreshes it. For that, use the Workshop CLI directly,
  for example `workshop start --project PATH` or `workshop refresh --project
  PATH`. A poisoned environment is reset with `remove --force` + `launch`, two
  explicit steps.
