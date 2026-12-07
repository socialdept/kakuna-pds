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
7. **Upstream files stay as they are.** The README, AGENTS.md, docs, compose files and Dockerfile are upstream's. The
   fork's own material lives in new files: this one, `CLAUDE.md` and `.ditto.yml`. The Dockerfile's
   `COPY ./.ditto.yml /` line is the one exception.
8. **Dependencies stay as they are.** A new Go module is added only when a fix needs one.
9. **Our settings start with `KAKUNA_`.** Every environment variable the fork adds is named `KAKUNA_<NAME>`, so it
   never collides with a `COCOON_` one and it is clear which settings upstream does not know. Our code reads them
   itself, so `cmd/cocoon/main.go` and the server's config stay upstream's. Each one is listed under Configuration.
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

Conflicts should only come from hooks. Resolve them, then check every touch point with `grep -rn '// kakuna'`.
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

## Configuration

| Variable | Purpose |
| --- | --- |
| `KAKUNA_MAIL_WEBHOOK_URL` | Sends every email to this URL as a webhook in place of SMTP. |
| `KAKUNA_MAIL_WEBHOOK_SECRET` | Signs each webhook request. Required when the URL is set. |
| `KAKUNA_MOD_SERVICE_URL` | The moderation service (Ozone) the PDS trusts, like the reference's `PDS_MOD_SERVICE_URL`. Needs `KAKUNA_MOD_SERVICE_DID`. |
| `KAKUNA_MOD_SERVICE_DID` | The moderation service's DID. Its tokens can call the moderator admin methods, and `tools.ozone.*` calls go to it. |
| `KAKUNA_REPORT_SERVICE_URL` | Where `com.atproto.moderation.createReport` goes, like `PDS_REPORT_SERVICE_URL`. Defaults to the moderation service. Needs `KAKUNA_REPORT_SERVICE_DID`. |
| `KAKUNA_REPORT_SERVICE_DID` | The report service's DID. |
| `KAKUNA_RATE_LIMITS_ENABLED` | Turns on the reference's rate limits, like `PDS_RATE_LIMITS_ENABLED`. Off by default. See Rate limits. |
| `KAKUNA_RATE_LIMIT_BYPASS_KEY` | A request with this value in its `x-ratelimit-bypass` header is not limited, like `PDS_RATE_LIMIT_BYPASS_KEY`. |
| `KAKUNA_RATE_LIMIT_BYPASS_IPS` | Comma-separated addresses that are not limited, like `PDS_RATE_LIMIT_BYPASS_IPS`. A CIDR range counts as its first address only, as in the reference. |
| `KAKUNA_DISABLE_IP_RATE_LIMITS` | Turns off the limits keyed by address alone, like `PDS_DISABLE_IP_RATE_LIMITS`. |
| `KAKUNA_TRUSTED_PROXIES` | Comma-separated proxies trusted to give the client address in `X-Forwarded-For`, like `PDS_TRUSTED_PROXIES`: addresses, CIDR ranges and the `loopback`, `linklocal` and `uniquelocal` presets. Defaults to the three presets, plus the bypass addresses when limits are on. |
| `KAKUNA_DEV_MODE` | Development mode for local and test networks, like the reference's `PDS_DEV_MODE`. Never in production. |
| `KAKUNA_CLOCK_FILE` | A file holding `+<seconds>` to move the wall clock forward by. Only in the development image, and only with `KAKUNA_DEV_MODE` on. |
| `KAKUNA_SHUTDOWN_TIMEOUT` | Seconds a stop may take before what is left is closed. Defaults to 8, inside Docker's default 10 seconds before it kills the process. See Startup and shutdown. |
| `KAKUNA_BACKUP_PASSWORD` | Encrypts each S3 backup with this password (AES-256). Unset, backups are not encrypted. See Backups. |
| `KAKUNA_STATE_DIR` | Where the PDS keeps `nonce.secret` and `last-backup.txt`. Defaults to the directory holding the SQLite database. Set it to a path on a volume with PostgreSQL. See State files. |

### Rate limits

With `KAKUNA_RATE_LIMITS_ENABLED=true`, kakuna applies the reference PDS's limits. Counts are kept in memory, so they
reset when the PDS restarts and are not shared between instances. A call over a limit is answered 429
`RateLimitExceeded` with `Retry-After`, and limited calls carry `RateLimit-Limit`, `-Remaining`, `-Reset` and `-Policy`.

