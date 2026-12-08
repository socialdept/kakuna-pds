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
| `KAKUNA_MAIL_WEBHOOK_*` | |

Any other name is refused. The rest are read once at startup and need a restart.

## While an update runs

An update waits for the requests in progress to finish, and requests that arrive meanwhile wait for the update, so a
request sees the old values or the new ones and never a mix. A slow request, such as a large blob upload, holds the
update up until it ends. Firehose subscriptions do not.
