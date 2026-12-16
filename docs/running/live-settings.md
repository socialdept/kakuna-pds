# Live settings

Some settings can change while the PDS runs, through two admin methods behind the admin password. The environment is
the source of truth: write the new values to the PDS's environment, then send the same names and values to
`garden.kakuna.admin.updateSettings`, so a restart comes back with what was applied.

```sh
curl -u admin:$COCOON_ADMIN_PASSWORD https://pds.example.com/xrpc/garden.kakuna.admin.updateSettings \
  -H 'Content-Type: application/json' -d '{"settings":{"COCOON_REQUIRE_INVITE":"false"}}'
```

| Method | What it does |
| --- | --- |
| `garden.kakuna.admin.getSettings` | Answers `settings`, each one by its environment name, and `secretsSet`, the secret settings that have a value. Secret values are never answered. |
| `garden.kakuna.admin.updateSettings` | Takes `settings`, a map of environment names to values, and leaves the rest as they are. An empty value unsets a setting, as an empty variable does. Every value is checked first, and when one is refused (400 `InvalidRequest`) nothing changes. Answers like `getSettings`. |

## What can change

| Setting | Note |
| --- | --- |
| `COCOON_REQUIRE_INVITE` | |
| `COCOON_BLOB_UPLOAD_LIMIT` | |
| `COCOON_CONTACT_EMAIL` | |
| `COCOON_RELAYS` | A relay that is added is asked to crawl. |
| `COCOON_HANDLE_DOMAINS` | Existing handles keep working. |
| `COCOON_AGENT_PRINCIPALS`, `COCOON_AGENTS_PER_HOUR` | |
| `COCOON_FALLBACK_PROXY` | |
| `KAKUNA_RATE_LIMITS_ENABLED`, `KAKUNA_RATE_LIMIT_BYPASS_KEY`, `KAKUNA_RATE_LIMIT_BYPASS_IPS`, `KAKUNA_DISABLE_IP_RATE_LIMITS` | Counts carry over. |
| `KAKUNA_MOD_SERVICE_*`, `KAKUNA_REPORT_SERVICE_*` | |
| `KAKUNA_MAIL_WEBHOOK_*` | A new `KAKUNA_MAIL_WEBHOOK_SECRET` signs the next email, so have the receiver accept both secrets until the change is sent. |
| `KAKUNA_ACCOUNT_WEBHOOK_*` | Events already queued go to the new URL, signed with the new secret. |

Any other name is refused. The rest are read once at startup and need a restart.

## Keys and secrets

| Setting | Note |
| --- | --- |
| `COCOON_ROTATION_KEY_PATH` | The PLC rotation key file is read again, even when the path is the same. Write the new key to the volume, add it to each account's rotation keys, then send the path. A file that is missing or does not hold a secp256k1 private key is refused, and the PDS keeps using the old key. Refused while `KAKUNA_ROTATION_KEY_HEX` is set, since that key is read at startup. |
| `COCOON_ADMIN_PASSWORD` | The old password is still accepted for 1 minute, which covers admin calls already sent with it. |
| `COCOON_SESSION_SECRET` | New sessions are signed with the new secret. Sessions signed with the old one are still read for 10 minutes, so a sign-in or OAuth approval in progress can finish. After that, everyone signed in to the account pages with the old secret has to sign in again. |
| `COCOON_S3_ACCESS_KEY`, `COCOON_S3_SECRET_KEY` | The next blob upload, blob read, backup or blob sweep uses them. Neither can be empty while S3 backups or the S3 blobstore are on. The bucket, region and endpoint need a restart. |

`COCOON_ROTATION_KEY_PATH`, `COCOON_ADMIN_PASSWORD` and `COCOON_SESSION_SECRET` cannot be sent empty. The old admin
password and session secret are kept in memory, so a restart ends both overlaps. `getSettings` answers
the rotation key path once an update has set it, and lists these secrets in `secretsSet` without their values.

## While an update runs

An update waits for the requests in progress to finish, and requests that arrive meanwhile wait for the update, so a
request sees the old values or the new ones and never a mix. A slow request, such as a large blob upload, holds the
update up until it ends. Firehose subscriptions do not.
