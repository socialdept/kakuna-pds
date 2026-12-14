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
| `KAKUNA_FRONTEND` | Which pages answer `/oauth/authorize` and `/account`: `kakuna`, the starter kit the image ships, `reference`, the reference PDS's own pages, `cocoon`, Cocoon's server-rendered pages, or the absolute path of any other frontend's built files. The image sets `kakuna`. A binary built without the image has no pages of its own, so it defaults to `cocoon`. See [Frontends](../frontends/README.md) and [Branding the reference pages](#branding-the-reference-pages). |
| `KAKUNA_REFERENCE_UI_DIR` | Where the reference pages' files are. Defaults to `/opt/kakuna/oauth-provider-ui`, where the image puts them. |
| `KAKUNA_DEV_MODE` | Development mode for local and test networks, like the reference's `PDS_DEV_MODE`. A new build of a frontend other than the reference shows up on the next page load. Never in production. |
| `KAKUNA_CLOCK_FILE` | A file holding `+<seconds>` to move the wall clock forward by. Only in the development image, and only with `KAKUNA_DEV_MODE` on. |

## Branding the reference pages

With `KAKUNA_FRONTEND=reference`, the sign-in, consent and account pages are the reference PDS's own
(`@atproto/oauth-provider-ui` 0.11.3, the version in `ghcr.io/bluesky-social/pds:0.4.600`). They read the reference's
branding settings, so a host that brands a reference PDS brands kakuna with the same values. Every other frontend
reads the same settings.

| Variable | Purpose |
| --- | --- |
| `PDS_SERVICE_NAME` | The name the pages show. Defaults to `<hostname> PDS`. |
| `PDS_LOGO_URL` | The logo, as an `https:`, `http:` or `data:` URL. |
| `PDS_PRIMARY_COLOR`, `PDS_ERROR_COLOR`, `PDS_WARNING_COLOR`, `PDS_INFO_COLOR`, `PDS_SUCCESS_COLOR` | Colors as `#rgb`, `#rrggbb` or `rgb(r, g, b)`. Colors with alpha are refused. Text on the primary color is black or white, whichever reads better. |
| `PDS_BACKGROUND_LIGHT_URL`, `PDS_BACKGROUND_DARK_URL` | Background images for light and dark mode. |
| `PDS_HOME_URL`, `PDS_TERMS_OF_SERVICE_URL`, `PDS_PRIVACY_POLICY_URL`, `PDS_SUPPORT_URL` | Links shown on the pages. |

A value the pages cannot use stops the PDS at startup with the setting's name.

The reference pages sign in, sign up, approve apps, reset passwords, and manage the account: email and its
verification, emailed sign-in codes, handle, devices, apps, deactivation and deletion. Each change runs the same checks
as the XRPC method an app would call. Accounts with an authenticator app or a security key enter its code in the field
the pages label as the emailed code. The reference pages have no screens to set up an authenticator app or a security
key, so only accounts that set one up before the switch have one. kakuna answers those changes through its own
`garden.kakuna.account.*` methods, which only the account pages can call. Their lexicons are in
`lexicons/garden/kakuna`, written in TypeScript in `lexicons-src` and emitted with `bun run emit` there.
