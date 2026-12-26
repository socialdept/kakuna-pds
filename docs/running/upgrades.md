# Upgrades

To upgrade a PDS:

1. Stop it (`docker compose stop kakuna`). The old version has to stop before the new one starts. While both use the
   database, an older one can break a repository it is still importing, since the new one undoes that import at its
   start, and a blob one of them is deleting from S3 is lost if it is uploaded to the other in those seconds.
2. Copy the data directory: the database with its `-wal` and `-shm` files, and the key files. With PostgreSQL, take a
   `pg_dump`.
3. Update the checkout to the new release (`git checkout` of its tag), so the compose files match it. Pull the image
   and start it with `docker compose pull kakuna` and `docker compose up -d`. To move to another minor version, set
   `KAKUNA_VERSION` in `.env` first. See [Choosing the image](../getting-started/installation.md#choosing-the-image).
4. Check that `/xrpc/_health` answers 200 and that the log shows no migration error.

kakuna refuses to start when a migration fails, so a failed upgrade shows as a PDS that does not come up, with the
error in its log. Each of kakuna's own migrations runs in a transaction, so a failed one leaves its tables as they
were, and the next start tries it again. Cocoon's tables are changed by GORM's AutoMigrate, which only adds tables,
columns and indexes and is not versioned. Some upgrades build or drop indexes at startup, which takes longer on a large
database. The log shows the progress.

> [!IMPORTANT]
> Downgrades are not supported. A database that a newer kakuna has migrated makes an older one refuse to start, with
> an error naming both schema versions. To go back, restore the copy taken in step 2.

Writes made after the upgrade are not in that copy. With `COCOON_SESSION_HS256` on, turn it off some days before
going back, see [Session tokens](../getting-started/configuration.md#session-tokens).
