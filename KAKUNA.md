# kakuna

kakuna is a fork of [Cocoon](https://github.com/haileyok/cocoon) held to the reference PDS by
[ditto](https://github.com/socialdept/ditto). Upstream moves fast, so every change here has to survive a rebase onto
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
6. **One commit per fix, on top of upstream.** `main` follows upstream exactly. Work lives on `feature/ditto` as a stack
   of commits, each named for what it fixes and each removing its own `.ditto.yml` entries. The stack is rebased onto
   upstream, never merged, so each fix stays one commit that can be read, dropped or sent upstream.
7. **Upstream files stay as they are.** The README, AGENTS.md, docs, compose files and Dockerfile are upstream's. The
   fork's own material lives in new files: this one, `CLAUDE.md` and `.ditto.yml`. The Dockerfile's
   `COPY ./.ditto.yml /` line is the one exception.
8. **Dependencies stay as they are.** A new Go module is added only when a fix needs one.
9. **Clear bug fixes are offered upstream.** Once Cocoon merges a fix, our commit for it is dropped. Opening a pull
   request on Cocoon is Miguel's call each time.

## Syncing with upstream

```sh
git fetch upstream
git switch main && git merge --ff-only upstream/main
git switch feature/ditto && git rebase main
```

Conflicts should only come from hooks. Resolve them, then check every touch point with `grep -rn '// kakuna'`.

```sh
docker build -t kakuna:dev .
bun ~/Developer/ditto/src/cli.ts ci cocoon --image kakuna:dev
```

A run that exits 0 means the fork still holds. An `xpass` means upstream fixed something we expected to fail: drop
our commit for it, if there is one, and its `.ditto.yml` entry.

## Known results

`.ditto.yml` lists every scenario kakuna still fails, with the reason. A fix removes its entries in the same commit, so
the file is always the list of what is left.
