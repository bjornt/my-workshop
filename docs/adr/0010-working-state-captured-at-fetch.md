# ADR 0010: Working state is captured and recorded at fetch time

- Status: Accepted
- Date: 2026-12-04

## Context

[ADR 0007](0007-working-state-as-verified-patches.md) moves the sandbox's
staged and unstaged edits as verified patches and the untracked files as a
verified bundle, but records nothing: the pull reads the sandbox a second
time after its fetch and integrate. The escrow
([ADR 0009](0009-escrow-repository.md)) should let a reviewer see everything
a pull would land, so a later `changes pull --no-fetch` must land exactly
what was reviewed — not what the sandbox holds by then.

## Decision

The fetch captures the sandbox's staged patch (`git diff --binary --cached`),
unstaged patch (`git diff --binary`), and untracked-file bundle with ADR
0007's commands, before any escrow ref moves — a capture failure leaves the
escrow unchanged. After the escrow is checked out fresh, the patches are
applied to it under ADR 0007's rules (`checkHostPatch`, then
`applyHostPatch`), and the untracked files are imported through the verified
quarantine transport; refusals are reported, not fatal. The raw captured
files are then recorded in
`<data>/projects/<repo>-<hash12>/sandboxes/<name>/working/` (`staged.patch`,
`unstaged.patch`, `untracked.bundle`), replacing the previous record.

`changes pull` applies the recorded files to the user's repository under the
same rules, instead of reading the sandbox again. The escrow is never the
source of what lands, so edits made in it while reviewing cannot reach the
user's repository.

## Consequences

- ADR 0007's "No persisted state" decision is superseded in part: the
  captured files are persisted. They are replaced by every fetch and removed
  with the sandbox.
- A pull's working-state step no longer needs the workshop after its fetch;
  this is the foundation for `changes pull --no-fetch` and `changes exec`.
- Untracked files are stored twice, in the state directory and in the escrow.
  Both copies live under the sandbox's state directory and are deleted with
  it.
- Everything the fetch applies to the escrow is checked by the same host-side
  functions the pull uses, so the escrow's staged, unstaged, and untracked
  content can only contain what those rules accept.

## Alternatives considered

- **Deriving the pull's patches from the escrow**: rejected. Edits made in
  the escrow during review — by a tool or a reviewer — would land in the
  user's repository.
- **Applying the patches in the escrow with `--force` semantics**: rejected
  as unnecessary. The escrow is reset to the fetched commits and checked out
  fresh before every application, so there is nothing to overwrite; a
  mismatch is still a report, not an error.
- **Failing the fetch when the working state is refused**: rejected. The
  commits are still worth fetching, and `changes pull` re-checks the same
  rules against the user's repository anyway.
