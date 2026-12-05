# AGENTS.md

Guidance for AI coding agents working in this repository.

## Project

`my-workshop` launches a `workshop` development environment in an isolated
sandbox cloned from the current repository. See `README.md` for user-facing
purpose and usage. The logic lives
in unexported packages under `internal/`; `cmd/my-workshop/main.go` is a thin
entrypoint shim that delegates to `internal/cli.Run`.

## Environment & commands

The project is a standard Go module (`github.com/bjornt/my-workshop`, Go >= 1.23)
with no third-party dependencies. A `Makefile` wraps the common tasks.

|Task|Command|
|---|---|
|Build the binary|`make build` (`go build -o my-workshop ./cmd/my-workshop`)|
|Run the whole test suite|`go test ./...`|
|Run one package's tests|`go test ./internal/cli/...`|
|Format, vet, and test|`make check`|
|Run the entrypoint|`go run ./cmd/my-workshop --help`|

Keep the module dependency-free: nothing in `go.mod`'s `require` block unless
there is a strong reason. Use the standard library. `gofmt` all code (`make fmt`
or `gofmt -w .`); CI fails on unformatted files.

## Architecture

Each package owns one concern; keep them separated. Do not fold subprocess calls
or git side effects back into the pure logic.

|Package|Responsibility|
|---|---|
|`internal/yamlconfig`|Pure line-editing of the workshop YAML. No I/O beyond reading/writing the target file; no subprocess.|
|`internal/additions`|Load/parse the external additions config (`workshop.my.yaml` next to the workshop YAML, or `~/.config/my-workshop/my.yaml`). Pure parsing; file I/O only in `LoadAdditions`. Returns the empty/noop `Config` when no file is found.|
|`internal/worktree`|Hide a sandbox clone's definition and `.workshop.lock` from Git (`HideIn`: skip-worktree for tracked files, anchored `info/exclude` lines for untracked ones). Shells out to the real `git` binary and reports errors.|
|`internal/workshop`|The `Workshop` interface with a `RealWorkshop` os/exec implementation; `Provision(ws, spec)`/`Hostname(ws)` orchestrate against any `Workshop`-shaped value. `ParseHostname`, `ParseWorkshopName`, `ParseMountTarget`, and `ParseListStatus` are pure.|
|`internal/sandbox`|Sandbox registry (XDG data layout, per-sandbox state, active pointer, trusted definition copies), host-side Git for resolving and cloning, create/list/switch/delete orchestration, the verified bundle fetch, the escrow (`escrow.go`), a host-owned per-sandbox repository that the verified fetch lands in and integrate imports from, the push (which creates the bundle in the host repository and has Git inside the workshop receive it), the pull orchestration (`pull.go`), which composes the verified fetch with a host-side fast-forward-only integrate, the guarded `--force` reset, and the working-state step, the untracked-file transfer (`untracked.go`), which moves single-commit bundles in both directions (the host verifies sandbox files in a quarantine and writes only regular files itself), the staged/unstaged patch transport (`workingstate.go`), which is captured at fetch time, applied to the escrow, and recorded for the pull, and which enforces pulled patches with `git apply --summary`/`--numstat` and checks pushed patches inside the workshop, the delete-time not-integrated check, the status report (Git details gathered inside the workshop; escrow commits and signature status read on the host), and the `changes exec` runner and its read-only freshness fingerprint (`exec.go`). Host Git runs against a clone only before its first launch; fetch unpacks bundles in a quarantine repository, never against the clone.|
|`internal/cli`|Top-level help and subcommand dispatch (`launch`, `shell`, `info`, `remove`, `list`, `sandbox`, `changes`, plus the `git`/`status` tombstones), flag parsing for the subcommands, the `changes fetch`, `changes pull`, `changes push`, and `changes exec` dispatch (`fetch` prints only the escrow path on stdout; `--paths` scoped transfer, `--commits-only`, `--no-fetch`, the `--untracked` tombstone; `exec` parses options only up to CMD), + `Run(argv, ws, log)`. A bare invocation and `-h`/`--help`/`help` print the help; any other unknown first argument fails with the usage.|

