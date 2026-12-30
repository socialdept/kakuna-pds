# Startup and shutdown

## Startup

kakuna refuses to start when a migration fails, as the reference PDS does, so the process exits with the error and a
supervisor shows it failing to start. It also refuses a database that a newer version of kakuna has migrated. See
[Upgrades](upgrades.md).

## Shutdown

On SIGTERM or SIGINT, which `docker stop` and systemd send, kakuna:

1. stops accepting connections
2. lets the requests in progress finish
3. sends every firehose subscriber a close frame (1001, going away)
4. stops a backup or blob sweep that is running, and waits for it to clean up
5. waits for the Spaces background workers
6. makes the new accounts' reference password hashes that are still waiting, see
   [Passwords](../storage/reference-pds.md#passwords)

Whatever is still running after `KAKUNA_SHUTDOWN_TIMEOUT` seconds (8 by default) is closed. A second signal stops the
process at once.

A repository import that is being stored and the background part of account deletions are stopped first. The next
start cleans up after the import and carries on with the deletions. See
[Repository imports](../records/imports.md) and [Deleting an account](../accounts/deleting.md).

A sweep stopped partway has deleted whole batches or none of a batch, and the next run carries on. A backup stopped
partway uploads nothing, removes the copy it was building, and the next one runs on schedule.

A deployment that lets requests run longer, such as large blob uploads, should raise both the timeout and the time its
supervisor waits before killing the process (`docker stop -t`, `stop_grace_period` in Compose). Docker waits 10
seconds by default.
