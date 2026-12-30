# Configuration

Every setting kakuna adds starts with `KAKUNA_`. The `COCOON_*` settings it keeps from Cocoon are listed under
[Cocoon's settings](#cocoons-settings). Settings are read from the environment at startup, and some can also change
while the PDS runs. See [Live settings](../running/live-settings.md).

| Variable | Purpose |
| --- | --- |
| `KAKUNA_ROTATION_KEY_HEX`, `KAKUNA_JWK` | The rotation key as hex and the JWK as JSON, in place of the key files. See [Keys as settings](../storage/keys.md#keys-as-settings). |
| `KAKUNA_BACKUP_PASSWORD` | Encrypts each S3 backup with this password (AES-256). Unset, backups are not encrypted. See [Backups and restore](../storage/backups.md). |
| `KAKUNA_STATE_DIR` | Where the PDS keeps `last-backup.txt` and builds backup zips. Defaults to the directory holding the SQLite database. Set it to a path on a volume with PostgreSQL. See [Keys and state files](../storage/keys.md). |
| `KAKUNA_SHUTDOWN_TIMEOUT` | Seconds a stop may take before what is left is closed. Defaults to 8, inside Docker's default 10 seconds before it kills the process. See [Startup and shutdown](../running/startup-and-shutdown.md). |
| `KAKUNA_REFERENCE_HASH_LOAD` | New accounts' reference password hashes are made in the background while the PDS uses less than this percent of its CPU limit. Defaults to 50. See [Passwords](../storage/reference-pds.md#passwords). |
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
| `KAKUNA_ACCOUNT_WEBHOOK_URL` | Sends a request to this URL whenever an account changes. See [Account webhook](../services/account-webhook.md). |
| `KAKUNA_ACCOUNT_WEBHOOK_SECRET` | Signs each account webhook request. Required when the URL is set. |
| `KAKUNA_FRONTEND` | Which pages answer `/oauth/authorize` and `/account`: `kakuna`, the starter kit the image ships, `reference`, the reference PDS's own pages, `cocoon`, Cocoon's server-rendered pages, or the absolute path of any other frontend's built files, which may be a symlink. The image sets `kakuna`. The server reads the frontend again on `SIGHUP` and when its files change, see [Swapping a frontend on a running server](../frontends/choosing.md#swapping-a-frontend-on-a-running-server). A binary built without the image has no pages of its own, so it defaults to `cocoon`. See [Frontends](../frontends/README.md) and [Branding](#branding). |
| `KAKUNA_REFERENCE_UI_DIR` | Where the reference pages' files are. Defaults to `/opt/kakuna/oauth-provider-ui`, where the image puts them. |
| `KAKUNA_DEV_MODE` | Development mode for local and test networks, like the reference's `PDS_DEV_MODE`. Never in production. |
| `KAKUNA_CLOCK_FILE` | A file holding `+<seconds>` to move the wall clock forward by. Only in the development image, and only with `KAKUNA_DEV_MODE` on. |

## Cocoon's settings

The first five are required, and the PDS does not start without them. The compose files set the addresses, the key
paths and the database for the container. See [Installation](installation.md).

| Variable | Purpose |
| --- | --- |
| `COCOON_DID` | The PDS's own DID, such as `did:web:pds.example.com`. |
| `COCOON_HOSTNAME` | The hostname the PDS is served at. |
| `COCOON_CONTACT_EMAIL` | The contact address `describeServer` answers. The compose files also give it to Caddy for its certificates. |
| `COCOON_ADMIN_PASSWORD` | The password of the admin methods, sent as the `admin` user with HTTP basic auth. |
| `COCOON_SESSION_SECRET` | Signs the sessions of the sign-in and account pages. |
| `COCOON_ROTATION_KEY_PATH`, `COCOON_JWK_PATH` | The PLC rotation key and the JWK files. `KAKUNA_ROTATION_KEY_HEX` and `KAKUNA_JWK` can take their place. See [Keys and state files](../storage/keys.md). |
| `COCOON_ADDR` | Where the PDS listens. Defaults to `:8080`. A value starting with `unix:` listens on that Unix socket in place of TCP, and whatever connects to it is trusted as a reverse proxy. See [Client addresses](../services/rate-limits.md#client-addresses). |
| `METRICS_LISTEN_ADDRESS` | Where the metrics and the pprof profiler listen. Defaults to `0.0.0.0:6009`. See [Monitoring](../running/monitoring.md#metrics). |
| `COCOON_DB_TYPE` | `sqlite`, the default, or `postgres`. |
| `COCOON_DB_NAME` | The SQLite database file. Defaults to `cocoon.db`. |
| `COCOON_SQLITE_SYNCHRONOUS_FULL` | Syncs the disk on every SQLite commit, like the reference's `PDS_SQLITE_SYNCHRONOUS_FULL`. Off by default. See [Running on SQLite](../storage/sqlite.md#durability). |
| `COCOON_SQLITE_MMAP` | Reads the SQLite database through a memory mapping. Defaults to `true`. See [Memory mapping](../storage/sqlite.md#memory-mapping). |
| `COCOON_DATABASE_URL` | The PostgreSQL connection string, required with `postgres`. `DATABASE_URL` works too. |
| `COCOON_HANDLE_DOMAINS` | Comma-separated domains handles live under, each starting with a dot. Defaults to `.<hostname>`. |
| `COCOON_REQUIRE_INVITE` | Sign-up needs an invite code. Defaults to `true`. |
| `COCOON_RELAYS` | Comma-separated relays asked to crawl the PDS. The compose files default it to `https://bsky.network`. |
| `COCOON_FALLBACK_PROXY`, `COCOON_MOD_PROXY`, `COCOON_REPORT_PROXY` | Where calls without an `atproto-proxy` header go. See [Default services](#default-services). |
| `COCOON_APPVIEW_CDN_URL_PATTERN` | Where the AppView's CDN has an account's images. See [Reading your own writes](#reading-your-own-writes). |
| `COCOON_PLC_URL` | The PLC directory. Defaults to `https://plc.directory`. |
| `COCOON_BLOB_UPLOAD_LIMIT` | The largest blob upload, in bytes. Defaults to 314572800 (300 MiB). |
| `COCOON_SMTP_HOST`, `COCOON_SMTP_PORT`, `COCOON_SMTP_USER`, `COCOON_SMTP_PASS`, `COCOON_SMTP_EMAIL`, `COCOON_SMTP_NAME` | The mail server and sender. With any of them missing, SMTP is off. [Mail webhook](../services/mail-webhook.md) sends email without SMTP. |
| `COCOON_S3_BACKUPS_ENABLED` | Hourly backups to S3. See [Backups and restore](../storage/backups.md). |
| `COCOON_S3_BLOBSTORE_ENABLED` | Stores blobs in S3 in place of the database. |
| `COCOON_S3_REGION`, `COCOON_S3_BUCKET`, `COCOON_S3_ENDPOINT`, `COCOON_S3_ACCESS_KEY`, `COCOON_S3_SECRET_KEY` | The S3 bucket and its credentials. |
| `COCOON_S3_CDN_URL` | A public URL for the blob bucket. When set, `getBlob` redirects there, and the CDN can keep serving a file after kakuna stops serving it. See [Blobs](../records/blobs.md#downloads). |
| `COCOON_SESSION_COOKIE_KEY` | The name of the session cookie. Defaults to `session`. |
| `COCOON_SESSION_HS256` | Signs new session tokens with HS256, as the reference PDS does. Off by default. See [Session tokens](#session-tokens). |
| `COCOON_YUBICO_CLIENT_ID`, `COCOON_YUBICO_API_KEY` | Yubico API credentials, so a YubiKey can be added by touching it. |
| `COCOON_AGENT_PRINCIPALS`, `COCOON_AGENTS_PER_HOUR` | The accounts that may create agent accounts, and how many each may create an hour (120 by default). See [Agents](../agents.md). |
| `COCOON_SPACES_MIGRATION` | Publishing existing accounts' Spaces keys: `enabled`, the default, `disabled` or `complete`. The other `COCOON_SPACES_MIGRATION_*` settings are in [Spaces](../spaces.md#spaces-migration). |
| `COCOON_SPACE_WRITE_LIMITS` | Limits each account's space writes to 5,000 points an hour and 35,000 a day. Off by default. See [Spaces](../spaces.md). |
| `COCOON_LOG_LEVEL` | `debug`, `info`, the default, `warn` or `error`. `LOG_LEVEL` works too, and `DEBUG=true` sets `debug`. |
| `COCOON_BLOCKSTORE_VARIANT` | Where repository blocks are kept. `sqlite`, the default, is the only value, and it works with PostgreSQL too. Any other value stops the PDS at startup. |

## Default services

A call that kakuna does not answer itself is proxied to the service its `atproto-proxy` header names. Without the
header it goes to one of these, each a DID and a service ID, with the address taken from the service's DID document:

| Variable | Calls |
| --- | --- |
| `COCOON_FALLBACK_PROXY` | Almost every call, to the AppView. Bluesky's is `did:web:api.bsky.app#bsky_appview`. |
| `COCOON_MOD_PROXY` | `tools.ozone.*`, to the moderation service. |
| `COCOON_REPORT_PROXY` | `com.atproto.moderation.createReport`. Defaults to `COCOON_MOD_PROXY`. |

`KAKUNA_MOD_SERVICE_URL` and `KAKUNA_REPORT_SERVICE_URL` take precedence over the two moderation settings when they
are set, since they also make the PDS trust the service. See [Moderation](../services/moderation.md). A call with no
service configured is answered 400 `No service configured for <method>`.

## Reading your own writes

An AppView takes a moment to pick up what an account writes. Until it has, kakuna adds the account's newest posts and
profile to its own timeline, author feed, threads and profile. Their images are served by this PDS unless
`COCOON_APPVIEW_CDN_URL_PATTERN` says where the AppView's CDN has them. For Bluesky's:

```sh
COCOON_APPVIEW_CDN_URL_PATTERN="https://cdn.bsky.app/img/%s/plain/%s/%s@jpeg"
```

The three `%s` stand for the preset (`avatar`, `banner`, `feed_thumbnail` or `feed_fullsize`), the DID and the CID.

## Session tokens

An app that signs in with a password or an app password gets tokens signed with ES256. With
`COCOON_SESSION_HS256=true` they are signed with HS256, as the reference PDS does, which takes much less work each time
an app renews them. Both kinds are accepted either way, so the setting can be turned on and off without anyone signing
in again. The HS256 key is derived from `jwk.key`, so that file is still all a backup needs besides the database.
Tokens of OAuth apps do not change.

Versions without this setting do not accept HS256 tokens. Before restoring an older kakuna, turn the setting off and
let the PDS run for some days: an app gets ES256 tokens again when it is used and its last ones are more than two hours
old. Anyone who has not used theirs by then has to sign in again.

## Branding

The sign-in, consent and account pages read the reference PDS's branding settings, whichever frontend
`KAKUNA_FRONTEND` picks: the starter kit, the reference pages or your own. The values that brand a reference PDS brand
kakuna the same way. They are read at startup, so a change takes effect when the container is recreated with
`docker compose up -d`.

| Variable | Purpose |
| --- | --- |
| `PDS_SERVICE_NAME` | The name the pages show. Defaults to `<hostname> PDS`. |
| `PDS_LOGO_URL` | The logo, as an `https:`, `http:` or `data:` URL. |
| `PDS_PRIMARY_COLOR`, `PDS_ERROR_COLOR`, `PDS_WARNING_COLOR`, `PDS_INFO_COLOR`, `PDS_SUCCESS_COLOR` | Colors as `#rgb`, `#rrggbb` or `rgb(r, g, b)`. Colors with alpha are refused. Text on the primary color is black or white, whichever reads better. |
| `PDS_BACKGROUND_LIGHT_URL`, `PDS_BACKGROUND_DARK_URL` | Background images for light and dark mode. |
| `PDS_HOME_URL`, `PDS_TERMS_OF_SERVICE_URL`, `PDS_PRIVACY_POLICY_URL`, `PDS_SUPPORT_URL` | Links shown on the pages. |

A value the pages cannot use stops the PDS at startup with the setting's name.

With `KAKUNA_FRONTEND=reference`, the pages are the reference PDS's own (`@atproto/oauth-provider-ui` 0.11.7, the
version in `ghcr.io/bluesky-social/pds:0.4.7001`). They sign in, sign up, approve apps, reset passwords, and manage the
account: email and its verification, emailed sign-in codes, handle, devices, apps, deactivation and deletion. Each change runs the same checks
as the XRPC method an app would call. Accounts with an authenticator app or a security key enter its code in the field
the pages label as the emailed code. The reference pages have no screens to set up an authenticator app or a security
key, so only accounts that set one up before the switch have one. The `kakuna` pages set them up through kakuna's own
`garden.kakuna.account.*` methods, which only the account pages can call. Their lexicons are in
`lexicons/garden/kakuna`, written in TypeScript in `lexicons-src` and emitted with `bun run emit` there.