### Seams — preserve them

These injection points exist so the code is testable without mocks. Keep them
when you extend the code:

- Side-effecting functions (`EnsureYAML`, the `RealWorkshop`, and
  `sandbox.Create`/`Delete`) take a `Logger`
  (`func(string)`) parameter instead of writing to stdout directly — tests
  pass a closure that appends to a slice to capture output. A plain
  `func(string)` literal is assignable to every package's `Logger` type, so
  the CLI threads one printer through all of them.
  `cli.Run(argv []string, ws workshop.Workshop, log yamlconfig.Logger)` accepts
  an injected `Workshop` backend (pass `nil` to build the real one) and a logger.
  `Run` returns a `*cli.ExitError` when a command (`changes exec`) must exit
  with a specific status; `main` exits with its `Code`. `Provision(ws, spec)` / `Hostname(ws)` take the workshop value as an
  argument rather than constructing the real one. `Workshop.ForProject(dir)`
  returns a backend whose every `workshop` invocation carries
  `--project DIR`. The interface
  also carries project-scoped `Status`, `Start`, `Remove`, and
  `ResetOwnership`, `ExecTo`, which streams a command's stdout out of the
  workshop into a writer, and `ExecFrom`, which streams a reader into a
  command's stdin.

If you add a new external dependency (another CLI, network call, etc.), add a
similar seam and a fake — do not reach for `os/exec` inline in logic that tests
will need to exercise.

## Testing

Tests live next to the code they cover (`*_test.go`). Shared test helpers live
under `internal/testsupport/`. The overriding rule:

> **No mocks.** Do not stub our own functions. Exercise real behaviour through
> the seams and real external tools instead.

Instead:

- **Fakes for external tools.** Anything that talks to the `workshop` CLI is
  driven by `fakeworkshop.New(...)` in `internal/testsupport/fakeworkshop`,
  injected via `cli.Run(..., ws, ...)` / `workshop.Provision(fake, ...)`.
  Project-scoped calls go through `fake.Project(dir)` (also reached via
  `ForProject`): the child simulates status transitions (`State`), the
  definition-count checks and the `.workshop.lock` write on launch, and
  launch failures via `WithLaunchError(err)`. A project child also runs
  `ExecTo`/`ExecFrom` commands for real against its directory, with `/project` arguments
  mapped there and `fakeworkshop.FakeExecEnv` set in the environment; tests
  prove "never runs on the host" with sentinel hooks that fire only when the
  variable is absent, plus a positive control. When you add a new external
  integration, follow this pattern: build a fake that simulates the
  observable behaviour, don't mock the call.
- **Real git for worktree behaviour.** Use the helpers in
  `internal/testsupport/gitenv` (`gitenv.NewRepo(t)` builds a real temporary
  repo and chdirs into it) so tests verify actual `git status` /
  `skip-worktree` / `.git/info/exclude` effects.
- **Sandbox tests must isolate the user data directory.** Set
  `t.Setenv("XDG_DATA_HOME", t.TempDir())` (and `HOME` where additions
  lookup matters) so tests never touch the real `~/.local/share`.
- Reuse the `gitenv`/`fakeworkshop` helpers — don't re-declare them per package.
  For tests that need to run in a scratch cwd, use `gitenv.NewTmp(t)`.

Assert observable behaviour and invariants, not implementation details or
default values. Every behavioural change must ship with a test that would fail
without it. Run `go test ./...` before finishing.

Note: this targets Go 1.23, so do **not** use `t.Chdir` (Go 1.24+); the
`gitenv` helpers change directory and register a `t.Cleanup` to restore it.

## Conventions

- Match the existing style: idiomatic Go, `gofmt`-clean, package doc comments,
  standard-library only.
- Prefer editing an existing package over adding a new one. Remove obsolete code
  rather than leaving shims or dead branches.
- Don't create documentation files unless asked.
