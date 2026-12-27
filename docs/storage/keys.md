# Keys and state files

## Key files

The PDS has two key files:

- **The rotation key** (`COCOON_ROTATION_KEY_PATH`) controls every did:plc the PDS created. Anyone holding it can
  change those identities.
- **The JWK** (`COCOON_JWK_PATH`) signs the PDS's sessions and OAuth tokens.

Both can be settings in place of files. See [Keys as settings](#keys-as-settings).

## Keys as settings

A host that keeps its secrets in the environment can give both keys as settings, with no key files to write before
the first start:

| Variable | Holds |
| --- | --- |
| `KAKUNA_ROTATION_KEY_HEX` | The rotation key, the secp256k1 private key as hex. It is the same value as the reference PDS's `PDS_PLC_ROTATION_KEY_K256_PRIVATE_KEY_HEX`. |
| `KAKUNA_JWK` | The JWK, the private P-256 key as JSON, what `create-private-jwk` writes. |

A setting takes the place of its file, so with `KAKUNA_ROTATION_KEY_HEX` set, `COCOON_ROTATION_KEY_PATH` is not read.
A setting that does not hold a valid key stops the PDS at startup with an error naming it. Backups, restores and the
export to the reference PDS read the keys from the settings too. Keys in settings show in `docker inspect` and in the
process's environment, so whoever can read those can read the keys.

A rotation key given as a setting cannot be changed while the PDS runs. Set the new value and restart the PDS.

`create-rotation-key` and `create-private-jwk`, which `init-keys` runs, write them readable by their owner only (mode
600). Key files made by older versions keep mode 644 until changed with `chmod 600`. Both are in every S3 backup. See
[Backups and restore](backups.md).

## State files

The PDS keeps one small file, `last-backup.txt`, which records when the last S3 backup finished.

Cocoon keeps it in its working directory, the container's root in its image, so a recreated container loses it.
kakuna keeps it in `KAKUNA_STATE_DIR`, by default the directory holding the SQLite database, which the compose files
keep on a volume. A copy left in the working directory by an older version is moved there at startup. With
PostgreSQL, set `KAKUNA_STATE_DIR` to a directory on a volume. Backups also build their zip in that directory.

The secret that signs OAuth DPoP nonces is made anew at each start and kept in memory only. A `nonce.secret` file
left by an older version is no longer read and can be deleted.
