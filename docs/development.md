# Development guide

[Documentation index](README.md) · [User behavior](usage.md) ·
[Configuration reference](configuration.md)

## Build and verify

The module is `github.com/bjornt/my-workshop`, targets Go 1.23, and has no
third-party Go dependencies. Use the standard library unless a new dependency
has a strong justification.

From the repository root:

```sh
make build              # go build -o my-workshop ./cmd/my-workshop
make test               # go test ./...
make fmt                # gofmt -w .
make vet                # go vet ./...
make check              # format, vet, and test
```

`make check` rewrites Go formatting; it does not include a build. CI separately
checks formatting, vets, builds all packages, and runs the suite with Go 1.23.
See the [Makefile](../Makefile) and [CI workflow](../.github/workflows/tests.yml).

For focused work and a side-effect-free CLI help check:

```sh
go test ./internal/cli/...
go run ./cmd/my-workshop --help
```

Tests use a fake Workshop backend and real temporary Git repositories. Workshop
is not needed to run the suite; install Git to exercise the worktree tests.
A bare `go run ./cmd/my-workshop` prints only the help. Do not run `launch` in
this checkout to test it: it can clone the repository, launch Workshop, and
provision host data.

## Current structure

| Package | Responsibility |
| --- | --- |
| [`cmd/my-workshop`](../cmd/my-workshop/main.go) | Thin entrypoint: supplies the logger and real backend selection, prints errors to stderr, and exits nonzero on failure, with the status carried by a `cli.ExitError` (`changes exec`) when there is one. |
| [`internal/cli`](../internal/cli/cli.go) | Prints the top-level help and dispatches the subcommands: the porcelain `launch`, `shell`, `info`, and `remove` ([`launch.go`](../internal/cli/launch.go), [`shell.go`](../internal/cli/shell.go), [`info.go`](../internal/cli/info.go), [`remove.go`](../internal/cli/remove.go)), `list` ([`list.go`](../internal/cli/list.go)), the `sandbox` subcommands ([`sandbox.go`](../internal/cli/sandbox.go)), and the `changes fetch`, `changes pull`, `changes push`, and `changes exec` commands, including fetch's path-only standard output, the working-state defaults, `--paths`, `--commits-only`, `--no-fetch`, the `--untracked` tombstone, and exec's options-only-up-to-CMD parsing ([`changes.go`](../internal/cli/changes.go)). A bare invocation and `-h`/`--help`/`help` print the help; any other unknown first argument fails with the usage. |
| [`internal/additions`](../internal/additions/additions.go) | Discovers, reads, and parses the optional additions file into SDK and provisioning specifications. |
| [`internal/yamlconfig`](../internal/yamlconfig/yamlconfig.go) | Locates a repository's workshop definitions and performs line-oriented rendering and additive editing. No subprocess calls. |
| [`internal/worktree`](../internal/worktree/worktree.go) | Hides a sandbox clone's definition and `.workshop.lock` from Git — skip-worktree for tracked files, anchored local excludes for untracked ones — by running the real Git binary against the clone, and reports errors. |
| [`internal/workshop`](../internal/workshop/workshop.go) | Defines the external-tool interface (including the interactive `Shell` seam with inherited stdio), provisioning orchestration (`Provision`, and the launch-free `Reprovision`), info parsers, and the `os/exec` backend for Workshop and tar. |
| [`internal/sandbox`](../internal/sandbox/) | The sandbox registry (XDG data layout, per-sandbox state, active pointer, trusted definition copies), host-side Git for resolving and cloning, the create/list/switch/delete orchestration, the verified bundle fetch (`fetch.go`), which lands in the escrow (`escrow.go`), a host-owned per-sandbox repository that integrate imports from, the push (`push.go`), which creates the bundle in the host repository and has Git inside the workshop receive it, the pull orchestration (`pull.go`), which composes that fetch with a host-side fast-forward-only integrate, the guarded `--force` reset, and the working-state step, the untracked-file transfer (`untracked.go`), which moves single-commit bundles in both directions, with the host verifying sandbox files in a quarantine and writing only regular files itself, the staged/unstaged patch transport (`workingstate.go`), which is captured at fetch time, applied to the escrow, and recorded for the pull, and which enforces pulled patches with `git apply --summary`/`--numstat` and checks pushed patches inside the workshop, the per-branch porcelain orchestration (`launch.go`, `shell.go`) with the branch↔sandbox mapping and the default-resolution order, the delete-time not-integrated check, the status report (`status.go`), which gathers Git details inside the workshop, reads escrow commits and signature status on the host, and restores a changed definition before Workshop commands, and the `changes exec` runner (`exec.go`) with its read-only freshness fingerprint. Host Git runs against a clone only before its first launch; fetching unpacks the bundle in a quarantine repository instead of touching the clone. |
| [`internal/testsupport`](../internal/testsupport/) | Shared fake Workshop backend and real-Git/scratch-directory helpers. |

These are internal packages, not a public library API. Keep parsing and editing
separate from subprocess and Git effects. The configuration code is deliberately
line-oriented; do not assume it accepts general YAML. Its supported shapes and
preservation limits are documented in the [configuration reference](configuration.md).

## Testing seams and conventions

