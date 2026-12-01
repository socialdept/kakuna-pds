# kakuna

kakuna is a fork of [Cocoon](https://github.com/haileyok/cocoon) held to the reference PDS by
[ditto](https://github.com/socialdept/ditto). Upstream moves fast, so every change here has to survive a merge of
it. These rules keep the fork small enough to carry.

## Rules

1. **Our code goes in our own files.** New logic lives in `kakuna_<area>.go` in the package it belongs to, with its
   tests in `kakuna_<area>_test.go`. Models go in `models/kakuna.go`. Upstream never touches these files, so they never
   conflict.
2. **Upstream files get hooks, not bodies.** Where behavior has to change, the upstream file gets one call into our
   code, marked with a `// kakuna` comment on that line. `grep -rn '// kakuna'` lists every place the fork touches
   upstream.
3. **A small fix may stay inline.** A fix of 5 lines or fewer in one place, inside one function, is edited in place and
   marked the same way. A hook around a two-line fix is harder to read than the fix.
4. **Busy upstream files get at most one hook each.** `server/server.go`, `server/repo.go`,
   `server/handle_oauth_token.go` and `models/models.go` change in most upstream releases. Routes are registered through
   one `s.kakunaRoutes(e)` call, and our tables through one entry in the `AutoMigrate` list.
5. **No drive-by changes to upstream code.** No reformatting, renaming, reordering, comment fixes or import cleanup.
   Every changed line is a line that can conflict.
6. **`main` is ours, and one fix is one commit on it.** `main` is the default branch and releases are tagged from it.
   It is never rebased or force-pushed. Work happens on `feature/*` or `bug/*` branches and lands on `main` as one
   squashed commit per fix, named for what it fixes and removing its own `.ditto.yml` entries. A single commit can be
   read, reverted or sent upstream on its own.
7. **Upstream files stay as they are.** The README, AGENTS.md, docs, compose files and Dockerfile are upstream's. The
   fork's own material lives in new files: this one, `CLAUDE.md` and `.ditto.yml`. The Dockerfile's
   `COPY ./.ditto.yml /` line is the one exception.
8. **Dependencies stay as they are.** A new Go module is added only when a fix needs one.
9. **Clear bug fixes are offered upstream.** The fix's commit is cherry-picked onto a branch from `upstream/main`.
   Once Cocoon merges it, the next sync brings in their version: keep theirs where the two conflict, and drop any
   leftover `// kakuna` marks for it. Opening a pull request on Cocoon is Miguel's call each time.

## Syncing with upstream

Cocoon is the `upstream` remote. A sync merges it into `main` on its own branch, so the merge is checked before it
lands.

```sh
git fetch upstream
git switch -c feature/sync-upstream main
git merge upstream/main
```

Conflicts should only come from hooks. Resolve them, then check every touch point with `grep -rn '// kakuna'`.
`git diff upstream/main...main` shows everything the fork changes at any time.

```sh
docker build -t kakuna:dev .
bun ~/Developer/ditto/src/cli.ts ci cocoon --image kakuna:dev
```

A run that exits 0 means the fork still holds, and the sync branch is merged into `main` without squashing, so the
upstream history stays intact. An `xpass` means upstream fixed something we expected to fail: remove its
`.ditto.yml` entry, and our code for it if there is any, on the sync branch.

## Known results

`.ditto.yml` lists every scenario kakuna still fails, with the reason. A fix removes its entries in the same commit, so
the file is always the list of what is left.
