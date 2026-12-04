# ADR 0008: `changes pull --re-sign` re-creates agent commits under the user's signature

- Status: Accepted
- Superseded in part by: [ADR 0009](0009-escrow-repository.md) (where fetched work lands)
- Date: 2026-11-22

## Context

The sandbox is isolated ([ADR 0001](0001-isolated-sandbox-clones.md)) and
untrusted after its first launch. Commits leave it only as verified bundles
([ADR 0002](0002-verified-bundle-fetch.md)) and are integrated into the user's
branch under the guard rules of ADR 0006. But publishing those commits to
origin under the user's identity required a manual `git rebase -S
--force-rebase` recipe from UX.md — three commands, a scratch branch, and an
unguarded `git reset --hard`.

`--re-sign` replaces that recipe with a flag on the pull the user already runs.
The design was agreed in UX.md's "Re-signing agent commits" section; this ADR
records the durable decisions.

## Decision

- **Flow.** `--re-sign` runs two preflights before the fetch, then the
  unchanged verified fetch, then a signed-chain build, a guarded branch move,
  and `signed_tip` recording. The working-state step runs as for a plain pull
  unless `--commits-only` is given. All Git runs on the host against the host
  repository; the sandbox is never invoked for signing and receives no
  credentials.
- **Key preflight.** Before the fetch, `user.signingkey` must be set and
  non-empty in the host repository's Git configuration. A missing key fails
  before anything is fetched or changed. A missing committer identity is not
  preflighted: Git reports it clearly during the recipe, and the cleanup path
  runs.
- **Applicability preflight.** The sandbox must be tied to the currently
  checked-out branch: detached `HEAD`, an untied sandbox, or a different
  branch fails before the fetch. Fetch-only review from another branch stays
  available by omitting `--re-sign`.
- **The guard.** After the fetch, the branch moves only when its current tip
  equals the recorded base or the recorded signed tip. This is deliberately
  narrower than `--force`'s guard, which also admits recorded fetched tips:
  anything else may hold the user's own commits, so the agreed design sends it
  through the manual recipe where a human looks at it.
- **The build.** The chain `<recorded base>..<sandbox main tip>` is rebuilt
  with the VM-verified recipe: `git checkout -B <scratch> <tip>` followed by
  `git rebase -S --force-rebase --onto <base> <base> <scratch>`. The result
  preserves each commit's tree, author, author date, and message; the committer
  and committer date are the user's. `--force-rebase` is required because a
  bare `git rebase -S` reports "up to date" when the chain is already based on
  the base. The result is never assumed SHA-stable: re-signing unchanged input
  produces a new tip because committer timestamps differ.
- **Refusals.** A chain containing merge commits is refused rather than
  silently linearized, and only the sandbox's main branch is re-signed. Both
  refusal messages print the manual recipe with concrete refs. Every refusal
  leaves the branch, `HEAD`, index, and working tree untouched; the fetch
  results stand.
- **Cleanup.** Every error path during the build runs a best-effort
  `git rebase --abort`, `git checkout <branch>`, and `git branch -D <scratch>`.
  The scratch name `my-workshop/re-sign-<name>` is reserved and documented.
- **Recording.** On success the signed tip is stored in the sandbox's state as
  `signed_tip`; an empty-chain reset to the base clears it. Recording reloads
  the state after the fetch so it does not clobber the fetch's freshly recorded
  tips and last-fetch outcome. `signed_tip` is read by the `--force` guard, the
  `--re-sign` guard, and `info`.

ADR 0006 introduced `signed_tip` as an empty field; this change starts writing
it.

## Consequences

- Publishing is ordinary Git: the first round is a plain `git push origin
  BRANCH`; after a later re-sign round replaces published signed commits, the
  publish needs `git push --force-with-lease`.
- The unsigned originals stay in the fetch namespace as the audit trail.
- A stack is re-signed with the manual recipe bottom-up; a merge-heavy chain is
  also manual. Both are documented refusals, not silent behaviour.
- Re-signing is not idempotent in SHA terms, but it is safe to re-run: the
  guard admits the previous signed tip and the build produces a fresh chain.

## Alternatives considered

- **Admitting recorded fetched tips in the guard** (the mixed unsigned→signed
  flow): more convenient, but the agreed text refuses it and the manual recipe
  is the escape for anything unexpected.
- **Replaying with `git commit-tree -S` plumbing** (no `HEAD` movement): more
  surgical, but the epic names the VM-verified rebase recipe as the build
  mechanism, and the recipe's cleanup path is already tested.
- **A separate `publish` command**: rejected; publishing stays the user's own
  explicit `git push`, and `--re-sign` only changes what lands on the branch.
