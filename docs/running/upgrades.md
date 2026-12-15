# Upgrades

To upgrade a PDS:

1. Stop it (`docker compose stop kakuna`).
2. Copy the data directory: the database with its `-wal` and `-shm` files, and the key files. With PostgreSQL, take a
   `pg_dump`.
3. Update the checkout to the new release (`git checkout` of its tag), so the compose files match it. Pull the image
   and start it with `docker compose pull kakuna` and `docker compose up -d`. To move to another minor version, set
   `KAKUNA_VERSION` in `.env` first. See [Choosing the image](../getting-started/installation.md#choosing-the-image).
4. Check that `/xrpc/_health` answers 200 and that the log shows no migration error.

kakuna refuses to start when a migration fails, so a failed upgrade shows as a PDS that does not come up, with the
error in its log. Each of kakuna's own migrations runs in a transaction, so a failed one leaves its tables as they
were, and the next start tries it again. Cocoon's tables are changed by GORM's AutoMigrate, which only adds tables,
columns and indexes and is not versioned.

> [!IMPORTANT]
> Downgrades are not supported. A database that a newer kakuna has migrated makes an older one refuse to start, with
> an error naming both schema versions. To go back, restore the copy taken in step 2.