- `cli.Run(argv, ws, log)` accepts an injected `workshop.Workshop`. Passing `nil`
  selects the real backend. The same argument dispatches `sandbox …`
  subcommands to `internal/sandbox`.
- `workshop.Provision(ws, spec)`, `workshop.Reprovision(ws, spec)`, and
  `workshop.Hostname(ws)` accept a backend rather than constructing one
  internally; `Provision` launches first, while `Reprovision` runs only the
  copy/connect sequence (a re-entered sandbox uses it). The interface covers
  launch, directory copy, connection, info, and command execution (`Exec`
  returns output; `ExecTo` streams a command's stdout into a writer;
  `ExecFrom` streams a reader into a command's stdin), the interactive
  `Shell` (inherited stdio), plus project-scoped `Status`, `Start`, `Remove`,
  and `ResetOwnership`; `Workshop.ForProject(dir)` returns a backend whose
  every `workshop` invocation carries `--project DIR`.
- Side-effecting paths accept `Logger` functions (`func(string)`). Tests capture
  their output with a closure rather than redirecting process stdout. CLI help
  is printed directly by flag parsing.
- Use [`fakeworkshop.New`](../internal/testsupport/fakeworkshop/fakeworkshop.go)
  for the external Workshop seam. It supplies info/hostname data and records
  provisioning operations; it does not launch a container or transfer files.
  Project fakes (`fake.Project(dir)`, also reached through `ForProject`)
  simulate the project-directory effects of the real CLI: `Status` states
  (`State`: `Off`/`Ready`/`Stopped`, with `start`/`remove`/`reset_ownership`
  transitions), the definition-count checks (`not a project` / `multiple
  workshops found`), the `.workshop.lock` file written by a successful
  launch, injected launch failures via `WithLaunchError`, and the
  shell-not-running refusal (`Shell` records the op and fails unless the
  workshop is `Ready`). A project fake
  runs `ExecTo`/`ExecFrom` commands for real against its directory, with `/project`
  arguments mapped there and `fakeworkshop.FakeExecEnv` set in the
  environment, so tests can drive real Git as if it ran inside the workshop.
  Tests prove "never runs on the host" with sentinel hooks that fire only
  when the variable is absent, plus a positive control that shows the
  sentinel would catch a violation. Calls are recorded on the fake they were
  received by.
- Use [`gitenv.NewRepo`](../internal/testsupport/gitenv/gitenv.go) to verify actual
  Git behavior and `gitenv.NewTmp` for scratch working directories. The helpers
  restore the original directory during cleanup. They change process-wide state:
  do not parallelize tests that use them. Do not use `t.Chdir`, which requires
  Go 1.24.
- Sandbox tests must isolate the user data directory with
  `t.Setenv("XDG_DATA_HOME", t.TempDir())` (and `HOME` where additions lookup
  matters) so they never touch the real `~/.local/share`; see
  [`internal/sandbox/sandbox_test.go`](../internal/sandbox/sandbox_test.go).

Tests live beside the implementation in `*_test.go`. Assert observable behavior,
errors, boundaries, and recovery rather than implementation details. Do not mock
our own functions. New external integrations should have an explicit seam and a
behavioral fake, not inline subprocess calls inside otherwise pure logic.

Every behavioral change needs a regression test that would fail without it.
Use the relevant real-surface smoke check as well: a fake-backed orchestration
test does not verify compatibility with the installed Workshop CLI. Run
`go test ./...` before finishing. For documentation-only work, validate links and
examples against the current code and command output; do not add tests of prose.

## Defining and delivering features

The repository includes [Change Compass](../.agents/skills/README.md): six agent
skills backed by ordinary Markdown. Start with the [vision](VISION.md) and the
current user documentation. The vision is a strategic alignment point, not a
backlog or evidence that a capability already exists.

For one independently deliverable change:

```text
/skill:change-propose <change-name>
/skill:change-implement <change-name>
/skill:change-finish <change-name>
```

Run these as separate stages: review the proposal before implementation.
Proposal creates `changes/<change-name>/SPEC.md` (desired experience and scope)
and `PLAN.md` (approach, risks, and verifiable tasks). Implementation follows the
plan and updates the owning documentation pages. Finish independently audits
the delivered result, reconciles durable knowledge, and removes the temporary
change directory. Git retains history.

For one outcome requiring several independently deliverable changes:

```text
/skill:epic-propose <epic-name>
/skill:epic-propose-next <epic-name>
/skill:change-implement <epic-name>/<change-name>
/skill:change-finish <epic-name>/<change-name>
/skill:epic-finish <epic-name>
```

Review the epic, then review each selected child proposal before implementing.
Repeat child selection, implementation, and finish until all children are
finished; only then finish the epic. `epics/<epic-name>/EPIC.md` coordinates the
outcome, with at most one active child under its `changes/` directory. There is
no need to create an epic for a standalone change.

Follow the skill files for the exact artifact formats and lifecycle gates.
Proposals name the existing documentation pages they will update, using the
[documentation ownership guide](README.md#maintaining-this-documentation).
Record new durable architectural reasoning in `docs/adr/` when needed; do not
create ADRs for routine implementation details or use change files as permanent
documentation. If a proposal conflicts with the vision, resolve the product
decision explicitly rather than weakening the vision to make it fit.
