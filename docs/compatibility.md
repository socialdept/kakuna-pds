# Matching the reference PDS

kakuna fixes places where Cocoon answered differently from the reference PDS. None of these has a setting. They are
listed here so an operator moving clients or apps from Cocoon knows what changed.

## Sign-in and OAuth

- A `private_key_jwt` client assertion works once. A second use of the same `jti` by the same client is refused.
  Assertions are remembered in memory until they expire, so a restart forgets them.
- A missing, malformed or wrongly signed client assertion is answered 400 `invalid_client`.
- A permission set requested with an `include:` scope can only grant collections and methods in its own NSID group.
  A permission that names anything outside the group, or `*`, is dropped, and so is an `rpc` permission that names
  its own audience.

## Service auth and proxying

- A refused service token is answered 401 with the reference's error name: `BadJwt`, `BadJwtSignature`,
  `BadJwtAudience`, `BadJwtLexiconMethod` or `JwtExpired`.
- An `atproto-proxy` header that is malformed, names a service the DID document does not list, or points at an
  unusable endpoint is answered 400 `InvalidRequest`.
- A service endpoint written with its scheme (`https://...`) is proxied to. Cocoon added `https://` in front of it
  again and failed.

## Methods

- A method the PDS serves, called with the wrong HTTP method (GET for a procedure, POST for a query), is answered 400
  `InvalidRequest`. Cocoon sent it on to the proxy route, which asked for auth and answered 401.
- The `com.atproto.admin` account and invite methods are served. See [Moderation](services/moderation.md).
- App passwords are served. See [App passwords](accounts/app-passwords.md).

## Accounts, records and blobs

- [Reserved handles](accounts/handles.md#reserved-names) are refused, and a failed sign-up leaves no account behind.
- Records are [checked against their lexicons](records/validation.md).
- A record can only point at [blobs its account holds](records/blobs.md#records-that-point-at-blobs).
- An uploaded blob is stored with the type [found in its bytes](records/blobs.md#uploads).
