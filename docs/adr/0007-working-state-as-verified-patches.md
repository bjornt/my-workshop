# ADR 0007: Working-tree state crosses the boundary as verified patches

- Status: Accepted
- Date: 2026-11-22
- Superseded in part by: [ADR 0010](0010-working-state-captured-at-fetch.md) (working state is captured and recorded at fetch time)

## Context

`changes pull` and `changes push` move commits, and `--untracked` moved
untracked files as single-commit bundles ([ADR
0004](0004-untracked-files-as-single-commit-bundles.md)). But an agent's
working tree also holds **staged edits** and **unstaged edits**, and the only
way to move those was to commit them — flattening the index and polluting
history. "Get me what the agent did" should bring the whole change, and
"hand the agent my WIP" should hand over everything uncommitted, without a
throwaway commit or a separate file-transfer command to remember.

A sandbox is untrusted after its first launch ([ADR
0001](0001-isolated-sandbox-clones.md)). Any patch it sends is hostile input:
it must land only after Git's own parse proves it carries no symbolic links,
submodule entries, or unsafe paths, and a mismatch must refuse with nothing
written.

## Decision

- **Transport.** Staged edits cross as `git diff --binary --cached` and
  unstaged edits as `git diff --binary`, streamed through `workshop exec` —
  `ExecTo` on pull (one stream per patch, so no framing is needed for an
  arbitrarily binary patch) and `ExecFrom` into a constant receive script on
  push. Untracked files keep the ADR 0004 single-commit bundle transport.
- **Pull enforcement.** Each non-empty patch is parsed twice by Git itself:
  `git apply --summary` yields the structural entries (create, delete, mode
  change, rename, copy), and `git apply --numstat` yields every touched path,
  including plain content edits. Every named path (create/delete/mode/rename/
  copy, source and target) is checked with the untracked `pathProblem` rule,
  and every structural mode with `modeProblem`; any `120000` (symbolic link)
  or `160000` (gitlink) mode is refused, as is any mode other than `100644` /
  `100755`. A rename or copy summary line carries no mode of its own, so its
  source's index mode is resolved on the host and refused when it is a
  symbolic link or gitlink. Any unrecognized summary line is refused (fail
  closed). Traversal and `.git` paths are refused by Git's own `git apply`
  checks. Then a single all-or-nothing `git apply` per patch — `--index` for
  the staged half so staging is preserved.
- **Idempotent retry.** Before applying, a patch that fails `--check` is
  probed with the matching `--reverse --check`: a match means the edit is
  already present, is reported as `already applied`, and counts as satisfied.
  Both patches of a pull are checked before either is applied, so a rejected
  pull writes nothing.
- **Push refusal inside the workshop.** The host builds both patches and
  streams them with the two byte counts as arguments and the raw concatenation
  of the patches on stdin. The receive script reads its stdin into a scratch
  file (`cat`) and splits it exactly with `head -c` / `tail -c` on the
  seekable file — deliberately not `head -c` on the pipe, which over-reads and
  corrupts binary framing — then runs `git apply --index --check` /
  `git apply --check` with the same reverse probe for both, and only then
  applies. A genuine mismatch prints the failing paths to stderr, writes
  nothing, and the host then skips the untracked half.
- **Composition.** A pull's working-state step runs only when the integrate
  step actually integrated (fast-forward, guarded reset, or already
  up-to-date); the undo line moves to the end of the report, after the state
  step, and is still printed when the state step fails afterward.
  `--commits-only` skips the step; `--paths PATH...` is the file-only spelling
  of the unchanged ADR 0004 transfer and never mixes with commits or diffs.
  A push runs the commit bundling first and the working-state step after it.
- **No persisted state.** A working-state transfer records nothing; only the
  fetch's own `last_fetch` and the commit push's recorded tips change, exactly
  as in ADR 0004.

This decision supersedes the *CLI separation from branch transfers* bullet of
ADR 0004: `--untracked` is gone (no alias), absorbed into the default
working-state step, with `--paths` as the scoped spelling and
`--commits-only` as the pull-side escape.

## Consequences

- The index survives the boundary: an edit staged on the sending side is
  staged on the receiving side, and an unstaged edit stays unstaged.
- Refusals are all or nothing per transport. On a pull both patches are
  checked before either is applied, and the untracked half then keeps its own
  rules; a later untracked refusal can therefore follow already-applied
  patches, and re-running with `--force` converges because applied patches are
  recognized instead of re-rejected.
- `--force` keeps two meanings on pull (guarded reset of a rewritten chain
  during integrate; overwrite-existing in the untracked half) and one on push
  (overwrite-existing in the untracked half). Patches never overwrite by
  force: a mismatch is always a refusal.
- A push that refuses the working-state patches writes nothing in the sandbox
  for the working state, but the commit push has already happened, because
  commits and working state are separate syncable steps.
- The path and mode rules are shared with ADR 0004, so a sandbox cannot plant
  a Workshop definition or additions file, a symbolic link, a submodule, or an
  unsafe path either as an untracked file or as a patch.
- A content edit of a tracked path is accepted without a mode line, because a
  structural create/delete/mode-change is where a fresh symbolic link or
  gitlink would appear; relocating an existing symbolic link via a crafted
  rename is still refused by the source-mode check.

## Alternatives considered

- **A `tar` stream**: rejected for the same reasons as in ADR 0004 — no
  object-level integrity, and the host would need a hardened tar reader.
- **Hand-rolled patch parsing**: rejected; the host relies on `git apply
  --summary` and `git apply --numstat` so Git's own patch parser decides what
  a patch does.
- **One combined `git diff` of staged plus unstaged**: rejected; it would
  flatten the index and could not preserve staging on the receiving side.
- **Two separate apply round-trips for a pull** (check/apply staged, then
  check/apply unstaged): rejected because a failure in the second patch would
  leave the first already applied with nothing to converge on; checking both
  first keeps the whole working-state step all-or-nothing.
- **Refusing an already-applied patch**: rejected; re-running after a partial
  failure (for example an untracked refusal after the patches landed) would
  never converge.
- **A framed stream split with `head -c` on the pipe**: rejected; GNU `head`
  over-reads a pipe and would corrupt the second patch. The byte counts travel
  as command arguments and the stream is split on a seekable scratch file
  instead.
