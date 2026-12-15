# Rate limits

With `KAKUNA_RATE_LIMITS_ENABLED=true`, kakuna applies the reference PDS's limits. Counts are kept in memory, so they
reset when the PDS restarts and are not shared between instances. A call over a limit is answered 429
`RateLimitExceeded` with `Retry-After`, and limited calls carry `RateLimit-Limit`, `-Remaining`, `-Reset` and `-Policy`.
An OAuth PAR request, or a sign-in through the frontend pages, over its limit is answered 429 `rate_limit_exceeded`.
Cocoon's own sign-in page shows the error on the page.

With kakuna's limits off, Cocoon's own sign-in limit still applies to `createSession` and the sign-in pages: 30
attempts in 5 minutes and 300 in a day for one identifier from one address. Turning kakuna's limits on replaces it.

| Limit | Window | Points | Counted by |
| --- | --- | --- | --- |
| Every XRPC call except `sync.getRepo` | 5 min | 3000 | address |
| `sync.getRepo` | 5 min | 6000 | address |
| `createSession` | 5 min, 1 day | 30, 300 | identifier and address |
| `createAccount` | 5 min | 100 | address |
| `requestPasswordReset` | 1 hour, 1 day | 15, 50 | address |
| `resetPassword`, `server.deleteAccount` | 5 min | 50 | address |
| `identity.updateHandle` | 5 min, 1 day | 10, 50 | account |
| `requestAccountDelete`, `requestEmailConfirmation`, `requestEmailUpdate` | 1 hour, 1 day | 5, 15 | account |
| `repo.uploadBlob` | 1 day | 1000 | account |
| Repo writes, shared | 1 hour, 1 day | 5000, 35000 | account. A create costs 3, an update 2, a delete 1 |
| Space and memberspace writes, shared | 1 hour, 1 day | 5000, 35000 | account. A create costs 3, an update 2, a delete, `clearRecords` or `removeWriter` 1, each member put 2 and each member removed 1 |
| OAuth sign-in | 5 min, 1 day | 25, 50 | identifier and address |
| OAuth sign-in | 5 min | 100 | address |
| OAuth PAR, client that authenticates | 5 min | 3000 | client |
| OAuth PAR, public client | 5 min | 50 | client and address |

## Skipping the limits

- `KAKUNA_RATE_LIMIT_BYPASS_KEY`: a request with this value in its `x-ratelimit-bypass` header is not limited.
- `KAKUNA_RATE_LIMIT_BYPASS_IPS`: these addresses are not limited. A CIDR range counts as its first address only, as in
  the reference.
- `KAKUNA_DISABLE_IP_RATE_LIMITS`: turns off the limits counted by address alone.

These three and `KAKUNA_RATE_LIMITS_ENABLED` can be changed while the PDS runs, and the counts carry over. See
[Live settings](../running/live-settings.md).

## Client addresses

The client address comes from `X-Forwarded-For` only when the request arrives from a trusted proxy, set by
`KAKUNA_TRUSTED_PROXIES`, which is read at startup only. It defaults to loopback, link-local and private addresses
(`10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16` and `fc00::/7`), plus the bypass addresses when limits are on. This
covers Caddy in the compose files, and applies with limits off too.
