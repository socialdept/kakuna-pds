# Deleting an account

A deleted account is gone at once: nobody can read it or sign in to it, and its past events are no longer replayed. Its
rows, and its blobs' bytes, are removed after that in small steps that let other requests through. The request is
answered after 10 seconds at the latest, and the rest carries on in the background. A restart continues it. Accounts are
cleaned up one at a time, so while another one is being cleaned up the request is answered at once.

For a small account that takes a moment, but for a very large one on a slow, busy disk it can take hours. Until it is
done, an account with the same DID cannot be created on this server again, for example to move it back.
`createAccount` waits up to 30 seconds for it, then answers 503. The log says `removed what a deleted account left`
once that works.

The past events are hidden at once, but stay in the database for a while, and so do the records in them. Removing them
means reading the whole event log, so the server does it for several deleted accounts together. When that takes less
than a minute, they are gone after about 10 minutes. With a very long log it can take hours, but never more than the 72
hours after which every event expires. The log says `removed the past events of deleted accounts`. The event that
announces the deletion is kept.

With S3 blob storage, the account's objects are deleted in batches. See [Disk space](../storage/disk-space.md).
