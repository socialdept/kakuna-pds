# Configuration

Every setting kakuna adds starts with `KAKUNA_`, and Cocoon's `COCOON_*` settings work as its
[README](https://github.com/haileyok/cocoon#readme) describes. Settings are read from the environment at startup, and some can also change while
the PDS runs. See [Live settings](../running/live-settings.md).

| Variable | Purpose |
| --- | --- |
| `KAKUNA_BACKUP_PASSWORD` | Encrypts each S3 backup with this password (AES-256). Unset, backups are not encrypted. See [Backups and restore](../storage/backups.md). |
| `KAKUNA_STATE_DIR` | Where the PDS keeps `nonce.secret` and `last-backup.txt`. Defaults to the directory holding the SQLite database. Set it to a path on a volume with PostgreSQL. See [Keys and state files](../storage/keys.md). |
| `KAKUNA_SHUTDOWN_TIMEOUT` | Seconds a stop may take before what is left is closed. Defaults to 8, inside Docker's default 10 seconds before it kills the process. See [Startup and shutdown](../running/startup-and-shutdown.md). |
| `KAKUNA_MOD_SERVICE_URL` | The moderation service (Ozone) the PDS trusts, like the reference's `PDS_MOD_SERVICE_URL`. Needs `KAKUNA_MOD_SERVICE_DID`. See [Moderation](../services/moderation.md). |
| `KAKUNA_MOD_SERVICE_DID` | The moderation service's DID. Its tokens can call the moderator admin methods, and `tools.ozone.*` calls go to it. |
| `KAKUNA_REPORT_SERVICE_URL` | Where `com.atproto.moderation.createReport` goes, like `PDS_REPORT_SERVICE_URL`. Defaults to the moderation service. Needs `KAKUNA_REPORT_SERVICE_DID`. |
| `KAKUNA_REPORT_SERVICE_DID` | The report service's DID. |
| `KAKUNA_RATE_LIMITS_ENABLED` | Turns on the reference's rate limits, like `PDS_RATE_LIMITS_ENABLED`. Off by default. See [Rate limits](../services/rate-limits.md). |
| `KAKUNA_RATE_LIMIT_BYPASS_KEY` | A request with this value in its `x-ratelimit-bypass` header is not limited, like `PDS_RATE_LIMIT_BYPASS_KEY`. |
| `KAKUNA_RATE_LIMIT_BYPASS_IPS` | Comma-separated addresses that are not limited, like `PDS_RATE_LIMIT_BYPASS_IPS`. A CIDR range counts as its first address only, as in the reference. |
| `KAKUNA_DISABLE_IP_RATE_LIMITS` | Turns off the limits keyed by address alone, like `PDS_DISABLE_IP_RATE_LIMITS`. |
| `KAKUNA_TRUSTED_PROXIES` | Comma-separated proxies trusted to give the client address in `X-Forwarded-For`, like `PDS_TRUSTED_PROXIES`: addresses, CIDR ranges and the `loopback`, `linklocal` and `uniquelocal` presets. Defaults to the three presets, plus the bypass addresses when limits are on. |
| `KAKUNA_MAIL_WEBHOOK_URL` | Sends every email to this URL as a webhook in place of SMTP. See [Mail webhook](../services/mail-webhook.md). |
| `KAKUNA_MAIL_WEBHOOK_SECRET` | Signs each webhook request. Required when the URL is set. |
| `KAKUNA_DEV_MODE` | Development mode for local and test networks, like the reference's `PDS_DEV_MODE`. Never in production. |
| `KAKUNA_CLOCK_FILE` | A file holding `+<seconds>` to move the wall clock forward by. Only in the development image, and only with `KAKUNA_DEV_MODE` on. |
