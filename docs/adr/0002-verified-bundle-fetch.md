# ADR 0002: Sandbox commits reach the host as verified bundles

- Status: Accepted
- Superseded in part by: [ADR 0009](0009-escrow-repository.md) (where fetched work lands)
- Date: 2026-11-06

## Context

A sandbox is an independent clone whose contents are under the agent's control
after its first launch ([ADR 0001](0001-isolated-sandbox-clones.md)). The host
must therefore never run Git with a sandbox as the repository, as its `.git`
directory, its path as a remote, or its Git configuration could execute on the
host: hooks configured by the sandbox run during fetch and push, `core.fsmonitor`
fires for read-only commands such as `git status`, and `upload-pack`/
`receive-pack` configuration affects `git fetch <path>` and `git push <path>`.

The developer still needs to move the agent's commits into the host repository,
in a way that treats everything coming out of the sandbox as untrusted data:
objects must pass Git's integrity checks, history that drops or rewrites the
commit the sandbox was created from (its base) must be rejected, and nothing on
the host may move except per-sandbox remote-tracking refs.

## Decision

- **Transport.** Commits leave a sandbox as a `git bundle` created by Git
  *inside* the workshop and streamed over `workshop exec` stdout. The host
  never runs Git against the clone, never uses it as a remote, and never reads
  its `.git`. That is ADR 0001's rule, applied to fetch. Everything the
  workshop prints is untrusted, including stderr, because the agent can
  replace any binary there; sandbox-provided text is printed with control
  characters replaced.
- **Verification on the host.**
  - The bundle is unpacked into a scratch quarantine repository that my-workshop
    creates in its own data directory, so it is trusted. It borrows the host's
    objects through `objects/info/alternates`, which satisfies the bundle's
    prerequisites.
  - The host then fetches from the quarantine with `fetch.fsckObjects` and
    `transfer.fsckObjects` forced by `-c`. Git before 2.46 skips `fsck` for
    bundle-file fetches, but not for repository fetches; every Git version runs
    `fsck` when fetching from a repository through `upload-pack`/`index-pack`.
    Unverified objects stay in the quarantine and are deleted with it.
  - Every branch must contain the recorded base commit, or nothing moves.
  - Ref updates are a single `git update-ref --stdin` transaction, so a fetch
    is all or nothing.
- **Namespace.** Fetched branches land at `refs/remotes/sandbox/<name>/<branch>`,
  with no tags and no pruning. A sandbox cannot make the host forget work it
  fetched before. A host remote literally named `sandbox` is refused because
  its remote-tracking refs (and `fetch --prune`) would collide.
- **Incremental bundles.** The bundle's exclusion is the base's *parents*, not
  the base. Branches that sit exactly at the base stay visible in the bundle,
  and a branch that dropped the base is either in the bundle (and rejected by
  the base check) or entirely pre-base history (and omitted). Previously
  fetched tips are not excluded: excluding them would drop unchanged branches
  from the bundle and make them look deleted.
- **Delete safety.** `sandbox delete` without `--force` asks the sandbox,
  from inside its workshop, for its branch tips and working-tree state. Every
  branch tip must be a commit the host already has that is an ancestor of (or
  equal to) the base or of a tip recorded by a previous successful fetch, and
  `git status --porcelain` must print nothing. The listing is untrusted; a
  lying sandbox can only cause its own work to be deleted.

## Consequences

- Fetch needs a `Ready` workshop and Git inside it; it never falls back to
  host-side Git.
- Rejected fetches can leave unreferenced objects in the host object store
  until `git gc` removes them.
- Namespace refs accumulate until the developer deletes them with
  `git update-ref -d`.
- Transfer cost is proportional to the work since the base, not the whole
  repository.
- The quarantine, the tmp directory, and the fetched-tip records live in the
  data directory, outside every clone.

## Alternatives considered

- **`git fetch <clone path>` or `git push` from the clone**: rejected because
  it runs `upload-pack` or hooks configured by the sandbox on the host.
- **Fetching the bundle file directly**: rejected because Git before 2.46 does
  not run `fsck` for bundle-file fetches, so malformed objects would be stored.
- **Requiring Git ≥ 2.46 on the host**: rejected because it excludes Ubuntu
  24.04 hosts, which ship Git 2.43.
- **Parsing the bundle and running `index-pack --fsck-objects` by hand**:
  rejected because it reimplements Git's connectivity checks.
- **Full bundles on every fetch**: rejected as the default because cost would
  be proportional to the repository size rather than to the work since the
  base.
- **Pruning namespace refs**: rejected because a sandbox could make the host
  forget work it fetched before.
