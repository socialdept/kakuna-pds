# Blobs

## Uploads

`com.atproto.repo.uploadBlob` stores a blob with the type found in its first bytes, as the reference PDS does. The
`Content-Type` the client sent is used when nothing is found or the bytes look like text, so a text file keeps the
type it was sent with. An upload over the size limit is answered 413 `PayloadTooLarge`.

## Records that point at blobs

A record can only point at blobs its own account uploaded and that are not taken down. A write with a record that
points at any other blob is refused with 400 `BlobNotFound`, and nothing in the write is stored. Cocoon stored such a
record and left the blob missing.

Blobs that no record points at are deleted later. See [Disk space](../storage/disk-space.md).
