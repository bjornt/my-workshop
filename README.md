# my-workshop

Add your own tools to a [Workshop](https://ubuntu.com/workshop) development
environment, keep the configuration local, and launch it in one command — in
an isolated sandbox, or in place.

`my-workshop` complements a project's Workshop setup with the SDKs, configuration
copies, and connections you choose. It can also create a Workshop YAML for a
project that does not have one. The primary use case is running your preferred
AI coding harness inside Workshop.

## What it does

**Sandboxes (the primary flow).** `my-workshop sandbox create` clones the
current repository into an isolated sandbox, gives the clone its own
Workshop environment, and launches and provisions that workshop. Coding
agents work in the clone without seeing your checkout's `.git` directory,
and your checkout — including its Workshop YAML and additions file — is
never modified. `my-workshop git push` sends new host commits on the base
branch into the sandbox as remote-tracking refs, and `my-workshop git fetch`
later brings the sandbox's commits back into your repository under a
verified remote-tracking namespace, so nothing lands before Git's object
checks and the sandbox's history check pass. Untracked files such as specs
and an agent's notes move in either direction with
`my-workshop git push/fetch --untracked`. See [sandboxes](docs/sandboxes.md).

**Bare in-place run (deprecated).** Running `my-workshop` without a command
still works in place and warns about its deprecation:

1. Finds the Workshop YAML: an explicit path, `./workshop.yaml`, or a single
   YAML file under `.workshop/`. If none exists, it creates `workshop.yaml`.
2. Loads `workshop.my.yaml` beside that YAML, falling back to
   `~/.config/my-workshop/my.yaml`. The files are not combined.
3. Adds missing SDKs, plugs, and slots without replacing existing named entries.
   Editing is line-oriented, not a general YAML merge.
4. Attempts to hide the Workshop YAML and the selected additions file from Git:
   `skip-worktree` for tracked files, local excludes for untracked files.
5. Runs `workshop launch`, copies configured directories into SDK mounts,
   connects configured plugs and slots, and prints connection instructions.

Without an additions file, either flow still creates or keeps the Workshop
YAML (in place, or in the sandbox's clone), attempts to hide it, and launches
Workshop; it just adds no SDKs and performs no copies or connections.

## Requirements

- [Workshop](https://ubuntu.com/workshop), installed and configured with its
  prerequisites, on `PATH`. See the
  [upstream setup guide](https://ubuntu.com/workshop/docs/tutorial/part-1-get-started/).
- [Go](https://go.dev/) 1.23 or later to build or install `my-workshop`.
  The binary does not need Go at runtime.
- `git` 2.31 or later on the host: required for sandboxes (`git fetch` uses
  `rev-parse --path-format` and `fetch --no-write-fetch-head`, which need
  2.31), and used for local Git hiding by the bare command. Without Git,
  launch can still proceed, but files are not hidden.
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
my-workshop sandbox create
workshop shell --project ~/.local/share/my-workshop/projects/<repo>-<hash>/trees/<repo>-sandbox-1
my-workshop status                              # check the sandbox: workshop, unfetched work, definition
my-workshop git push                            # send new host commits on the base branch to the sandbox
my-workshop git push --untracked docs/specs     # copy untracked specs into the sandbox
my-workshop git fetch                           # bring the sandbox's commits back, verified
my-workshop git fetch --untracked               # bring the agent's untracked notes back, verified
git merge sandbox/sandbox-1/sandbox/sandbox-1   # integrate them with normal Git
```

The `sandbox create` output prints the exact `workshop shell --project …`
command to use, and `git fetch` reports what it fetched under
`refs/remotes/sandbox/NAME/`.

To add personal tools, create `workshop.my.yaml` beside the resolved Workshop
YAML, or use `~/.config/my-workshop/my.yaml` for your cross-project configuration.
Start with the [configuration reference](docs/configuration.md) and adapt the
[example additions file](workshop.my.yaml.example). Check SDK availability,
source directories, and host-service access before using its copy/connect steps.

```sh
my-workshop sandbox create --base ubuntu@24.04  # base for a generated definition only
my-workshop sandbox --help
my-workshop --help                              # deprecated bare command
```

See [usage and recovery](docs/usage.md) for the bare command's path selection,
CLI options, launch behavior, and troubleshooting, and
[sandboxes](docs/sandboxes.md) for the sandbox lifecycle and recovery. An
explicit YAML path selects the file this wrapper edits; it is not forwarded to
Workshop and does not change the working directory.

## Important limits

- **The bare command is deprecated.** It still works in place, but new setups
  should use `my-workshop sandbox create`.
- **Sandboxes do not copy uncommitted work.** A sandbox clones committed
  content at `--from`; uncommitted and untracked files in your checkout stay
  behind, except for the files you transfer explicitly with
  `my-workshop git push --untracked [PATH...]`. Sandboxes are also not
  backups: `sandbox delete` refuses while commits are unfetched or the
  working tree is dirty, and a `--force` deletion is permanent.
- Git hiding is best effort, not a guarantee against commits. It does not
  unstage changes or provide a backup.
- **`my-workshop --revert` can discard local edits.** For a tracked Workshop YAML
  or selected additions file, it clears `skip-worktree` and checks out the file
  from Git's index. Untracked files are kept and their local exclude entries
  removed. It does not undo copies or connections. Read
  [revert behavior](docs/usage.md#reverting-local-hiding) before using it.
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
