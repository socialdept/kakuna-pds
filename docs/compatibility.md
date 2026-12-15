# Matching the reference PDS

kakuna fixes places where Cocoon answered differently from the reference PDS. None of these has a setting. They are
listed here so an operator moving clients or apps from Cocoon knows what changed.

## Sign-in and OAuth

- A `private_key_jwt` client assertion works once. A second use of the same `jti` by the same client is refused.
  Assertions are remembered in memory until they expire, so a restart forgets them.
- A missing, malformed or wrongly signed client assertion is answered 400 `invalid_client` at `/oauth/par` and `/oauth/token`.
- A client assertion needs `iss` set to the client ID and an `aud` that names the PDS.
- A DPoP proof signed with the client assertion key is refused.
- The `plain` PKCE method is refused, at `/oauth/par` and on authorize requests made without it (400
  `invalid_request`).
- A client can only ask for scopes its metadata declares. Any other scope is answered 400 `invalid_scope`.
- A permission set requested with an `include:` scope can only grant collections and methods in its own NSID group.
  A permission that names anything outside the group, or `*`, is dropped, and so is an `rpc` permission that names
  its own audience.

## Service auth and proxying

- A refused service token is answered 401 with the reference's error name: `BadJwt`, `BadJwtSignature`,
  `BadJwtAudience`, `BadJwtLexiconMethod` or `JwtExpired`. A token without `exp` or `iss` is refused.
- A service token is accepted only on `com.atproto.repo.uploadBlob`. On any other method it is answered 400
  `InvalidToken`.
- `getServiceAuth` refuses a token for the methods the reference protects, such as `updateEmail`,
  `createAppPassword` and `signPlcOperation` (400 `InvalidRequest`).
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
- A new account's email is stored in lowercase, and signing in with an email matches it in any case.
- Invite codes owned by a taken-down account are refused, and a taken-down account cannot sign in to the account
  pages.
- `com.atproto.admin.updateAccountEmail` clears the codes sent to the old address and turns off email sign-in codes.
- `app.bsky.actor.defs#personalDetailsPref` is kept to sessions made with the account password. An app password or
  OAuth session does not see it, and a `putPreferences` call from one leaves it in place.
- Records are [checked against their lexicons](records/validation.md).
- A record can only point at [blobs its account holds](records/blobs.md#records-that-point-at-blobs).
- An uploaded blob is stored with the type [found in its bytes](records/blobs.md#uploads).

## Spaces

[Spaces](spaces.md) is Cocoon's page and describes Cocoon. Two of its limits are different in kakuna:

- App passwords exist, and a session made with one is refused on the `com.atproto.space.*` and
  `com.atproto.memberspace.*` methods, as in the reference. See [App passwords](accounts/app-passwords.md).
- Space and memberspace writes have the reference's rate limits when `KAKUNA_RATE_LIMITS_ENABLED` is on. See
  [Rate limits](services/rate-limits.md).