| Limit | Window | Points | Counted by |
| --- | --- | --- | --- |
| Every XRPC call except `sync.getRepo` | 5 min | 3000 | address |
| `sync.getRepo` | 5 min | 6000 | address |
| `createSession` | 5 min, 1 day | 30, 300 | identifier and address |
| `createAccount` | 5 min | 100 | address |
| `requestPasswordReset` | 1 hour, 1 day | 15, 50 | address |
| `resetPassword`, `server.deleteAccount` | 5 min | 50 | address |
| `identity.updateHandle` | 5 min, 1 day | 10, 50 | account |
| `requestAccountDelete`, `requestEmailConfirmation`, `requestEmailUpdate` | 1 hour, 1 day | 5, 15 | account |
| `repo.uploadBlob` | 1 day | 1000 | account |
| Repo writes, shared | 1 hour, 1 day | 5000, 35000 | account. A create costs 3, an update 2, a delete 1 |
| Space and memberspace writes, shared | 1 hour, 1 day | 5000, 35000 | account, the same costs |
| OAuth sign-in | 5 min, 1 day | 25, 50 | identifier and address |
| OAuth sign-in | 5 min | 100 | address |
| OAuth PAR, client that authenticates | 5 min | 3000 | client |
| OAuth PAR, public client | 5 min | 50 | client and address |

The client address comes from `X-Forwarded-For` only when the request arrives from a trusted proxy, set by
`KAKUNA_TRUSTED_PROXIES`. This applies with limits off too.

### Live settings

Some settings can change while the PDS runs, through two admin methods behind the admin password. The environment stays
the source of truth: write the new values to the PDS's environment, then send the same names and values to
`garden.kakuna.admin.updateSettings`, so a restart comes back with what was applied.

```sh
curl -u admin:$COCOON_ADMIN_PASSWORD https://pds.example.com/xrpc/garden.kakuna.admin.updateSettings \
  -H 'Content-Type: application/json' -d '{"settings":{"COCOON_REQUIRE_INVITE":"false"}}'
```

| Method | What it does |
| --- | --- |
| `garden.kakuna.admin.getSettings` | Answers `settings`, each one by its environment name, and `secretsSet`, the secret settings that have a value. Secret values are never answered. |
| `garden.kakuna.admin.updateSettings` | Takes `settings`, a map of environment names to values, and leaves the rest as they are. An empty value unsets a setting, as an empty variable does. Every value is checked first, and when one is refused (400 `InvalidRequest`) nothing changes. Answers like `getSettings`. |

These can change: `COCOON_REQUIRE_INVITE`, `COCOON_BLOB_UPLOAD_LIMIT`, `COCOON_CONTACT_EMAIL`, `COCOON_RELAYS` (a relay
that is added is asked to crawl), `COCOON_HANDLE_DOMAINS` (existing handles stay), `COCOON_AGENT_PRINCIPALS`,
`COCOON_AGENTS_PER_HOUR`, `COCOON_FALLBACK_PROXY`, `KAKUNA_RATE_LIMITS_ENABLED`, `KAKUNA_RATE_LIMIT_BYPASS_KEY`,
`KAKUNA_RATE_LIMIT_BYPASS_IPS` and `KAKUNA_DISABLE_IP_RATE_LIMITS` (counts carry over), `KAKUNA_MOD_SERVICE_*`, `KAKUNA_REPORT_SERVICE_*` and `KAKUNA_MAIL_WEBHOOK_*`. Any other
name is refused. The rest are read once at startup and need a restart.

An update waits for the requests in progress to finish, and requests that arrive meanwhile wait for the update, so a
request sees the old values or the new ones and never a mix. A slow request, such as a large blob upload, holds the
update up until it ends. Firehose subscriptions do not.

### Startup and shutdown

kakuna refuses to start when a migration fails, as the reference does, so the process exits with the error and a
supervisor shows it failing to start. `/xrpc/_health` runs `select 1` against the database and answers 503
`Service Unavailable` when it fails.

