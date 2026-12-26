# Matching the reference PDS

kakuna fixes places where Cocoon answers differently from the reference PDS. They are listed here so an operator moving
clients or apps from Cocoon knows what changed. Cocoon now answers as the reference does in most of the
places kakuna used to fix, among them OAuth client authentication, service auth, app passwords, the admin methods,
reserved handles and record validation, so those are no longer listed.

## Sign-in

- A taken-down account that calls `createSession` without `allowTakendown` is answered 401 `AccountTakedown` before it
  is asked for its email sign-in code, as on the reference. Cocoon sends the code first.

## Moderation

- With `KAKUNA_MOD_SERVICE_URL` and `KAKUNA_MOD_SERVICE_DID` set, tokens the moderation service signs are accepted on
  the moderator admin methods and on `app.bsky.actor.getPreferences`, as on the reference. Cocoon refuses them. See
  [Moderation](services/moderation.md).

## Spaces

[Spaces](spaces.md) is Cocoon's page and describes Cocoon. Space and memberspace writes also have the reference's
rate limits when `KAKUNA_RATE_LIMITS_ENABLED` is on, along with every other limit. See
[Rate limits](services/rate-limits.md).

## Known differences

What kakuna still answers differently from the reference, and why, is listed in
[`.ditto.yml`](https://github.com/socialdept/kakuna-pds/blob/main/.ditto.yml), which ditto checks on every run.
