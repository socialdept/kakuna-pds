# Rate limits

With `KAKUNA_RATE_LIMITS_ENABLED=true`, kakuna applies the reference PDS's limits. Counts are kept in memory, so they
reset when the PDS restarts and are not shared between instances. A call over a limit is answered 429
`RateLimitExceeded` with `Retry-After`, and limited calls carry `RateLimit-Limit`, `-Remaining`, `-Reset` and `-Policy`.
An OAuth PAR request, or a sign-in through the frontend pages, over its limit is answered 429 `rate_limit_exceeded`.
Cocoon's own sign-in page shows the error on the page.

With kakuna's limits off, Cocoon's own sign-in limit still applies to `createSession` and the sign-in pages: 30
attempts in 5 minutes and 300 in a day for one identifier from one address, and 2,000 an hour from one address for all
identifiers together. Turning kakuna's limits on replaces it. Cocoon's own limits on `createAccount`, `updateHandle`,
`requestAccountDelete`, `requestEmailConfirmation` and `requestEmailUpdate` are left to kakuna's, so with kakuna's
limits off those methods have none, as on the reference with `PDS_RATE_LIMITS_ENABLED` off.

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

They skip the limits in the table only, not the [limits that always apply](#limits-that-always-apply). These three
and `KAKUNA_RATE_LIMITS_ENABLED` can be changed while the PDS runs, and the counts carry over. See
[Live settings](../running/live-settings.md).

Cocoon's `COCOON_SPACE_WRITE_LIMITS` applies the same space write limits on its own, with a count of its own. It is not
needed with kakuna's limits on.

## Limits that always apply

These are Cocoon's, and apply whether `KAKUNA_RATE_LIMITS_ENABLED` is on or off. Only development mode lifts the OAuth
ones. A call over one is answered 429 `RateLimitExceeded`. Where a method also has a row in the table above, a call is
counted by both. They count an IPv6 client by its /64, and allow its /48 eight times as much in the shortest window.
kakuna's own limits count each address on its own.

- **Admin password.** An address that sends 30 wrong admin passwords in five minutes, or 300 in a day, is answered 429
  until that time is over, even for the right password. Requests with the right password are never counted, and each
  is logged as `admin password used`, with its `method`, the `accounts` it named, the client's `ip` and the
  response's `status`. The counts are kept in memory. If the proxy does not pass on client addresses, anyone can lock
  the admin out this way.
- **Passwords.** `server.deleteAccount` checks the account's password, so it counts toward Cocoon's sign-in limit above
  for the account's DID, even with kakuna's limits on. One address may call it 50 times in five minutes.
- **Password resets.** `requestPasswordReset` takes 15 requests an hour and 50 a day from one address, and the same
  per account when it is signed in. A request that names an email address sends a reset email to it at most every two
  minutes. One in between is answered 200 and sends nothing.
- **Key reservations.** `reserveSigningKey` and `reserveKemKey` each take 60 requests an hour and 300 a day from one
  address.
- **Space notifications.** `space.notifyRepoUpdate` and `space.notifyCredentialsRevoked` each take 1,500 calls an hour
  and 10,000 a day from one sending service.
- **Space credentials.** Requests that bring a space credential or delegation token from one address may have the
  server fetch the documents that check them at most 3,000 times in five minutes.
- **OAuth sign-in starts.** One address may start at most 3,000 sign-ins (PARs) in five minutes, with 12 MB of data in
  all, and 30 a minute from apps without a key of their own. An app that proves its key may start 3,000 in five minutes
  from all addresses together. A sign-in older than ten minutes is kept valid each time its page is opened again,
  which works 3,000 times in five minutes per address.
- **App documents.** Requests from one address may have the server fetch the documents of at most 60 unknown apps a
  minute.
- **DPoP proofs.** Each request of an OAuth app carries a proof that is good for one use. kakuna remembers used proofs
  for up to three minutes, in at most a sixteenth of the memory free at startup, between 16 MB and 96 MB, or 32 MB where
  the free memory cannot be read. Of 1 GB that
  is enough for about 16,000 such requests a second. Beyond that they are answered 503, and the log says so once a
  minute. After a restart no proof from before is accepted, and each app is told so once and repeats its request.

## Client addresses

The client address comes from `X-Forwarded-For` only when the request arrives from a trusted proxy, set by
`KAKUNA_TRUSTED_PROXIES`, which is read at startup only. It defaults to loopback, link-local and private addresses
(`10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16` and `fc00::/7`), plus the bypass addresses when limits are on. This
covers Caddy in the compose files, and applies with limits off too. The header is read from the right, and the first
entry that is not a trusted proxy is the client.

A proxy that connects from any other address, a public one or one of Tailscale's (`100.64.0.0/10`), gives every user
its own address, so they share the per-address limits. Add its address or range to `KAKUNA_TRUSTED_PROXIES`, or let it
connect over a private network.

The proxy has to set `X-Forwarded-For` or append to it. A proxy that passes a client's header through unchanged lets
each request choose its own client address, which defeats the per-address limits, including the one on password
guesses. `X-Real-IP` is not used.

- Caddy's `reverse_proxy` sets the header by default.
- HAProxy's `option forwardfor` appends to it, but not with `if-none`, which keeps a header the client sent.
- nginx passes the client's header through unless told otherwise. Add
  `proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;`, and repeat it in every `location` that has
  `proxy_set_header` lines of its own, since nginx only inherits them into a block that sets none.

With a CDN in front of the proxy, the address at the right end of the header is the CDN's, which many users share. The
proxy has to put the client's address there, and believe only the CDN about it:

- nginx: `set_real_ip_from` with each of the CDN's ranges, and `real_ip_header` with the header the CDN sends, beside
  the line above.
- Caddy: the global `servers` options `trusted_proxies` with those ranges and `client_ip_headers` with that header, and
  `header_up X-Forwarded-For {client_ip}` in `reverse_proxy`.

### Over a Unix socket

With `COCOON_ADDR=unix:<path>`, whatever connects to the socket has no address and is trusted as a reverse proxy, so
the socket's file permissions decide who can claim any client address. Only the proxy should be able to connect. The
PDS logs a warning saying so at startup.

A request on the socket has no client address when it has no `X-Forwarded-For`, or when the first entry from the right
that is not a trusted proxy is not an address at all. Entries further left do not matter: `junk, 203.0.113.7` gives
`203.0.113.7`, and `203.0.113.7, junk` gives none. All such requests share one key in every per-address limit, so for
them those limits apply to the whole server, and an OAuth sign-in made that way shows its address as unknown.

They are counted in `kakuna_unix_socket_no_client_ip_total`, by `reason`: `header_absent` for no header, which is
what a health check that connects to the socket directly looks like, and `header_unusable` for an unusable entry,
which points at the proxy setup. Each reason is also logged as a warning at most every ten minutes, with the number of
such requests since the last one.

Earlier kakuna releases gave every request on the socket the same empty address, whatever the proxy sent, so the
per-address limits applied to the whole server. Check the proxy configuration before upgrading from one of them: a
proxy that passes a client's header through unchanged now lets each request choose its own client address.
