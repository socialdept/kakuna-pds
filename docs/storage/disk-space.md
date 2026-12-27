# Disk space

## What kakuna deletes

Deleting an account deletes its blobs' bytes along with the rows, in the background. See
[Deleting an account](../accounts/deleting.md). Once a day, starting 10 minutes after startup, a
sweep deletes:

- blob bytes whose blob is gone, which older versions left behind when an account was deleted
- blobs no record or space record uses, a day after they were uploaded, after checking the account's records
- with `COCOON_S3_BLOBSTORE_ENABLED`, S3 objects under `blobs/` that no blob names, once they are an hour old. That
  covers deleted accounts, blobs no longer used and uploads whose database write failed.

Each run logs what it deleted, as `swept blobs`.

With S3 blob storage, a blob's S3 object is also deleted as soon as a record change removes the last record that
points at it, and deleting an account deletes its objects in batches of 500. While such a delete is running, an upload
of the same file is answered 503 `BlobPendingDeletion`, and the client uploads it again a moment later. Back up the
bucket alongside the database, since a database backup cannot bring back a deleted object, and never expire `blobs/`
by age, since old blobs may still be in use.

## Old repo blocks

A commit deletes the blocks it replaces. Blocks that older versions left behind, which no longer belong to a repo's
current state, are not swept. Cocoon's `gc-repos` command deletes them. It is a dry run unless given `--confirm`, and is
best run with the PDS stopped, since it leaves alone any repo the PDS changes while it runs. It names those, and exits
with an error when there are any:

```sh
docker compose stop kakuna
docker compose run --rm kakuna /cocoon gc-repos --dids did:plc:abc,did:plc:def --confirm
```

## Shrinking the database

SQLite reuses the space freed by deletions for new data, and the file does not shrink. To return the space to the
disk, run `VACUUM` on the database with the PDS stopped, using the `sqlite3` tool on the host, since the image does not
include it. It needs free space about the size of the database.
