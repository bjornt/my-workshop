# ADR 0005: Per-branch sandboxes with branch-derived default resolution

- Status: Accepted
- Date: 2026-11-21

## Context

The sandbox plumbing (`sandbox create/list/switch/delete`, `git fetch`,
`git push`) names every sandbox explicitly and defaults to a single "active"
pointer. That ceremony does not fit the primary use case — running a coding
agent against the branch you are working on — and the pointer turned out to be
fragile: deleting the newest sandbox cleared it, after which a bare
`git fetch` failed with `no active sandbox` even though the branch's sandbox
still existed (observed on the QA VM, workshop 0.9.9, 2026-11-20).

The workflow UX agreed on 2026-11-21 replaces the ceremony with four porcelain
commands whose subject is derived rather than typed: `my-workshop launch`,
`shell`, `info`, and `remove`. It also decided (decision 1) to keep the active
pointer as a *fallback*, so reviewing another branch's sandbox while sitting on
`main` still works.

## Decision

- **One sandbox per branch is the model.** A branch `B` maps to the sandbox
  name `slug(B)` — lowercase, runs of characters outside `[a-z0-9]` collapsed
  to one hyphen, trimmed, truncated to 30 bytes — the same rule that already
  maps repository directory names to slugs. `fix-login` → `fix-login`;
  `feature/oauth_fix` → `feature-oauth-fix`. The mapping lives in
  `internal/sandbox` as `BranchSandboxName`.
- **A sandbox records the host branch it belongs to** in its `state.json`
  (`host_branch`). `launch` records it when it derives the name; `--name`
  sandboxes and plumbing-created sandboxes record none, so they never become a
  branch-derived default. This is the durable field later changes build on:
  the integrate step of a future `changes pull` needs the sandbox's branch.
- **Default resolution is shared by `shell`, `info`, `remove`, and a bare
  `git fetch`/`git push`**, in order: (1) the sandbox derived from the current
  branch — matched only when its recorded branch is the current branch or is
  unrecorded; (2) the active pointer; (3) an error that names the situation and
  what exists. A name match recorded for a *different* branch does not resolve,
  so a slug collision (`feature/x` vs `feature-x`) can never silently point at
  the wrong sandbox.
- **`launch` adopts and never mistakes.** When the derived name is already used
  by an untied sandbox (a sandbox created before this change, or by the
  plumbing), `launch` records the branch, logs the tie, and re-enters. When the
  name belongs to a *different* branch, `launch` refuses and names both
  branches; the user resolves it with `--name`.
- **The porcelain is the front door; the plumbing stays underneath.** `sandbox
  create/list/switch/delete` keep their behavior and output (including
  `sandbox list`'s in-sandbox BRANCH column), and `git fetch`/`git push` keep
  their verified-bundle machinery, changing only their default resolution.
- **`status` is replaced by `info`** as a clean cutover: `my-workshop status`
  and `my-workshop sandbox status` fail with a pointer to `info`, and their
  output, docs, and help text move over. `info` reuses the status report
  byte-for-byte, adds `--all` (the `sandbox list` table with the BRANCH column
  rebound to each sandbox's recorded host branch), and prints the projected
  path for a branch with no sandbox yet (exit status 0 — it is a report).

## Consequences

- Working with an agent is one habit: `launch` on a branch, `shell` to enter,
  `info` to inspect, `remove` when done, without naming or switching sandboxes.
- The active pointer is no longer load-bearing; its fragility can no longer
  break the common flow. It remains only for cross-branch review.
- `state.json` gains `host_branch`; sandboxes created before this change are
  adopted on their first `launch` from that branch.
- The resolution order and the recorded branch are the foundation a later
  `changes` family builds on (its integrate step integrates only when the
  resolved sandbox belongs to the current branch).
- Trust invariants are untouched: no host `.git` is mounted, no unverified data
  crosses the boundary, and host Git still never runs inside a launched clone.
  `launch` and `shell` restore the trusted definition before any Workshop
  command, exactly as `git fetch` and `sandbox delete` do.

## Alternatives considered

- **Strict branch-only resolution** (drop the active fallback): rejected
  because the review-round flow — sitting on `main`, fetching `fix-login`'s
  sandbox — needs to reach a sandbox that is not the current branch's.
- **Auto-creating the sandbox for the branch on any command**: rejected as too
  eager for `shell`/`info`/`remove` and for transfers; only `launch` creates.
- **Renaming the in-sandbox branch to the plain branch name**: rejected
  (decision 2); the `sandbox/<name>` prefix keeps provenance in the fetch
  namespace and in `git branch` output, and the porcelain means nobody types
  the namespace anyway.
- **A `status` alias instead of a tombstone**: rejected; a clean cutover keeps
  one spelling and one output, per the epic's "the old command surface is gone,
  not aliased".
