# Repository imports

`com.atproto.repo.importRepo` accepts CAR files of up to 100 MiB and stores one at a time. Other imports wait for
their turn, and several for one account replace one another in the order they arrived. If a record is written after an
import has begun to arrive, the import is answered 409 `InvalidSwap` and changes nothing.

An import is written in many short transactions, so other accounts can write meanwhile. The importing account's own
reads and writes wait until it ends. That takes seconds for most repositories, and minutes for one full of references to
blobs. On a spinning disk a large repository takes minutes too, since the import waits for the disk so the other
accounts do not have to.

## Imports cut off

An import that has begun to change the repository carries on when its client disconnects. If it fails or the server
stops, the old repository is put back, after a stop when the server starts again. Until then requests for that
repository are answered 503 `RepoUnavailable`. Importing again also ends this state, and is the only way out of it when
the old repository had already lost blocks.

If the server stops after the new repository is in place, the next start only removes what is left of the old one.
Until then `getRepo` and `getBlocks` wait, and every other method works.

The `unfinished_imports` table lists the accounts in either state. It should be empty before an older version is
started on the database, since that version would serve a mix of both repositories.
