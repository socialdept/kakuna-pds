# Backups and restore

Backups are Cocoon's hourly S3 backups, turned on with `COCOON_S3_BACKUPS_ENABLED` and the `COCOON_S3_*` settings as
[Configuration](../getting-started/configuration.md#cocoons-settings) lists. They run on SQLite and on PostgreSQL.
Cocoon skips PostgreSQL, and kakuna backs it up with `pg_dump`. [`cocoon backup`](#backing-up-to-a-file) and
[a download](#downloading-a-backup) write the same zip.

## What a backup holds

Each run uploads `kakuna-backup-<time>.zip`, holding:

- the database: `kakuna.db` for SQLite, copied with `VACUUM INTO`, or `kakuna.dump` for PostgreSQL, made with
  `pg_dump` in its custom format. Both read the database at one
  moment, so writes made meanwhile are wholly in or wholly out.
- `rotation.key`, read from `COCOON_ROTATION_KEY_PATH`, or `KAKUNA_ROTATION_KEY_HEX` when it is set
- `jwk.key`, read from `COCOON_JWK_PATH`, or `KAKUNA_JWK` when it is set

The rotation key controls every did:plc the PDS created, so a backup without it cannot fully restore the PDS. A key
file that cannot be read is left out and logged.

The zip is built in a `kakuna-backup-*` folder in the state directory (`KAKUNA_STATE_DIR`, or the database's folder)
and streamed to S3. The folder needs room for one copy of the database, and the database's folder needs room for what
is written meanwhile, since the write-ahead log grows during the copy. See
[The write-ahead log](sqlite.md#the-write-ahead-log). A folder left by a killed process is removed at the next start.

One backup runs at a time, an hour after the start of the last one. At startup the first one runs at once when the last
one finished more than an hour ago, or none has. A backup that took more than half an hour is followed by a break at
least as long as it took, so long backups come less often. Some minutes before each one, the database file is read into
memory, see [Reading the file into memory](sqlite.md#reading-the-file-into-memory). An upload that makes no progress for
an hour is stopped.

A zip larger than 5 GB, the most S3 takes in one request, is uploaded in parts. That needs `s3:PutObject`, as a
smaller one does. Grant `s3:AbortMultipartUpload` on `kakuna-backup-*` as well, so the parts of a failed upload can be
removed. When the process is killed during such an upload, its parts stay in the bucket, in no list of objects but
taking up storage like one. A lifecycle rule that aborts incomplete multipart uploads after two days removes them.

The image carries `pg_dump` for PostgreSQL 14 to 19 and dumps with the server's own version. An older `pg_dump`
refuses to dump a newer server, and a newer one writes settings an older server rejects on restore. A server version
the image has no `pg_dump` for is dumped with version 19.
Backups are never deleted. Set a lifecycle rule on the bucket to expire old ones.

> [!WARNING]
> Keep the bucket private. With S3 blob storage on as well, backups share the bucket with blobs, and a backup holds
> the keys and every account's password hash. Encrypt backups with `KAKUNA_BACKUP_PASSWORD`, and grant
> `s3:DeleteObject` on `blobs/` only.

## Encryption

With `KAKUNA_BACKUP_PASSWORD` set, every file in the zip is encrypted with AES-256 (the WinZip AES format). 7-Zip,
Keka and `bsdtar` open it. macOS's Archive Utility and `unzip` cannot.

> [!WARNING]
> Keep the password somewhere other than the PDS. A lost password makes every backup unreadable.

## Failures

A failed backup is logged and counted in `kakuna_backup_failures_total`. When the last one finished is kept in
`last-backup.txt`, exported as `kakuna_backup_last_success_timestamp_seconds`, and reported by `/xrpc/_health`, which
marks it stale after 2 hours. See [Monitoring](../running/monitoring.md).

## Backing up to a file

`cocoon backup --out <backup.zip>` writes the same zip to a file, with the PDS's own settings, while the PDS runs or
not. It encrypts with `--password` or `KAKUNA_BACKUP_PASSWORD`, and replaces the file only once the new zip is
complete. It needs no S3 settings, so it also suits a backup taken by cron or before an upgrade.

```sh
docker compose exec kakuna /cocoon backup --out /data/cocoon/backup.zip
```

## Downloading a backup

`garden.kakuna.admin.getBackup` builds the same zip and sends it in the response, behind the admin password, so a
backup can be saved anywhere without S3 or a shell on the server. The zip is built in the state directory first, like
the S3 backups, and removed once it is sent.

```sh
curl -u admin:$COCOON_ADMIN_PASSWORD -o backup.zip https://pds.example.com/xrpc/garden.kakuna.admin.getBackup
```

The response carries `Content-Length`, `Kakuna-Backup-Sha256`, the hex SHA-256 of the zip, and
`Kakuna-Backup-Missing`, the key files left out, when there are any. Only one backup is made at a time, so a request
made while an S3 backup or another download is being built is answered 409 `BackupInProgress`. A download builds the
zip without changing `last-backup.txt`, which tracks the S3 backups only.

## Restoring

`cocoon import --from <backup.zip>` restores a backup into the PDS's database, which must be empty, and writes the
key files to `COCOON_ROTATION_KEY_PATH` and `COCOON_JWK_PATH`. A key given as a setting (see
[Keys as settings](keys.md#keys-as-settings)) is not written. The setting has to hold the backup's key. The PDS has to be stopped while it runs. It unpacks the
database in a `kakuna-restore-*` folder beside the zip, which needs room for one copy of it.

| Backup | Restores into |
| --- | --- |
| `kakuna.db` | SQLite or PostgreSQL. It is copied table by table, as [move-database](moving-databases.md) does |
| `kakuna.dump` | PostgreSQL only, with the `pg_restore` of the server's version from the kakuna image. The database must have no tables. Restore it into PostgreSQL first, then use move-database to reach SQLite |

Backups made before kakuna 0.1.2 name the database `cocoon.db` or `cocoon.dump`, and restore the same way.

An encrypted backup takes its password from `--password` or `KAKUNA_BACKUP_PASSWORD`. The import refuses to run, and
writes nothing, when:

- the backup is encrypted and no password is given, the password is wrong, or an entry fails its authentication check
- the backup holds a key file and that key's path setting is empty
- a key path already holds a different key than the backup's. A key that matches is left as it is
- `KAKUNA_ROTATION_KEY_HEX` or `KAKUNA_JWK` holds a different key than the backup's
- the database has rows in any table, or, for `kakuna.dump`, any table at all
- the database was used by a later version that needs something this version does not know

The compose files mount the key files read-only, so the restore writes them to a new folder, `./keys-restored`. The
old files remain in `./keys` while it runs, since Docker creates an empty directory in place of a mounted key file
that is missing. With the backup at `./data/backup.zip`:

1. Stop the PDS: `docker compose stop kakuna`. On PostgreSQL, use `-f compose.postgres.yaml` in each command.
2. Move the old database aside, or create a new PostgreSQL database. On SQLite, move `./data/cocoon.db` with its
   `-wal` and `-shm` files.
3. Restore:

   ```sh
   docker compose run --rm --no-deps -v ./keys-restored:/restore-keys --entrypoint /cocoon kakuna \
     --rotation-key-path /restore-keys/rotation.key --jwk-path /restore-keys/jwk.key \
     import --from /data/cocoon/backup.zip
   ```

4. Move `./keys` aside and rename `./keys-restored` to `./keys`.
5. Start the PDS and check `/xrpc/_health`.

The import also reads a reference PDS's data directory, see [Moving to and from the reference PDS](reference-pds.md).

Tests (`TestKakunaRestoreBackup`, and `TestKakunaRestoreBackupPostgres` against a live server) back up, restore with
and without a password and check the account and the key files. `TestKakunaRestoreBackupRefuses` covers each refusal.
`TestKakunaBackupRestores` and `TestKakunaBackupRestoresPostgres` check that the repo export and its blob match.

## What is not in the zip

- **Blobs stored in S3** (`COCOON_S3_BLOBSTORE_ENABLED`). Turn on versioning for that bucket, so a restore can find
  blobs deleted after the backup was taken.
- **PostgreSQL roles and settings.** The dump holds the database's tables and data. The user it connects as, and
  the server's settings, come from the PostgreSQL setup.
