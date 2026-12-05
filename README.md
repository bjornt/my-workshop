# my-workshop

Add your own tools to a [Workshop](https://ubuntu.com/workshop) development
environment, keep the configuration local, and launch it in one command — in
an isolated sandbox.

`my-workshop` complements a project's Workshop setup with the SDKs, configuration
copies, and connections you choose. It can also create a Workshop YAML for a
project that does not have one. The primary use case is running your preferred
AI coding harness inside Workshop.

## What it does

**Sandboxes (the primary flow).** On a branch, `my-workshop launch` clones the
repository into an isolated sandbox named after that branch, gives the clone
its own Workshop environment, and launches and provisions that workshop;
`my-workshop shell` enters it and `my-workshop info` reports on it. Coding
agents work in the clone without seeing your checkout's `.git` directory,
and your checkout — including its Workshop YAML and additions file — is
never modified. `my-workshop changes push` sends new host commits on the base
ref into the sandbox as remote-tracking refs, and `my-workshop changes fetch`
later brings the sandbox's commits into a verified escrow — a separate
repository outside your checkout — from which `my-workshop changes pull`
fast-forwards the branch you are on, so nothing lands in your repository before
Git's object checks and the sandbox's history check pass. A
default `changes pull`/`changes push` also moves the working-tree state —
staged edits, unstaged edits, and untracked files such as specs and an agent's
notes — in either direction, so nothing uncommitted needs a throwaway commit.
See [sandboxes](docs/sandboxes.md).

Without an additions file, launch still creates or keeps the Workshop YAML in
the sandbox's clone, hides it there, and launches Workshop; it just adds no
SDKs and performs no copies or connections.

## Requirements

- [Workshop](https://ubuntu.com/workshop), installed and configured with its
  prerequisites, on `PATH`. See the
  [upstream setup guide](https://ubuntu.com/workshop/docs/tutorial/part-1-get-started/).
- [Go](https://go.dev/) 1.23 or later to build or install `my-workshop`.
  The binary does not need Go at runtime.
- `git` 2.31 or later on the host: required for sandboxes (`launch` clones
  the repository, and `changes pull` uses `rev-parse --path-format` and
  `fetch --no-write-fetch-head`, which need 2.31). Hiding the definition
  inside the sandbox's clone uses Git too.
- `tar` on the host and inside the Workshop environment if you configure
  directory copies.

## Install

Install into your Go binary directory, and ensure that directory is on `PATH`:

```sh
go install github.com/bjornt/my-workshop/cmd/my-workshop@latest
```

Or build from this checkout:

```sh
go build -o my-workshop ./cmd/my-workshop
./my-workshop --help
```

Place the resulting binary on `PATH` to use it from other projects.

## Quick start

From the project directory where you would normally run `workshop launch`:

```sh
my-workshop launch                              # create or re-enter the current branch's sandbox
my-workshop shell                               # enter it
my-workshop info                                # check it: workshop, fetched commits and signatures, next steps
my-workshop changes push                        # send host commits and working state to the sandbox
my-workshop changes push --paths docs/specs     # copy only those untracked specs into the sandbox
my-workshop changes fetch                       # fetch commits and working state into the escrow and print its path, for review
my-workshop changes exec git log -p @{upstream}..   # review the escrow with any tool, on this host
my-workshop changes pull --no-fetch             # integrate exactly what you reviewed, without contacting the sandbox
my-workshop changes pull                        # bring the sandbox's commits and working state back, verified, and fast-forward this branch
my-workshop changes pull --re-sign              # re-create the agent's commits under your signature as they land
my-workshop changes pull --paths                # bring only the agent's untracked notes back, verified
git push origin fix-login                       # publish the integrated commits
my-workshop remove                              # delete the branch's sandbox when done
```

The `launch` output prints the ready lines and, when the workshop has one, the
`ssh workshop@…` hint; `changes pull` reports what it fetched into the
sandbox's escrow and integrates the sandbox's main branch into yours, while
`changes fetch` stops after the fetch and prints the escrow's path, and
`changes exec` runs a review tool in that escrow, on this host. The
commands derive the sandbox from the branch
you are on (`fix-login` → `fix-login`, `feature/oauth_fix` →
`feature-oauth-fix`); `--name NAME` unties a sandbox from the branch.

To add personal tools, create `workshop.my.yaml` beside the resolved Workshop
YAML, or use `~/.config/my-workshop/my.yaml` for your cross-project configuration.
Start with the [configuration reference](docs/configuration.md) and adapt the
[example additions file](workshop.my.yaml.example). Check SDK availability,
source directories, and host-service access before using its copy/connect steps.

```sh
my-workshop launch --base ubuntu@24.04  # base for a generated definition only
my-workshop sandbox --help              # the explicit-name plumbing
my-workshop --help                      # all commands
```

See [usage and recovery](docs/usage.md) for the runtime behavior the commands
share — provisioning, copies, connections, and failure recovery — and
[sandboxes](docs/sandboxes.md) for the sandbox lifecycle and recovery.

## Important limits

- **Sandboxes do not start with uncommitted work.** A sandbox clones committed
  content at `--from`; uncommitted and untracked files in your checkout stay
  behind until you transfer them with `my-workshop changes push` (the whole
  working state) or `my-workshop changes push --paths [PATH...]` (named
  untracked files only). Sandboxes are also not backups: `sandbox delete`
  refuses while commits are not integrated or the working tree is dirty, and a
  `--force` deletion is permanent.
- Git hiding inside a sandbox clone is best effort, not a guarantee against
  commits. It does not unstage changes or provide a backup.
- Configured copies and connections run on every invocation, not just initial
  setup. Copies can overwrite destination files.
- The selected additions file is trusted: its copy and connection steps execute
  without a separate approval prompt. Review project-local additions before
  running the tool. Isolation depends on Workshop and the resources you expose.

## Documentation and development

- [Documentation index](docs/README.md): current user and contributor guides.
- [Vision](docs/VISION.md): product direction, principles, and boundaries;
  not a promise that every desired capability is implemented.
- [Development guide](docs/development.md): architecture, testing, and the
  feature-definition workflow in `.agents/skills/`.

```sh
make build  # build ./my-workshop
make check  # format, vet, and test
```
