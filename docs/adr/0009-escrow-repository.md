# ADR 0009: Fetched sandbox work lands in a per-sandbox escrow repository

- Status: Accepted
- Date: 2026-12-04

## Context

The verified fetch ([ADR 0002](0002-verified-bundle-fetch.md)) lands the
agent's commits under `refs/remotes/sandbox/NAME/` in the user's repository and
nothing else. That namespace has three costs. Every fetch adds refs to the
user's repository for work the user may never integrate, and keeps them until
the user deletes them by hand. It offers no working tree, so a Git-aware tool
can inspect the commits only as refs, not as files. And integrate
([ADR 0006](0006-changes-pull-integrate.md)) and `--re-sign`
([ADR 0008](0008-changes-pull-re-sign.md)) source their tips from it, so the
user's repository is the transfer's only destination.

The sandbox is untrusted after its first launch
([ADR 0001](0001-isolated-sandbox-clones.md)), so the host must never run Git
with the sandbox's clone as the repository, its `.git` directory, its path as a
remote, or its Git configuration.

The epic needs a place for a fetch to land that the user's repository does not
own: one any host tool can open safely, that gives review a working tree, and
that disappears with the sandbox it belongs to.

## Decision

- **The escrow.** A fetch lands the sandbox's branches in a per-sandbox
  **escrow** repository at
  `<data>/projects/<repo>-<hash12>/sandboxes/<name>/escrow`, outside both the
  user's checkout and the sandbox's clone. It is created by the first fetch as
  a `git clone --local` of the user's repository, so its objects are hardlinked
  where the filesystem allows and copied once where it does not. It has its own
  configuration — hooks disabled (`core.hooksPath=/dev/null`), the filesystem
  monitor off (`core.fsmonitor=false`), and object checks enabled on fetch
  (`fetch.fsckObjects` and `transfer.fsckObjects`) — is written only by
  my-workshop, is never mounted into a workshop, and is deleted with the
  sandbox.
- **Nothing enters the user's repository on a fetch.** A fetch creates, moves,
  and deletes no ref, branch, tag, `HEAD`, index entry, or working-tree file in
  the user's repository. It writes only the escrow.
- **The escrow is a normal repository with a working tree.** Every sandbox
  branch is a local branch of the same name; `sandbox/NAME` is checked out at
  its fetched tip with a clean working tree, and its `@{upstream}` resolves to
  the sandbox's trusted base, so `git log @{upstream}..` lists exactly the
  agent's commits. Without a `sandbox/NAME` branch, the escrow is checked out
  at the base with `HEAD` detached. Branches that disappeared from the sandbox
  stay in the escrow, as they used to stay in the namespace.
- **`changes fetch`.** A new command runs the verified fetch into the escrow
  and prints only the escrow's absolute path on standard output; the progress
  and the report go to standard error. `changes pull` prints the same report
  and then integrates from the escrow, and `changes pull --no-integrate` is
  removed in favour of the new command.
- **Integrate imports from the escrow.** Fast-forward, `--force`, and
  `--re-sign` move the user's branch using a ref-less local
  `git fetch <escrow> refs/heads/sandbox/NAME` into the user's object store,
  then work with the tip's commit ID instead of a namespace ref. The escrow is
  my-workshop's own repository, so importing from it runs no sandbox-controlled
  configuration.
- **Delete guards integration.** `sandbox delete` and `remove` without
  `--force` refuse while a sandbox or escrow branch tip is not integrated into
  the user's repository, including when the sandbox's clone directory is gone;
  `--force` overrides. A chain re-created by `--re-sign` counts as integrated
  through the recorded `signed_from` tip. The escrow lives inside the sandbox's
  state directory, so deleting the sandbox deletes it.

## Consequences

- A fetch no longer adds refs to the user's repository, so the repository stays
  clean until the user integrates; the publish trap
  ([ADR 0006](0006-changes-pull-integrate.md)) is unchanged, because integrate
  still moves the branch.
- Reviewing before integrating is one command:
  `git -C "$(my-workshop changes fetch)" log -p @{upstream}..` — the same review
  on a repository the sandbox never controls and any host tool can open.
- The escrow is host-owned state under the sandbox's state directory, like
  `state.json` and the trusted definition, and every Git call against it uses
  the existing host-Git helpers.
- The host still never runs Git with the sandbox's clone as the repository
  (ADR 0001 unchanged): the escrow is a separate repository, never the clone.
- Checking out agent content runs filters from the user's global Git
  configuration (Git LFS's smudge filter selected by an in-tree
  `.gitattributes`, for example), the same exposure as integrating the commits
  into the user's checkout. The escrow's own config disables hooks and the
  filesystem monitor, so the user's global hooks never run in it.
- A clone of a large repository on another filesystem copies the objects once,
  because hardlinks are impossible; on the same filesystem it costs no extra
  disk.
- The delete check is stricter than "fetched": it reads the sandbox's branches
  inside the workshop and the escrow's branches on the host, so a branch the
  agent deleted after a fetch still counts, and it refuses fetched but
  unintegrated side branches the old check accepted. A refusal names each
  branch and the exact command; `--force` still works.
- Refs that earlier versions wrote under `refs/remotes/sandbox/` stay in the
  user's repository. my-workshop no longer reads or writes them for
  integration, but they still count as integrated for delete; delete them with
  `git update-ref -d` when they are no longer needed.

## Alternatives considered

- **Keep the namespace** (go on landing under `refs/remotes/sandbox/`):
  rejected. It pollutes the user's repository with refs for work that may never
  be integrated, accumulates until the user deletes them by hand, and gives
  review no working tree.
- **Borrow the user's objects with `objects/info/alternates`** into the user's
  repository: rejected. Garbage collection or a prune in the user's repository
  can then delete objects the escrow references and corrupt it.
- **Copy the repository in full**: rejected as unnecessary disk; `clone
  --local` already hardlinks the objects when it can, and the one-time copy on
  another filesystem is documented.
- **Let the escrow outlive the sandbox**: rejected. It would grow storage
  without bound for sandboxes the user no longer has; the delete-time
  integration guard is the safety net instead.
