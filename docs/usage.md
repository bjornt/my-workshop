# Usage and runtime behavior

[Documentation index](README.md) · [Additions configuration](configuration.md)

`my-workshop` works in isolated sandboxes: independent clones of the current
repository, each with its own Workshop environment. The commands — `launch`,
`shell`, `info`, `list`, `remove`, `sandbox`, `changes` — and the sandbox
lifecycle are documented in [sandboxes](sandboxes.md); this page covers the
runtime behavior they share and how to recover when a run fails partway.
Running `my-workshop` without a command, or with `-h`/`--help`/`help`, prints
the command list; any other unknown first argument fails with that usage.

## Before running

- Install and configure the external `workshop` CLI so that `workshop launch`
  works. The binary must be on `PATH`.
- For configured copies, install `tar` on the host and make `tar` available
  inside the workshop through `workshop exec`.
- Hostname fallback uses `hostname -I` inside the workshop. It is unnecessary
  when `workshop info` supplies a nonempty top-level hostname.
- `git` 2.31 or later on the host: `launch` and `sandbox create` clone the
  repository, the definition hiding inside the clone uses Git, and the
  `changes` transfers use `rev-parse --path-format` and
  `fetch --no-write-fetch-head`, which need 2.31.

The wrapper does not install these dependencies or configure the Workshop
backend. `--help` does not launch Workshop. Neither `ssh` nor
`workshop shell` is run automatically; they appear only in the printed hint.

## Commands and reserved names

The first argument selects a command: the porcelain `launch`, `shell`,
`info`, `list`, `remove` ([sandboxes](sandboxes.md)), the `sandbox` command
family, and the `changes fetch`/`changes exec`/`changes pull`/`changes push`
family. `status` is reserved, but fails with a pointer to `info`
(`'my-workshop status' was replaced by 'my-workshop info'`), and `git` is
reserved too, but fails with a pointer to `changes`
(`'my-workshop git' was replaced by 'my-workshop changes'; use 'changes pull'
and 'changes push'`). A workshop YAML literally named `sandbox`, `changes`,
`git`, `launch`, `list`, `shell`, `info`, `remove`, or `status` must be written
as `./sandbox`, `./changes`, `./git`, `./launch`, and so on.

Reported command-line, clone, launch, copy, and connect errors are printed to
standard error and exit with status 1. Success and help exit with status 0.

## What launch does

`my-workshop launch` creates or re-enters the current branch's sandbox. On
creation it clones the repository at the resolved commit into the sandbox's
tree, takes the Workshop definition from the clone (the root `workshop.yaml`
or a single `.workshop/*.yaml`/`*.yml` file; if the clone has none,
`workshop.yaml` is generated), augments it from the additions configuration
(see [configuration](configuration.md)), hides the definition and the clone's
`.workshop.lock` from the clone's Git, keeps a trusted copy of the definition
outside the clone, runs `workshop launch` against the clone's definition, and
performs provisioning. It then prints the ready lines and, when the workshop
has one, the `ssh workshop@…` hint.

Re-entry is idempotent: launch restores the trusted definition when it
changed, starts a Stopped workshop, and re-runs the provisioning copies and
connections. It never fetches, pulls, or pushes. Because a sandbox holds
committed content only, a dirty host working tree logs a warning; uncommitted
work stays behind until `changes push` moves it.

All provisioning runs through the project-scoped backend: every `workshop`
invocation carries `--project` pointing at the sandbox's tree, and your
checkout — including its Workshop YAML and additions file — is never modified.

### No additions file is still a launch

The message `No additions config found; running as noop.` refers to optional
additions, not the whole command. Without additions, launch still creates a
missing definition, attempts Git hiding inside the clone, launches Workshop,
and prints the ready lines. It adds no SDKs and performs no copies or
connections; an existing definition is left unchanged. There is no implicit
built-in provisioning recipe. An unreadable additions file also loads as empty
configuration; see [configuration loading limitations](configuration.md).

### Copies resolve an SDK mount, not an arbitrary destination path

A copy target such as `omp:omp-home` means SDK `omp`, mount `omp-home`. The
wrapper reads that mount's `workshop-target` value from `workshop info`; it does
not treat the target string as a destination directory. Mount lookup is a
line-oriented parser expecting the SDK at two spaces of indentation, the mount
name at six, and `workshop-target` at eight. A different output layout can
prevent resolution.

For each entry, the real backend effectively runs this pipeline, with arguments
passed directly to subprocesses rather than through a shell:

```text
tar -cf - -C SOURCE . | workshop exec -- tar -xf - -C DESTINATION
```

