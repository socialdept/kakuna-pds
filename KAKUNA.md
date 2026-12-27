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
   one `s.kakunaRoutes()` call, and our tables through one `s.kakunaMigrate()` call at the end of `Migrate`.
5. **No drive-by changes to upstream code.** No reformatting, renaming, reordering, comment fixes or import cleanup.
   Every changed line is a line that can conflict.
6. **`main` is ours, and one fix is one commit on it.** `main` is the default branch and releases are tagged from it.
   It is never rebased or force-pushed. Work happens on `feature/*` or `bug/*` branches and lands on `main` as one
   squashed commit per fix, named for what it fixes and removing its own `.ditto.yml` entries. A single commit can be
   read, reverted or sent upstream on its own.
7. **Upstream files stay as they are.** AGENTS.md, `docs/agents.md`, `docs/spaces.md`, Cocoon's
   `docker-compose*.yaml` files, Caddyfiles and the root Dockerfile are upstream's. The README is the one exception:
   it describes kakuna, so a sync keeps kakuna's README when the two conflict, and carries over anything an operator
   needs from Cocoon's into `docs/`. The fork's own material lives in new
   files: this one, `CLAUDE.md`, `.ditto.yml`, the operator docs under `docs/`, and how kakuna is built and deployed:
   `kakuna.Dockerfile`, `compose.yaml`, `compose.postgres.yaml`, `kakuna.Caddyfile`, the image workflow
   `.github/workflows/kakuna-image.yml` (Cocoon's `docker-image.yml` runs only in Cocoon's repo), the tests split across
   jobs in `.github/workflows/kakuna-go-test.yml` with the test times it balances them by in
   `.github/kakuna-test-times.txt` (Cocoon's `go-test.yml` runs only in Cocoon's repo), the starter kit's conformance suite run against the image
   `.github/workflows/kakuna-conformance.yml` with its server in `kakuna-dev/conformance`, the lexicon check
   `.github/workflows/kakuna-lexicons.yml` and the Tangled mirror `.github/workflows/kakuna-tangled-mirror.yml`, plus
   its lexicons in
   `lexicons-src` and the JSON it emits into `lexicons/garden`. The starter kit's pages live in their own repo,
   socialdept/kakuna-frontend, and the image builds them at the tag `FRONTEND_VERSION` names. A change upstream makes to
   its own Dockerfile or compose files is not picked up by kakuna's, so a sync checks them for anything kakuna's should
   copy.
8. **Dependencies stay as they are.** A new Go module is added only when a fix needs one.
9. **Our settings start with `KAKUNA_`.** Every environment variable the fork adds is named `KAKUNA_<NAME>`, so it
   never collides with a `COCOON_` one and it is clear which settings upstream does not know. Our code reads them
   itself, so `cmd/cocoon/main.go` and the server's config stay upstream's. Each one is listed in
   `docs/getting-started/configuration.md`. The one exception is branding: the account and OAuth pages read the
   reference PDS's own names (`PDS_SERVICE_NAME`, `PDS_LOGO_URL`, `PDS_*_COLOR` and the rest), so a host that brands a
   reference PDS brands kakuna with the same settings.
10. **Our data can be exported to the reference PDS.** kakuna keeps Cocoon's structures and its own, and does not bend
   a feature or a table to match the reference. What it must do is keep every detail the reference PDS stores for the
   same data, so a whole kakuna PDS can one day be dumped in the reference's shape with nothing lost. A table or
   column the fork adds names, in its comment, the reference table and column it maps to, and says how when the shape
   differs.
11. **Clear bug fixes are offered upstream.** The fix's commit is cherry-picked onto a branch from `upstream/main`.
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

Conflicts should only come from hooks. Resolve them, then check every touch point with `grep -rn '// kakuna'`. If the
merge changed Cocoon's `Dockerfile`, `docker-compose*.yaml` or `Caddyfile*`, carry what applies over to kakuna's own.
`git diff upstream/main...main` shows everything the fork changes at any time.

```sh
docker build -f kakuna-dev/Dockerfile -t kakuna:dev .
bun ~/Developer/ditto/src/cli.ts ci cocoon --image kakuna:dev --env KAKUNA_DEV_MODE=true \
  --env KAKUNA_MOD_SERVICE_URL=https://ozone.ditto.test --env KAKUNA_MOD_SERVICE_DID=did:web:ozone.ditto.test \
  --env KAKUNA_REPORT_SERVICE_URL=https://reports.ditto.test --env KAKUNA_REPORT_SERVICE_DID=did:web:reports.ditto.test \
  --services ozone --services reports
```

The moderation and report settings point at ditto's stand-ins for those services, and `--services` tells ditto the
build is set up with them, which Cocoon's candidate file cannot say.

A run that exits 0 means the fork still holds, and the sync branch is merged into `main` without squashing, so the
upstream history stays intact. An `xpass` means upstream fixed something we expected to fail: remove its
`.ditto.yml` entry, and our code for it if there is any, on the sync branch.

## Operator docs

What an operator needs to run kakuna is in `docs/`, starting at [the introduction](docs/introduction.md). A change
that adds a setting or changes how the PDS is run updates its page there in the same commit.

## Schema migrations

kakuna's ordered migrations are in `server/kakuna_schema.go`, recorded in `kakuna_schema_migrations`. They are for
changes AutoMigrate cannot make to kakuna's tables: renames, backfills and drops. A new one goes at the end of
`kakunaMigrations` with the next version, and a released one is never edited. They run after AutoMigrate, so for a
rename the new field goes on the model, and the migration copies the old column into it and drops the old column with
`ALTER TABLE ... DROP COLUMN`.

## Development mode

With `KAKUNA_DEV_MODE=true`, outbound requests may reach private and loopback addresses, `atproto-proxy` service
endpoints may use plain `http`, OAuth clients may use `http` and hostnames such as `.test`, and lexicons may be fetched
from any port. ditto's stub services live on a private Docker network over `http`, so ditto runs need it.

## Development image

`kakuna-dev/Dockerfile` builds the image ditto runs. It is `kakuna.Dockerfile` plus `.ditto.yml` and a movable wall
clock, for ditto's scenarios that need time to pass, such as token and session lifetimes. Never deploy it.

Go reads the clock straight from the kernel, so libfaketime cannot move it, and Cocoon calls `time.Now` in too many
places to hook. The development build adds `kakuna-dev/kakuna_clock.go` to the Go standard library's `time` package
and one line to `time.Now`, which adds the offset from `KAKUNA_CLOCK_FILE`. The build stops if a Go upgrade moves the
line it goes after. Only the wall clock moves, so timers keep real time. The image sets `KAKUNA_CLOCK_FILE` to
`/clock/candidate` and carries the `ditto.clock` label that tells ditto it can move it.

## Record lexicons

`server/kakuna_lexicons` holds the lexicons records are validated against: the reference PDS's own set, every lexicon
its `packages/pds/lexicons.json` names, as the reference built them. Nobody edits them by hand. When ditto's pinned
reference image moves, rewrite them for the `@atproto/pds` version that image runs:

```sh
go run ./kakuna-dev/lexicons --ref @atproto/pds@0.7.1
```

It checks every file against the CID the reference pins and records the tag in `server/kakuna_lexicons.lock.json`.
`TestKakunaLexiconsMatchTheLock` checks the same offline, and `.github/workflows/kakuna-lexicons.yml` fetches the set
again weekly.

## Known results

`.ditto.yml` lists every scenario kakuna still fails, with the reason. A fix removes its entries in the same commit, so
the file is always the list of what is left.
