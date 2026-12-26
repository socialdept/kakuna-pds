# Handles

## Reserved names

A handle on one of the PDS's own handle domains (`COCOON_HANDLE_DOMAINS`, or the hostname when it is unset) cannot use a
reserved name, or the PDS's own hostname. The request is answered `HandleNotAvailable`, as the reference PDS answers it.
The name before the domain must also be 3 to 18 characters long, with no dot.

The list is the reference PDS's own, about a thousand names: atproto and service terms such as `admin`, `support` and
`abuse`, and the names of well-known people and organizations. It is in `internal/handles/reserved.txt` and is built
into the binary. Updating the list requires a full rebuild.

The check runs on `com.atproto.server.createAccount` and `com.atproto.identity.updateHandle`. An admin's
`com.atproto.admin.updateAccountHandle` skips it, as in the reference PDS, so an admin can give a reserved name to an
account. The length and character checks still apply.

Handles on other domains, which the account proves through DNS or `/.well-known/atproto-did`, are not checked against
the list.

## Slurs

Every new handle, on any domain, is also checked against the reference PDS's slur patterns, as written and with its
dots, hyphens and underscores taken out. A match is answered `InvalidHandle` (Inappropriate language in handle). Setting
the handle an account already has is not checked again, and an admin's `updateAccountHandle` skips this check too.

## Taken handles

Two sign-ups that ask for the same handle or email address at the same moment both pass the availability check.
The account is created in one transaction, so the second one is answered with the same error the check gives,
`HandleNotAvailable` for a handle and `InvalidRequest` for an email address, and leaves nothing behind.

A new account's email address is stored in lowercase and matched in any case, so `Alice@example.com` and
`alice@example.com` are the same address.
