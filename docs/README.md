# Documentation

`my-workshop` adds personal configuration to Workshop and launches it. Start
with the [repository README](../README.md) for installation and a first run.
These pages describe the implementation in this repository, including its
current limitations.

## Using my-workshop

| Page | Purpose |
| --- | --- |
| [Sandboxes](sandboxes.md) | How to launch, enter, inspect, and remove the current branch's sandbox; how to fetch a sandbox's work into its escrow, review it there with `changes exec`, and pull it with or without fetching again; how to create, list, switch, push to, move working-tree state with, and delete sandboxes explicitly; and how to recover from their failures. |
| [Usage and recovery](usage.md) | The runtime behavior the commands share: provisioning, copies and connections, hostname selection, and failure recovery. |
| [Configuration reference](configuration.md) | Additions lookup, supported syntax and fields, base selection, and additive YAML editing. |

## Developing my-workshop

| Page | Purpose |
| --- | --- |
| [Development guide](development.md) | Package boundaries, commands, testing seams, and proposing and delivering features. |
| [Vision](VISION.md) | Stable product promise, desired experience, principles, and boundaries. This is direction, not current-feature documentation. |

## Maintaining this documentation

Keep this small, flat set organized by purpose rather than by individual feature:

- Installation and first-run instructions belong in the repository README.
- User procedures, CLI behavior, failure states, and recovery belong in
  `sandboxes.md` for sandboxes and in `usage.md` for the runtime behavior the
  commands share.
- Configuration syntax, precedence, and merge rules belong in
  `configuration.md`.
- Contributor instructions and the current code structure belong in
  `development.md`.
- Strategic direction belongs in `VISION.md`; change it only after an explicit
  product decision, not to justify an implementation after the fact.

Update the existing owning page first. Add a page only when no existing page
can usefully cover the subject, and link it here. User-facing behavior is
written once in the user pages and linked from contributor material.

The [Change Compass skills](../.agents/skills/README.md) use this index to find
durable documentation. Active `SPEC.md`, `PLAN.md`, and `EPIC.md` files are
temporary planning artifacts, not a second documentation set. Durable
architectural decisions belong in `docs/adr/` when needed, using the skills'
ADR format. The recorded ADRs are listed there:
[`adr/`](adr/0001-isolated-sandbox-clones.md) currently holds
[ADR 0001: Sandboxes are isolated clones with host-side state](adr/0001-isolated-sandbox-clones.md),
[ADR 0002: Sandbox commits reach the host as verified bundles](adr/0002-verified-bundle-fetch.md),
[ADR 0003: Host commits reach a sandbox as bundles and move its base](adr/0003-host-commits-pushed-as-bundles.md),
and
[ADR 0004: Untracked files cross the boundary as single-commit bundles](adr/0004-untracked-files-as-single-commit-bundles.md).

[ADR 0005: Per-branch sandboxes with branch-derived default
resolution](adr/0005-per-branch-sandboxes.md) records the per-branch
porcelain (`launch`, `shell`, `info`, `remove`), the branch↔sandbox mapping,
and the default-resolution order.

[ADR 0006: `changes pull` integrates fast-forward-only, with a guarded
reset](adr/0006-changes-pull-integrate.md) records the integrate step of the
`changes` transfer family, the fast-forward-only rule, and the exact guard set
of the `--force` reset.

[ADR 0007: Working-tree state crosses the boundary as verified
patches](adr/0007-working-state-as-verified-patches.md) records the staged/
unstaged patch transport and its enforcement, and supersedes ADR 0004's CLI
separation bullet (`--untracked` → `--paths`).

[ADR 0008: `changes pull --re-sign` re-creates agent commits under the user's
signature](adr/0008-changes-pull-re-sign.md) records the re-sign integrate
mode, its key and applicability preflights, and its guard.

[ADR 0009: Fetched sandbox work lands in a per-sandbox escrow
repository](adr/0009-escrow-repository.md) records the escrow the verified
fetch lands in, the `changes fetch` command, integrate importing from the
escrow, and the delete-time integration guard; it supersedes in part ADRs
0002, 0006, and 0008.

[ADR 0010: The working state is captured at
fetch](adr/0010-working-state-captured-at-fetch.md) records that the pull's
working-state step applies the snapshot a fetch captured and recorded, not a
second read of the sandbox.

[ADR 0011: `changes pull --no-fetch` integrates the escrow as last
fetched](adr/0011-pull-no-fetch.md) records the fetch-free pull, the
`integrated_tip` state field, and its place in the `--force` guard.

[ADR 0012: `changes exec` reviews the escrow with any host
tool](adr/0012-changes-exec.md) records the host-side review command, its
read-only freshness fingerprint, and its advisory trust model.
