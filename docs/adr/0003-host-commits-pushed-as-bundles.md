# ADR 0003: Host commits reach a sandbox as bundles and move its base

- Status: Accepted
- Date: 2026-11-06

## Context

A sandbox is an untrusted clone ([ADR 0001](0001-isolated-sandbox-clones.md)),
while the host repository and the state directory are trusted. Fetch moves
commits from the sandbox into the host as verified bundles
([ADR 0002](0002-verified-bundle-fetch.md)). The opposite direction is also
needed: after merging other work into `main` on the host, the developer must
hand the new commits to an agent that is already working in a sandbox, so the
agent can rebase or merge with normal Git inside its workshop.

The same trust asymmetry applies in reverse. Everything on the host side of a
push is trusted: the host repository supplies the commits, and the sandbox
receives them. Everything inside the sandbox is untrusted, so nothing
sandbox-controlled may run on the host, and the sandbox cannot be trusted to
report what it received.

Git also refuses to lose a recorded base silently: a fetch rejects any branch
that drops or rewrites the sandbox's base. Once the host hands the sandbox new
commits on the ref the sandbox was created from, that recorded base would
otherwise reject exactly the work the push was meant to enable.

## Decision

- **Transport.** Host commits enter a sandbox only as a `git bundle` created
  from the trusted host repository and received by Git *inside* the workshop,
  into `refs/remotes/host/*`. The bundle is streamed into
  `workshop exec` stdin; a constant script inside the workshop saves it to a
  temporary file and runs `git fetch` from it. Only that namespace and the
  objects it needs move; the sandbox's `HEAD`, local branches, index, and
  working tree are untouched. Because data flows from trusted to untrusted,
  the host needs no quarantine and no `fsck` on this path: if the sandbox lies
  about success, only the sandbox's own later fetches are affected.
- **Base moving rule.** `sandbox create` records the host ref that `--from`
  named (the *base ref*): a local branch or a remote-tracking ref. Only a push
  of that ref moves the trusted base to the pushed tip. After that, every
  branch must contain the new base, so the fetch rule and its incremental
  bundle exclusions follow automatically: the base is the commit the sandbox
  demonstrably received.
- **Delete safety.** The tips of pushed refs are recorded in the state
  directory next to the fetched tips, and `sandbox delete` without `--force`
  counts a sandbox branch that only points at recorded pushed tips, the base,
  or fetched tips as having nothing unfetched.

## Consequences

- Branches that predate a base move must be rebased or merged before the next
  fetch. Fetch before pushing when that matters; the fetch rejection names
  `host/REF` as the target.
- Pushed tips are recorded only after Git inside the workshop reports success,
  so a failure leaves the recorded base and pushed tips unchanged.
- Transfer cost is proportional to the host's changes since the base, as for
  fetch. The bundle's exclusions never contain a pushed tip in their history:
  `git bundle create` silently omits a ref whose tip is reachable from an
  exclusion, so such exclusions are dropped and the bundle grows instead.
- `refs/remotes/host/*` is never pruned; pushed refs accumulate until the
  developer deletes them inside the sandbox.

## Alternatives considered

- **`git push <clone path>`**: rejected because it runs the sandbox's
  `receive-pack` hooks and configuration on the host.
- **Writing objects or refs into the clone's `.git` from the host**: rejected
  because it is host Git, or equivalent file access, against an untrusted
  repository.
- **Sending a full bundle every time**: rejected because cost would be
  proportional to the repository size rather than to the host's changes since
  the base.
- **A per-branch ratchet, or accepting any recorded base**: rejected because
  these cannot tell a branch that has not been rebased yet from one that was
  rebased and then dropped pushed commits, so the check would no longer detect
  rewrites of host-supplied history.
- **Moving the base on any pushed ref**: rejected because unrelated
  reference branches would invalidate all sandbox work.
