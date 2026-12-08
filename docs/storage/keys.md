# Keys and state files

## Key files

The PDS has two key files:

- **The rotation key** (`COCOON_ROTATION_KEY_PATH`) controls every did:plc the PDS created. Anyone holding it can
  change those identities.
- **The JWK** (`COCOON_JWK_PATH`) signs the PDS's sessions and OAuth tokens.

`create-rotation-key` and `create-private-jwk`, which `init-keys` runs, write them readable by their owner only (mode
600). Key files made by older versions keep mode 644 until changed with `chmod 600`. Both are in every S3 backup. See
[Backups and restore](backups.md).

## State files

The PDS keeps two small files:

- `nonce.secret`, which signs OAuth DPoP nonces, written readable by its owner only
- `last-backup.txt`, when the last S3 backup finished

Cocoon keeps them in its working directory, the container's root in its image, so a recreated container loses both.
kakuna keeps them in `KAKUNA_STATE_DIR`, by default the directory holding the SQLite database, which the compose files
keep on a volume. A copy left in the working directory by an older version is moved there at startup. With
PostgreSQL, set `KAKUNA_STATE_DIR` to a directory on a volume.
