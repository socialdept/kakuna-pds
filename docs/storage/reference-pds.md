# Moving to and from the reference PDS

kakuna reads and writes the reference PDS's data directory, so a whole PDS can move between the two with its accounts,
repos, blobs, passwords and moderation state. Both commands work with version 0.7.1 of the reference
(`ghcr.io/bluesky-social/pds:0.4.7001`). Version 0.6.0 (`pds:0.4.600`) writes the same databases, so its data
directories are read too. A data directory written by another version is refused.

| Command | What it does |
| --- | --- |
| `cocoon export --out <dir>` | Writes kakuna's data as a reference data directory, with a `pds.env` |
| `cocoon export --dry-run` | Prints what the export would write and what it would leave out |
| `cocoon import --from <dir>` | Reads a reference data directory into kakuna's empty database |

Both read the PDS's usual settings: the database, `COCOON_HOSTNAME`, `COCOON_DID`, `COCOON_ROTATION_KEY_PATH` and the
rest. The PDS has to be stopped while they run. The same `import` command also restores a kakuna backup, see
[Backups and restore](backups.md#restoring).

## What moves

| Data | How |
| --- | --- |
| Accounts | Handle, email, when it was confirmed, the account's creation time, deactivation and its time, takedowns |
| Passwords | The reference's scrypt hash. kakuna keeps one beside its own bcrypt hash, so passwords work on both sides. See [Passwords](#passwords) |
| App passwords | As they are, privileged or not |
| Email sign-in codes | Turned on or off, with the time they were turned on |
| Repos | Every block, the root and the rev, so the repo and its commits stay the same |
| Records | With their takedowns, the blobs they use and the reference's backlinks |
| Blobs | The bytes and the type, with takedowns. The reference keeps them on disk at `blocks/<did>/<cid>` |
| Preferences | One row per preference in the reference, one document in kakuna |
| Keys | The signing and `#atproto_kem` keys of every account, and keys reserved for accounts moving in |
| Spaces | Every space table, and whether each account's KEM key is published |
| Invite codes | With their use counts, who made them and who used them |

What does not move:

- **Sessions and OAuth grants.** Everyone signs in again, with the same password.
- **Authenticator apps, YubiKeys and backup codes.** The reference has none of them. The export lists the accounts
  that lose them, and email sign-in codes stay on for those that had them.
- **The firehose's past events.** The repos are the same blocks, so no event has to be sent again. The new PDS's
  firehose carries on above the old one's last seq, so a relay's cursor is never ahead of it.
- **Settings the reference has no match for,** such as agent principals and most `KAKUNA_*` settings. The
  moderation and report services are written to `pds.env`.

## Passwords

kakuna checks passwords with bcrypt, and keeps the reference's scrypt hash of each one in `kakuna_account_passwords`
for the export. Each hash takes about as much CPU as the other, so a new account's scrypt hash is made after sign-up
answers, by one background worker:

- It works only while the PDS is using less than `KAKUNA_REFERENCE_HASH_LOAD` percent of its CPU limit (50 by
  default), and it pauses after each hash for as long as the hash took. A burst of sign-ups is answered first, and the
  hashes are made once it is over.
- It makes at least one hash every 30 seconds, so a PDS that stays busy still works through them.
- It reads the limit and the use from the container's cgroup. Where it cannot, it pauses 9 times as long as each hash
  took.
- At shutdown it makes the hashes still waiting, within `KAKUNA_SHUTDOWN_TIMEOUT`, and logs the accounts it did not
  get to.

Every password sign-in makes the hash for an account that has none, on the sign-in page, through OAuth or with
`createSession`. A device the account signed in on before asks for the password again when the account has no hash,
so the hash is made then. An account imported from the reference already has its scrypt hash.

## From kakuna to the reference

1. Stop the PDS: `docker compose stop kakuna`.
2. See what the export would leave out:

   ```sh
   docker compose run --rm --no-deps --entrypoint /cocoon kakuna export --dry-run
   ```

   It lists accounts that must reset their password by email, which is any account whose password kakuna has not seen
   since it started keeping the reference's hash. Signing in once fixes it.
3. Export into `./data/reference`:

   ```sh
   docker compose run --rm --no-deps --entrypoint /cocoon kakuna export --out /data/cocoon/reference
   ```

   Blobs in S3 (`COCOON_S3_BLOBSTORE_ENABLED`) are read from the bucket and written to disk.
4. Copy `./data/reference` to the reference's data directory, `/pds` in its installer's setup, and use the `pds.env`
   it holds. It has the hostname, the service DID, the rotation key, the admin password and the moderation services.
   Add the mail settings.
5. Start the reference and check `/xrpc/_health`.

## From the reference to kakuna

1. Stop the reference PDS. Its data directory is its backup, so copy it whole, `/pds` in its installer's setup, to
   `./data/reference` beside kakuna's compose file.
2. Give kakuna the reference's identity in `.env`: `COCOON_HOSTNAME` from `PDS_HOSTNAME`, `COCOON_DID` from
   `PDS_SERVICE_DID`, and `COCOON_HANDLE_DOMAINS` from `PDS_SERVICE_HANDLE_DOMAINS`.
3. Write the reference's rotation key as kakuna's, so kakuna can update the accounts' DIDs:

   ```sh
   grep PDS_PLC_ROTATION_KEY_K256_PRIVATE_KEY_HEX data/reference/pds.env | cut -d= -f2 | xxd -r -p > keys/rotation.key
   ```

4. Import into kakuna's empty database:

   ```sh
   docker compose run --rm --no-deps --entrypoint /cocoon kakuna import --from /data/cocoon/reference
   ```

   The import reads blobs from the data directory's `blocks` folder, the reference's disk blobstore, and stores them in
   the database. A reference that kept its blobs in S3 has to copy them into `blocks/<did>/<cid>` first.
5. Start kakuna and check `/xrpc/_health`.

An imported account signs in with its old password. kakuna checks it against the reference's hash once, then keeps its
own.

## Tests

`TestKakunaReferenceExportAndImport` exports a kakuna PDS, imports the export into an empty database and checks every
kind of data above. `kakuna-dev/roundtrip/roundtrip.sh` checks both directions against the reference itself:

1. It fills a reference PDS, imports it into kakuna and exports it again, then compares a snapshot of each PDS: account
   states, password and app password sign-in, preferences, every repo block, records, blob bytes, takedowns and invite
   codes. kakuna and the reference on the export must also take writes.
2. It fills a kakuna PDS through its API, exports it and compares the reference on the export with it.

It needs Docker, Bun, Go and a checkout of [ditto](https://github.com/socialdept/ditto) at `DITTO_DIR` or `../ditto`
beside this repo, and removes everything it starts.