On SIGTERM or SIGINT, which `docker stop` and systemd send, kakuna stops accepting connections, lets the requests in
progress finish, sends every firehose subscriber a close frame (1001, going away) and waits for the background
workers. Whatever is still running after `KAKUNA_SHUTDOWN_TIMEOUT` is closed. A second signal stops the process at once.
A deployment that lets requests run longer, such as large blob uploads, should raise both the timeout and the time its
supervisor waits before killing the process (`docker stop -t`, `stop_grace_period` in Compose).

### Backups

Backups are Cocoon's hourly S3 backups, set up as its README describes (`COCOON_S3_BACKUPS_ENABLED` and the
`COCOON_S3_*` settings, SQLite only). kakuna changes what each one uploads: `cocoon-backup-<time>.zip`, holding the
database (`cocoon.db`, copied with `VACUUM INTO`) and the two key files, `rotation.key` and `jwk.key`, read from
`COCOON_ROTATION_KEY_PATH` and `COCOON_JWK_PATH`. The rotation key controls every did:plc the PDS created, so a backup
without it cannot fully restore the PDS. A key file that cannot be read is left out and logged.

With `KAKUNA_BACKUP_PASSWORD` set, every file in the zip is encrypted with AES-256 (the WinZip AES format). 7-Zip,
Keka and `bsdtar` open it. macOS's Archive Utility and `unzip` cannot. Keep the password outside the PDS, since a lost
password makes every backup unreadable.

The zip is built on disk and streamed to S3, and a run that starts while the last one is still going is skipped.
Backups are never deleted: set a lifecycle rule on the bucket to expire old ones.

A failed backup is logged and counted in the `kakuna_backup_failures_total` metric. When the last one finished is
kept in `last-backup.txt` (see State files), exported as `kakuna_backup_last_success_timestamp_seconds`, and reported
by `/xrpc/_health` while backups are on:

```json
{"version": "cocoon dev", "backup": {"lastSuccess": "2026-12-05T18:00:02Z", "stale": false}}
```

`stale` is true when no backup has finished in the last 2 hours. The health check still answers 200, so a supervisor
does not restart a PDS that is otherwise fine. Alert on `stale`, or on the metric.

To restore, stop the PDS, unpack the zip, copy `cocoon.db` to `COCOON_DB_NAME`, delete the `-wal` and `-shm` files
beside it, copy the key files to their paths and start the PDS. A test (`TestKakunaBackupRestores`) backs up, deletes
the database, restores it from the zip and checks the repo export and its blob match.

Blobs stored in S3 (`COCOON_S3_BLOBSTORE_ENABLED`) are not in the zip. Turn on versioning for that bucket so a restore
can find blobs deleted after the backup was taken. PostgreSQL databases are not backed up, as in Cocoon: use
`pg_dump` or the database host's backups, and copy the key files yourself.

### State files

Cocoon keeps `nonce.secret`, which signs OAuth DPoP nonces, and `last-backup.txt` in its working directory, which is
the container's root in its image, so a recreated container loses both. kakuna keeps them in `KAKUNA_STATE_DIR`, by
default the directory holding the SQLite database, which the compose files already keep on a volume. A copy left in
the working directory by an older version is moved there at startup. `nonce.secret` is written readable by its owner
only.

### Disk space

Deleting an account deletes its blobs' bytes along with the rows. Once a day, starting 10 minutes after startup, a
sweep deletes:

- blob bytes whose blob is gone, which older versions left behind when an account was deleted
- blobs no record or space record uses, a day after they were uploaded, after checking the account's records
- with `COCOON_S3_BLOBSTORE_ENABLED`, S3 objects under `blobs/` that no blob names, once they are an hour old. That
  covers deleted accounts, blobs no longer used and uploads whose database write failed.

Each run logs what it deleted (`swept blobs`).

Repo blocks that no longer belong to a repo's current state are not swept. Cocoon's `gc-repos` command deletes them.
It has to run with the PDS stopped, and it is a dry run unless given `--confirm`:

```sh
docker compose stop cocoon
docker compose run --rm cocoon /cocoon gc-repos --dids did:plc:abc,did:plc:def --confirm
```

SQLite reuses the space freed by deletions for new data, and the file does not shrink. To return the space to the
disk, run `VACUUM` on the database with the PDS stopped, using the `sqlite3` tool on the host (the image does not
include it). It needs free space about the size of the database.

### Upgrades

To upgrade a PDS:

