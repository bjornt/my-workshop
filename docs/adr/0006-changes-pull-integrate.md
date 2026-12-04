# ADR 0006: `changes pull` integrates fast-forward-only, with a guarded reset

- Status: Accepted
- Superseded in part by: [ADR 0009](0009-escrow-repository.md) (where fetched work lands)
- Superseded in part by: [ADR 0011](0011-pull-no-fetch.md) (the --force guard also accepts the recorded integrated tip)
- Date: 2026-11-22

## Context

The verified fetch (`git fetch`, now `changes pull`) leaves the agent's
commits under `refs/remotes/sandbox/NAME/` and nothing else. Integrating them
was a second, manual step — `git merge sandbox/NAME/sandbox/NAME` — and
skipping it produced the **publish trap**: the host branch still sat at the
base, so a plain `git push origin BRANCH` silently published the base without
any of the agent's work (verified on the QA VM, 2026-11-21). The namespace
also made the common flow type the doubled
`sandbox/NAME/sandbox/NAME`, which UX.md records as gap G4.

UX.md resolves both by making `changes pull` a `git pull`: a verified fetch
followed by an integrate step that moves the current branch when the sandbox
belongs to it, so the flow is "pull, review, push". Because the step moves the
user's branch, its refusal and `--force` semantics are a trust boundary and
need to be recorded.

## Decision

- **`changes pull` = verified fetch + integrate.** The fetch step is
  byte-for-byte today's `git fetch` (ADR 0002): all-or-nothing, base rule
  enforced, per-commit flags, `LastFetch` recorded. Integrate is a separate
  host-side step that runs only after the fetch succeeds, against the host
  repository (the namespace refs are already there). A fetch failure ends the
  command unchanged.
- **Integrate applies only when the sandbox belongs to the current branch.**
  The resolved sandbox's recorded `host_branch` must be non-empty and equal to
  the checked-out branch. Every other case — `--no-integrate`, a detached
  `HEAD`, an untied sandbox, a different branch, or a sandbox whose main branch
  is gone — prints a fetch-only note, exits 0, and leaves the branch alone
  (ADR 0001: the sandbox may change the namespace at any time; it is plumbing).
- **Fast-forward only by default.** When the branch tip is an ancestor of the
  sandbox's main tip, `merge --ff-only` runs; an equal tip is `already up to
  date`; anything else refuses with the manual-merge message. The host branch
  is never merged or rebased for the user.
- **`--force` resets, but only a tip that cannot be the user's own work.** The
  reset proceeds only when the current tip is the sandbox's recorded base, a
  value in its recorded fetched tips, or its recorded signed tip — the three
  values that provably come from the sandbox or a previous pull. Any other tip
  may hold unpublished user commits, and `--force` refuses too. The guard is
  evaluated against the state recorded *before* this fetch, so the tip the
  user's branch was last moved to (a fetched tip) still matches after the
  agent rewrites its chain and the fetch overwrites the recorded tip.
- **Every move is undoable and printed.** A fast-forward or reset ends with
  `undo with: git reset --hard PREVIOUS-TIP`; an up-to-date or fetch-only case
  prints no undo line because nothing moved.
- **The namespace becomes plumbing.** `refs/remotes/sandbox/NAME/` keeps its
  four jobs (verified landing zone, audit trail, stacks, undo) but the common
  flow never types it; it surfaces only in the stack flow and the refusal
  messages.
- **`signed_tip` joins the state schema now.** The guarded reset reads it, so
  the field exists in this change; the later `changes-pull-re-sign` change is
  what writes it. Until then it is always empty and adds no guard member.

The command family is renamed in the same cutover: `git fetch` → `changes
pull`, `git push` → `changes push`, both old spellings fail with tombstones,
and every message and doc that named them names the new ones.

## Consequences

- The publish trap is gone by construction: after `changes pull` the branch
  *contains* the agent's commits, so `git push origin BRANCH` publishes them.
  Reviewing before anything lands stays one flag away (`--no-integrate`), and
  undo is the printed command.
- The `--force` guard can never discard a commit outside
  {recorded base, recorded fetched tips, recorded signed tip}; the step is
  provably non-destructive for unpublished work.
- A rewritten chain is recoverable without hand-merging: the previous fetched
  tip is exactly what the guard expects, so `changes pull --force` resets onto
  the new chain.
- `state.json` gains `signed_tip` (omitted while empty); the later `--re-sign`
  change records it and reuses the same guard, so a re-sign round replaces its
  own previous rewrite.
- A dirty tree makes the integrate fail with Git's own message; the fetch
  results stand and re-running the pull after committing or stashing retries
  the integrate.
- Trust invariants hold unchanged: host Git runs against the host repository,
  never inside a clone; commits still cross only as verified bundles; the
  branch, index, and tree move only through the documented integrate.
- The later `changes-working-state` change composes after integrate: it
  applies the agent's working state only once the branch matches the sandbox
  tip.

## Alternatives considered

- **Auto-merging or rebasing diverged branches** (a real `git pull`): rejected.
  Silent merges or rebases of the agent's commits into the user's branch hide
  conflicts and discard the "your branch is never moved for you" promise; the
  user integrates by hand when both sides committed.
- **`--force` without a guard** (plain `reset --hard`): rejected. It could
  discard the user's own unpublished commits, which is exactly the risk the
  verified transport exists to prevent.
- **Guarding only on the signed tip** (leave `--force` for `--re-sign`):
  rejected. A rewritten chain before any re-sign would then be unrecoverable
  except by hand.
- **Evaluating the guard against the post-fetch state**: rejected. The fetch
  overwrites the recorded fetched tip with the rewritten one, dropping the
  value the user's branch was last moved to and making `--force` refuse the
  very case it exists for.
- **Integrating inside the workshop** (running Git against the clone):
  rejected; it would violate ADR 0001.
