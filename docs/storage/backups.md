# Backups and restore

Backups are Cocoon's hourly S3 backups, turned on with `COCOON_S3_BACKUPS_ENABLED` and the `COCOON_S3_*` settings as
its [README](https://github.com/haileyok/cocoon#s3-storage) describes. They cover SQLite only.

## What a backup holds

Each run uploads `cocoon-backup-<time>.zip`, holding:

- `cocoon.db`, the database, copied with `VACUUM INTO` so writes made meanwhile are wholly in or wholly out
- `rotation.key`, read from `COCOON_ROTATION_KEY_PATH`
- `jwk.key`, read from `COCOON_JWK_PATH`

The rotation key controls every did:plc the PDS created, so a backup without it cannot fully restore the PDS. A key
file that cannot be read is left out and logged.

The zip is built in a `kakuna-backup-*` folder in the state directory (`KAKUNA_STATE_DIR`, or the database's folder)
and streamed to S3, and a run that starts while the last one is still going is skipped. The folder needs room for
one copy of the database. A folder left by a killed process is removed at the next start.
Backups are never deleted. Set a lifecycle rule on the bucket to expire old ones.

## Encryption

With `KAKUNA_BACKUP_PASSWORD` set, every file in the zip is encrypted with AES-256 (the WinZip AES format). 7-Zip,
Keka and `bsdtar` open it. macOS's Archive Utility and `unzip` cannot.

> [!WARNING]
> Keep the password somewhere other than the PDS. A lost password makes every backup unreadable.

## Failures

A failed backup is logged and counted in `kakuna_backup_failures_total`. When the last one finished is kept in
`last-backup.txt`, exported as `kakuna_backup_last_success_timestamp_seconds`, and reported by `/xrpc/_health`, which
marks it stale after 2 hours. See [Monitoring](../running/monitoring.md).

## Restoring

1. Stop the PDS.
2. Unpack the zip, with the password if it has one.
3. Copy `cocoon.db` to `COCOON_DB_NAME`, and delete the `-wal` and `-shm` files beside it.
4. Copy `rotation.key` and `jwk.key` to their paths, readable by their owner only.
5. Start the PDS and check `/xrpc/_health`.

A test (`TestKakunaBackupRestores`) backs up, deletes the database, restores it from the zip and checks that the repo
export and its blob match.

## What is not in the zip

- **Blobs stored in S3** (`COCOON_S3_BLOBSTORE_ENABLED`). Turn on versioning for that bucket, so a restore can find
  blobs deleted after the backup was taken.
- **PostgreSQL databases.** As in Cocoon, they are not backed up. Use `pg_dump` or the database host's backups, and
  copy the key files yourself.
