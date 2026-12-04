# ADR 0011: `changes pull --no-fetch` integrates the escrow as last fetched

- Status: Accepted
- Date: 2026-12-04

## Context

[ADR 0009](0009-escrow-repository.md) put the fetched commits in a per-sandbox
escrow and [ADR 0010](0010-working-state-captured-at-fetch.md) put the
captured working state in a recorded snapshot, so everything a pull would
land can be reviewed before it lands. Review is only a real gate, though, if
what lands is what was reviewed: a plain `changes pull` fetches again, so
work the agent adds during the review lands unreviewed.

The `--force` guard ([ADR 0006](0006-changes-pull-integrate.md)) accepts
{recorded base, recorded fetched tips, recorded signed tip}, evaluated against
the state recorded before the pull's own fetch — the tip the user's branch
was last moved to is a recorded fetched tip. A separate `changes fetch`
replaces the recorded fetched tips, so after a fetch outside the pull, a
`pull --force` would refuse the very tip that a previous pull itself put on
the branch.

## Decision

`changes pull --no-fetch` skips the fetch: it integrates the escrow's
`sandbox/NAME` and applies the recorded working state without contacting the
sandbox, so it works with the workshop stopped. It composes with `--force`,
`--re-sign`, and `--commits-only` as a plain pull does, and refuses without
an escrow, naming `changes fetch`. A plain `changes pull` keeps fetching
first.

Every integrate that moves the branch (fast-forward or guarded `--force`
reset) records the resulting tip in a new state field, `integrated_tip`, and
the `--force` guard accepts that integrated tip as a fourth member.

## Consequences

- The guard can still never discard a commit outside {recorded base,
  recorded fetched tips, recorded integrated tip, recorded signed tip}; all
  four are values `my-workshop` recorded itself, so it is independent of when
  fetches happen.
- `--no-fetch` works with the workshop stopped, and the pull reports when the
  last fetch attempt failed — the escrow then holds the last successful
  fetch.
- `--no-fetch` and `--paths` are mutually exclusive; the untracked transfer
  needs the sandbox.
- `state.json` gains `integrated_tip` (omitted while empty); no migration is
  needed.

## Alternatives considered

- **Keeping the previous fetch's tips in a second field**: rejected. It fails
  after two fetches in a row, each wiping the tips the branch was ever moved
  to, and it would need per-tip bookkeeping the integrated tip makes
  unnecessary.
- **Making `--no-fetch` the default**: rejected. It breaks the one-command
  quick pull, whose fetch should reflect the sandbox as it is now.
- **Refusing `--force` with `--no-fetch`**: rejected. It leaves rewritten
  chains unreviewable as reviewed: the developer who fetched, reviewed, and
  then wanted the rewritten chain would have to hand-merge or re-fetch inside
  the pull, defeating the point.
