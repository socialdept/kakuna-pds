# App passwords

An app password lets a person sign in to an app without giving it their account password. App passwords are
deprecated in atproto, and the reference PDS still serves them. kakuna serves Cocoon's, with the same methods, password
format and rules as the reference.

| Method | What it does |
| --- | --- |
| `com.atproto.server.createAppPassword` | Makes a password with a name, optionally privileged. The password is shown once. |
| `com.atproto.server.listAppPasswords` | Lists the account's app passwords by name, newest first. |
| `com.atproto.server.revokeAppPassword` | Deletes one by name and ends every session made with it. |

An OAuth session gets 403 on all three. `createAppPassword` also needs a session made with the account password, and a
session made with an app password gets `InvalidToken`. Each name can be used once per account.

## What a session made with one can do

Signing in with `com.atproto.server.createSession` and an app password works like signing in with the account
password, with these differences:

- The session's scope is `com.atproto.appPass`, or `com.atproto.appPassPrivileged` for a privileged password.
- The email sign-in code is not asked for, even when the account has it turned on.
- A refreshed session keeps the app password it was made with. A refresh after the app password was revoked is
  refused with `InvalidToken`.
- These methods answer `InvalidToken` (Bad token scope):
  - `com.atproto.server.createAppPassword`
  - `com.atproto.server.activateAccount`
  - `com.atproto.server.deactivateAccount`
  - `com.atproto.server.requestAccountDelete`
  - `com.atproto.server.requestEmailUpdate`
  - `com.atproto.server.getAccountInviteCodes`
  - `com.atproto.repo.importRepo`
  - `com.atproto.identity.signPlcOperation`
  - `com.atproto.identity.requestPlcOperationSignature`
  - `com.atproto.server.updateEmail`
  - Cocoon's `at.hailey.cocoon.createAgent`, which the reference does not have
  - Every `com.atproto.space.*` and `com.atproto.memberspace.*` method except `listWriters`, `authorizeSpaceSync`,
    `notifyRepoUpdate` and `notifyCredentialsRevoked`
- `app.bsky.actor.getPreferences` leaves out `personalDetailsPref`, and `putPreferences` refuses it with
  `InvalidRequest`. Only a session made with the account password reads or sets it.
- Without the privileged flag, `chat.bsky.*` calls through the PDS's proxy are refused with `InvalidToken` (Bad token
  method), and `com.atproto.server.getServiceAuth` refuses tokens for `chat.bsky.*` methods and for
  `com.atproto.server.createAccount`. This is what keeps an app password out of direct messages.

## Storage

App passwords are kept in Cocoon's `app_passwords`, hashed with bcrypt. kakuna also keeps the reference PDS's scrypt
hash of each new one in `kakuna_app_password_scrypts`, made when the password is created, so an export to the reference
PDS carries it. Deleting an account deletes its app passwords and their sessions.

Before 2026-12 kakuna kept app passwords in its own table. The upgrade copies them into `app_passwords` with their
scrypt hash, and they keep working. Sessions made with them end at the upgrade, so their apps sign in again with the
same app password.
