# ADR 0004: Untracked files cross the boundary as single-commit bundles

- Status: Accepted
- Date: 2026-11-06

## Context

Sandboxes transfer commits as verified bundles ([ADR 0002](0002-verified-bundle-fetch.md),
[ADR 0003](0003-host-commits-pushed-as-bundles.md)), but specs, change plans,
and an agent's notes live as untracked files, and the only way to move them
was to commit them — polluting history on both sides. A developer needs to
move untracked files between the host checkout and a sandbox in both
directions without staging, committing, or touching any ref or index entry.

A sandbox is untrusted after its first launch ([ADR 0001](0001-isolated-sandbox-clones.md)),
so everything coming out of it is untrusted data, exactly like fetched
commits. Files the host writes from sandbox data must not escape the
repository, must not overwrite tracked files or Workshop configuration, and
must not be written through symbolic links.

## Decision

- **Transport.** Each transfer is a Git bundle whose only ref,
  `refs/heads/untracked`, points at a single root commit holding exactly the
  selected files. The sender builds that commit in a scratch bare repository
  with a temporary index: it lists the selected files with
  `git ls-files --others --exclude-standard` (literal pathspecs, relative to
  the repository top level), hashes them with `hash-object --no-filters`,
  builds the tree with `update-index --index-info` and `write-tree`, and
  creates the commit with `commit-tree`. Neither side's real index or refs is
  ever touched. The receiver reads the bundle into another scratch repository
  and writes the files itself; Git's checkout machinery is not used, because
  it could write the receiver's index, remove directories in the way, or fail
  part-way through.
- **Verification on the host.** A bundle a sandbox sent is fetched into a
  scratch quarantine repository with **no alternates**, so it must be
  self-contained and cannot read the host's objects, and `git fsck --strict`
  runs there. The host then lists the commit's tree with `ls-tree -r` and
  validates every entry against the host working tree before writing
  anything.
- **Host write rules.** my-workshop writes host files itself, as regular
  files only:
  - unsafe paths are refused (empty, `.`, `..`, or `.git` components in any
    letter case, or control characters);
  - Workshop definition and additions paths are refused (`workshop.yaml`,
    `.workshop.lock`, `.workshop`, anything under `.workshop/`, and any file
    named `workshop.my.yaml`), so a sandbox cannot plant configuration a
    later my-workshop run on the host would trust;
  - symbolic links and submodule entries are refused, as is any other
    non-regular entry;
  - a path tracked in the host repository is refused, whatever `--force`
    says;
  - a parent path that is an existing symbolic link or non-directory is
    refused, and the target itself must be absent or a regular file;
  - an existing regular file with the same content and executable bit is
    reported as `unchanged` and not rewritten; one with a difference is
    refused unless `--force` overwrites it;
  - validation completes before the first write: a refusal lists every
    refused path and writes nothing.
  Files are written to a temporary file in the target directory and renamed
  onto the target, with mode `0644` or `0755` when the sender's file was
  executable.
- **Receive rules inside the sandbox.** The sandbox applies the same rules
  through a constant receive script: every path is checked (tracked, blocked
  by a symbolic link or non-regular file, new, unchanged, differing) before
  anything is written, then the accepted files are written with
  `cat-file blob` and a rename, and the script prints one state per path plus
  a verdict. A refusal changes nothing in the sandbox. The host checks the
  script's answer for internal consistency; anything unexpected fails
  without claiming success.
- **CLI separation from branch transfers.** `--untracked` is a separator, not
  a flag: positional arguments before it are the sandbox name (and branch
  names for a plain push), positional arguments after it are paths. An
  untracked transfer never combines with a branch transfer, so the
  all-or-nothing ref transaction, the base-commit rule, and the recorded
  `last_fetch` state stay exclusively about commits. *(Superseded by ADR 0007:
  `--untracked` was absorbed into the default working-state step, with
  `--paths PATH...` as this file-only transfer's spelling and
  `--commits-only` as the pull-side escape. The transport itself is
  unchanged.)*

## Consequences

- No persisted state changes: nothing about an untracked transfer is
  recorded in `state.json` or reported by `my-workshop status`. Re-running a
  transfer with unchanged files is harmless (`unchanged` everywhere).
- Untracked files a sandbox received still make `sandbox delete` without
  `--force` refuse, because the delete check looks at the working tree.
- Refusals are all or nothing on both sides, and the refusal lists every
  refused path, so a developer can rename, remove, or `--force` each one.
- Files are written with mode `0644`/`0755` only; other permission bits,
  ownership, and timestamps are not transferred.
- Ignored files are never selected, and untracked nested repositories on the
  sending side are skipped the way Git itself skips them.
- On push, the selected paths are passed to `workshop exec` as arguments, so
  a very large selection can exceed the argument limit; the transfer then
  fails with the delivery error, and naming fewer `PATH`s is the recovery.
- On fetch, an empty selection is only known after asking the sandbox, so a
  fetch contacts the workshop even when nothing is selected; a push with an
  empty selection contacts no workshop, because the host can list its own
  files first.

## Alternatives considered

- **A `tar` stream**: rejected because tar entries carry no object-level
  integrity checks, and the host would need a hardened tar reader to reject
  absolute paths, `..` components, device nodes, and links.
- **`git checkout-index`/`read-tree -u` into the receiver's tree**: rejected
  because it writes the receiver's index, can remove directories in the way
  with `--force`, and cannot validate every path before the first write.
- **Fetching untracked files as part of a normal branch fetch**: rejected
  because it would mix file transfer into the all-or-nothing ref transaction
  and the recorded `last_fetch` outcome.
- **Allowing Workshop definition and additions paths**: rejected because a
  sandbox could then plant configuration that a later `my-workshop` run on
  the host would trust.
