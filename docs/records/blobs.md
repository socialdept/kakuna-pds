# Blobs

## Uploads

`com.atproto.repo.uploadBlob` stores a blob with the type found in its first bytes, as the reference PDS does. The
`Content-Type` the client sent is used when nothing is found or the bytes look like text, so a text file keeps the
type it was sent with. An upload over the size limit is answered 413 `PayloadTooLarge`.

The size limit is `COCOON_BLOB_UPLOAD_LIMIT`, 300 MiB by default, and does not apply to Spaces uploads or repository
imports. An upload of more than 1 MB is kept in a temporary file until all of it has arrived, and with S3 until it is
stored there, so leave temporary disk space for uploads that arrive at the same time. Smaller ones stay in memory, or
also go to a file when many arrive at once.

## Records that point at blobs

A record can only point at blobs its own account uploaded and that are not taken down. A write with a record that
points at any other blob is refused with 400 `BlobNotFound`, and nothing in the write is stored. While no record uses
an upload yet, the record has to give the type and size the upload stored, or the write is refused with 400
`InvalidMimeType` or `InvalidSize`, as in the reference PDS.

A blob the record's previous version already pointed at is not checked again, so an edit that carries over a profile's
avatar still works when the account no longer stores that blob. Each such blob is counted in
`kakuna_blob_verify_carried_over_missing_total`.

Blobs that no record points at are deleted later. See [Disk space](../storage/disk-space.md).

## Downloads

`com.atproto.sync.getBlob` serves a blob only while a public record in its account points at it. An upload no record
uses yet, and a blob only a space record uses, are answered 400 `BlobNotFound`. Clients preview a file from their own
copy before they publish it, and read space attachments with `com.atproto.space.getBlob`.

`com.atproto.sync.listBlobs` takes `since`, a repo revision, and then lists the blobs that records written after that
revision point at. A `since` that is not a revision is answered 400. Blobs indexed by an older version have no
revision and are always listed, so a migration never misses one.

With `COCOON_S3_CDN_URL` set, `getBlob` redirects to `{CDN_URL}/blobs/{did}/{cid}` for blobs in S3. The redirect has no
expiry, so the CDN keeps serving a file after kakuna stops serving it, including space attachments, which share the
`blobs/` path. Leave it unset to keep every download behind kakuna's checks.