This copies the source directory's contents, including hidden entries, into the
existing destination. It can overwrite destination files. There is no filtering
of credentials or other sensitive files, destination-directory creation, backup,
or rollback.

Source handling is deliberately limited:

- `~` and a leading `~/` are expanded using `HOME`, with the OS home directory
  lookup as fallback.
- Relative sources are relative to the invocation directory, **not** to the
  additions file.
- `~otheruser`, environment-variable references such as `$HOME`, and wildcard
  patterns are not expanded by the wrapper.

Sources and destinations are not checked before launch. A missing source is not
silently skipped: the host `tar` command attempts it and its failure is returned.
A missing SDK, missing mount, or failed info command leaves the destination
empty; the wrapper still invokes the copy with an empty `-C` argument rather
than reporting a dedicated missing-mount error. Any copy error stops subsequent
copies and prevents all connections. Files already extracted, earlier copies,
the launched workshop, and the sandbox remain in place.

### Connections use the name from `workshop info`

Given a top-level `name: dev`, the following configured pair:

```text
plug: omp:pi-auth-gateway
slot: system:pi-auth-gateway
```

becomes:

```sh
workshop connect dev/omp:pi-auth-gateway dev/system:pi-auth-gateway
```

The wrapper prefixes both endpoints; configure them without the workshop-name
prefix. It does not verify the SDKs, plugs, or slots first. If info fails or has
no nonempty top-level name, the prefix is empty and the attempted endpoints
start with `/`. A connect error stops later connections without undoing earlier
connections or copies.

### Hostname and output limitations

The first nonempty, unindented `hostname:` value in the saved info output is
preferred. If none is available, the wrapper runs `workshop exec -- hostname -I`
and uses the first whitespace-separated field. It does not refresh info after
provisioning or test DNS, SSH access, or network reachability.

An unsuccessful or empty fallback yields an empty hostname without failing the
run. The final message can consequently suggest the incomplete command
`ssh workshop@`. Inspect `workshop info` and the environment yourself; a printed
hint is not proof that a connection will succeed.

Launch, connect, and copy command traces are logged, but the real backend does
not attach the child processes' standard output/error to the terminal. Info and
hostname output are captured internally. A failed subprocess may therefore
produce only a generic error such as `exit status 1`. Run the relevant external
Workshop or tar command directly — `workshop shell` enters the sandbox — to
obtain diagnostics. The wrapper does not open an interactive session.

## The sandbox clone's Git state

Inside the clone, the definition file and `.workshop.lock` are hidden from the
sandbox's Git: tracked files get the `skip-worktree` bit, untracked files get a
repository-root anchored line in `.git/info/exclude` (for example
`/.workshop/dev.yaml`). This keeps the agent's commits free of definition churn;
it changes Git metadata, not file access permissions, and is not a guarantee
that the files cannot be committed.

Your checkout's Git state is never touched: no hiding, no exclude entries, no
metadata changes. Inspect the clone's state with
`git -C <sandbox tree> ls-files -v -- workshop.yaml` when in doubt.

## Recovering from a failed run

There is no transaction or automatic cleanup. The clone is created before the
definition is prepared and hidden; provisioning happens before copies, and
copies before connections. A later failure leaves earlier operations in place,
and a copy itself can leave partial destination contents.

1. Read the error: it names the failing step (clone, definition, launch, copy,
   or connect).
2. Inspect the sandbox with `my-workshop info`, and the Workshop environment
   with `workshop info` from the original invocation directory.
3. Fix the source path, configuration, dependency, or external Workshop problem
   before retrying. Re-running `launch` re-enters the existing sandbox and
   re-runs provisioning; it does not resume at the failed step or skip
   copies/connections already done.
4. To inspect what the sandbox produced without launching anything, use
   `my-workshop changes fetch` (prints the escrow's path) and
   `my-workshop changes exec` (runs a read-only review tool there). See
   [sandboxes](sandboxes.md) for the transfer commands' guardrails.

## Implementation references

These behaviors come from [CLI dispatch](../internal/cli/cli.go),
[sandbox orchestration](../internal/sandbox/sandbox.go),
[launch orchestration](../internal/sandbox/launch.go),
[YAML rendering](../internal/yamlconfig/yamlconfig.go), and
[Workshop execution](../internal/workshop/workshop.go). Existing tests cover
[CLI flows](../internal/cli/cli_test.go),
[sandbox orchestration](../internal/sandbox/sandbox_test.go), and
[runtime parsing and order](../internal/workshop/workshop_test.go).