1. Stop it (`docker compose stop cocoon`).
2. Copy the data directory: the database with its `-wal` and `-shm` files, and the key files. With PostgreSQL, take a
   `pg_dump`.
3. Pull or build the new version and start it.
4. Check that `/xrpc/_health` answers 200 and that the log shows no migration error.

kakuna refuses to start when a migration fails, so a failed upgrade shows as a PDS that does not come up, with the
error in its log. Each of kakuna's own migrations runs in a transaction, so a failed one leaves its tables as they
were, and the next start tries it again. Cocoon's tables are changed by GORM's AutoMigrate, which only adds tables,
columns and indexes and is not versioned.

Downgrades are not supported. A database that a newer kakuna has migrated makes an older one refuse to start, with an
error naming both schema versions. To go back, restore the copy taken before the upgrade.

kakuna's ordered migrations are in `server/kakuna_schema.go`, recorded in `kakuna_schema_migrations`. They are for
changes AutoMigrate cannot make to kakuna's tables: renames, backfills and drops. A new one goes at the end of
`kakunaMigrations` with the next version, and a released one is never edited. They run after AutoMigrate, so for a
rename the new field goes on the model, and the migration copies the old column into it and drops the old column with
`ALTER TABLE ... DROP COLUMN`.

### Key files

`create-rotation-key` and `create-private-jwk` write their files readable by their owner only (mode 600). The rotation
key controls every did:plc the PDS created. Key files made by older versions keep mode 644 until changed with
`chmod 600`.

### Development mode

With `KAKUNA_DEV_MODE=true`, outbound requests may reach private and loopback addresses, `atproto-proxy` service
endpoints may use plain `http`, OAuth clients may use `http` and hostnames such as `.test`, and lexicons may be fetched
from any port. ditto's stub services live on a private Docker network over `http`, so ditto runs need it.

### Development image

`kakuna-dev/Dockerfile` builds the image ditto runs. It is the root Dockerfile plus a movable wall clock, for ditto's
scenarios that need time to pass, such as token and session lifetimes. Never deploy it.

Go reads the clock straight from the kernel, so libfaketime cannot move it, and Cocoon calls `time.Now` in too many
places to hook. The development build adds `kakuna-dev/kakuna_clock.go` to the Go standard library's `time` package
and one line to `time.Now`, which adds the offset from `KAKUNA_CLOCK_FILE`. The build stops if a Go upgrade moves the
line it goes after. Only the wall clock moves, so timers keep real time. The image sets `KAKUNA_CLOCK_FILE` to
`/clock/candidate` and carries the `ditto.clock` label that tells ditto it can move it.

### Mail webhook

With `KAKUNA_MAIL_WEBHOOK_URL` set, every email the PDS would send is POSTed there as JSON and SMTP is not used. The
host app sends the email itself, in its own design and name. A response outside 2xx, or no response within 10
seconds, is an error, handled the same way as a failed SMTP send. There are no retries, since the person can ask for
a new code.

```json
{
  "id": "0b0f6c1e-4f9a-4d8e-9c43-5d0e6f1a2b3c",
  "type": "password_reset",
  "to": "alice@example.com",
  "did": "did:plc:...",
  "handle": "alice.example.com",
  "code": "ABCDE-12345",
  "expires_at": "2026-11-30T23:10:00Z",
  "hostname": "pds.example.com"
}
```

`type` is one of `welcome`, `email_verification`, `password_reset`, `plc_operation`, `email_update`, `two_factor`
`account_delete` or `admin_message`. `admin_message` is `com.atproto.admin.sendEmail` and carries `subject` and `content`, which no other type has. `welcome` has no `code` and no `expires_at`. `did` is left out when no account has that address.
`email_update` goes to the current address.

`id` is a UUID unique to each email, also sent as the `Kakuna-Id` header. A request with an `id` the host app has
already accepted is a duplicate and can be answered 2xx without sending again.

Each request carries `Kakuna-Timestamp` (Unix seconds) and `Kakuna-Signature`, which is `sha256=` followed by the hex
HMAC-SHA256 of `<timestamp>.<body>` keyed with `KAKUNA_MAIL_WEBHOOK_SECRET`. Check the signature against the raw body
and refuse old timestamps.

## Known results

`.ditto.yml` lists every scenario kakuna still fails, with the reason. A fix removes its entries in the same commit, so
the file is always the list of what is left.
