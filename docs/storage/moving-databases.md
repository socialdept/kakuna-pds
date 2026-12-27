# Moving between SQLite and PostgreSQL

`cocoon move-database` copies a PDS's database into an empty database of the other type. The source is the database
the PDS's settings name (`COCOON_DB_TYPE`, `COCOON_DB_NAME` or `COCOON_DATABASE_URL`), and the target is given on the
command line:

| Flag | Value |
| --- | --- |
| `--to-db-type` | `sqlite` or `postgres` |
| `--to-db-name` | The target SQLite file |
| `--to-database-url` | The target PostgreSQL connection string |
| `--leave-out` | A table not to copy. Repeat it for more than one |

The PDS has to be stopped while it runs, so nothing is written to the source during the copy.

## What it does

1. Both databases are migrated to the running version's tables, as the PDS does when it starts. A source from an older
   version is upgraded in place.
2. Every row of every table is copied, parents before the tables whose foreign keys point at them, in one transaction
   on the target. A move that fails leaves the target as empty as it found it, and can be run again.
3. Each table's row count on the target is checked against the source, and printed.
4. On PostgreSQL, the id sequences are moved past the copied ids.

The move refuses to run when:

- the target has rows in any table
- a SQLite source file does not exist
- the source was used by a later version that needs something this version does not know, listed in its
  `database_needs` table. The error names it.
- the source has rows in a table the PDS does not create, such as one left by an old migration. Name it with
  `--leave-out` to move without it.

Times keep microseconds on PostgreSQL. SQLite keeps nanoseconds, so a move to PostgreSQL drops the rest, as a PDS
writing to PostgreSQL does.

## From SQLite to PostgreSQL

Both compose files keep the database and the state files in `./data`, so `KAKUNA_STATE_DIR` stays the same folder.

1. Stop the PDS: `docker compose stop kakuna`.
2. Set `POSTGRES_PASSWORD` in `.env`, and start PostgreSQL:

   ```sh
   docker compose -f compose.postgres.yaml up -d postgres
   ```

3. Move the database:

   ```sh
   docker compose -f compose.postgres.yaml run --rm --no-deps \
     -e COCOON_DB_TYPE=sqlite -e COCOON_DB_NAME=/data/cocoon/cocoon.db --entrypoint sh kakuna \
     -c '/cocoon move-database --to-db-type postgres --to-database-url "$COCOON_DATABASE_URL"'
   ```

4. Stop the SQLite services and start the PostgreSQL ones:

   ```sh
   docker compose down
   docker compose -f compose.postgres.yaml up -d
   ```

5. Check `/xrpc/_health`. Keep `./data/cocoon.db` until the PDS has run on PostgreSQL for a while.

## From PostgreSQL to SQLite

1. Stop the PDS: `docker compose -f compose.postgres.yaml stop kakuna`.
2. Move any old `./data/cocoon.db` aside, with its `-wal` and `-shm` files, since the target has to be empty.
3. Move the database:

   ```sh
   docker compose -f compose.postgres.yaml run --rm --no-deps --entrypoint /cocoon kakuna \
     move-database --to-db-type sqlite --to-db-name /data/cocoon/cocoon.db
   ```

4. Stop the PostgreSQL services and start the SQLite ones:

   ```sh
   docker compose -f compose.postgres.yaml down
   docker compose up -d
   ```

5. Check `/xrpc/_health`. The PostgreSQL volume is kept until it is removed with `docker volume rm`.

## Tests

`TestKakunaMoveDatabaseBetweenSQLiteAndPostgres` moves a PDS with an account, a post and a blob from SQLite to a live
PostgreSQL and back, and checks every row, the repo export, and that PostgreSQL numbers new blobs after the copied
ones. It runs when `KAKUNA_TEST_POSTGRES_URL` names a server it can create databases on.
`TestKakunaMoveDatabaseLargerThanThePageCache` moves a SQLite database larger than SQLite's page cache, whose write
transaction spills to disk and locks the target file.
