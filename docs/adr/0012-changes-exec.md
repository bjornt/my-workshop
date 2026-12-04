# ADR 0012: `changes exec` reviews the escrow with any host tool

- Status: Accepted
- Date: 2026-12-04

## Context

The escrow ([ADR 0009](0009-escrow-repository.md)) is the review surface, and
`changes pull --no-fetch` ([ADR 0011](0011-pull-no-fetch.md)) lands it.
Reviewers need to run their own tools there without knowing the path, without
reviewing stale work by accident, and with the tool's exit status available
to `&&` chains.

## Decision

`changes exec` runs a user command on the host with the escrow as its working
directory, inherited streams, three `MY_WORKSHOP_*` variables, the command's
exit status, and SIGTERM/SIGHUP forwarding. Freshness is checked by comparing
a SHA-256 fingerprint of the sandbox's branch tips, checked-out branch, staged
and unstaged patches, and untracked files — produced by a read-only script
inside the workshop — with the fingerprint recorded before the last successful
fetch's bundle. `--force` skips the check and the workshop.

### Trust

The fingerprint is reported by the sandbox and is advisory; a lying sandbox
can only make a review look at an older escrow. `--no-fetch` still lands
exactly the escrow. The command is the user's and runs with the user's
rights; the escrow's files are agent-authored. Go's `os/exec` refuses PATH
lookups that resolve to the current directory (`exec.ErrDot`), so an
executable the agent placed in the escrow or in the checkout is never run
through a `.` in `PATH`.

## Consequences

- `state.json` gains `fingerprint`, recorded by every successful fetch and
  omitted while empty; no migration is needed. An escrow fetched by a version
  without the check counts as out of date until the next fetch.
- The fingerprint script writes nothing: it hashes patches with
  `git hash-object` without `-w` and reads the working tree with
  `--no-optional-locks`, so the check never touches the sandbox's `.git` or
  working tree, and it never writes into the escrow.
- A stale, not-Ready, or unreportable sandbox refuses `changes exec` with its
  own message; `--force` overrides all three and contacts nothing.
- `CMD` is not shell-parsed; a developer who needs pipes writes
  `my-workshop changes exec sh -c '…'`. A command whose own first argument is
  `--` needs an explicit sandbox name.
- Edits made in the escrow during review still never land (ADR 0010);
  `changes exec` does not detect them and need not.

## Alternatives considered

- **Comparing a fresh capture byte-for-byte with the recorded snapshot**:
  rejected. The untracked bundle is not byte-stable and the check would write
  a scratch repository inside the workshop.
- **Writing tree objects inside the sandbox to fingerprint it**: rejected. It
  writes to the agent's `.git`.
- **A time-based staleness rule**: rejected. It says nothing about content.
- **Running the command inside the workshop**: rejected. That is
  `my-workshop shell`, and review must not run tools in the sandbox's clone.
