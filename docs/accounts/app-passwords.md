# App passwords

An app password lets a person sign in to an app without giving it their account password. App passwords are
deprecated in atproto, and Cocoon does not add them for that reason. The reference PDS still serves them, so kakuna
has them too, with the same methods, password format and rules.

| Method | What it does |
| --- | --- |
| `com.atproto.server.createAppPassword` | Makes a password with a name, optionally privileged. The password is shown once. |
| `com.atproto.server.listAppPasswords` | Lists the account's app passwords by name, newest first. |
| `com.atproto.server.revokeAppPassword` | Deletes one by name and ends every session made with it. |

These three need a session made with the account password. An OAuth session gets 403, and a session made with an app
password gets `InvalidToken`. Each name can be used once per account.

## What a session made with one can do

Signing in with `com.atproto.server.createSession` and an app password works like signing in with the account
password, with these differences:

- The session's scope is `com.atproto.appPass`, or `com.atproto.appPassPrivileged` for a privileged password.
- The email sign-in code is not asked for, even when the account has it turned on.
- A refreshed session keeps the app password it was made with.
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
- Without the privileged flag, `com.atproto.server.getServiceAuth` refuses tokens for `chat.bsky.*` methods and for
  `com.atproto.server.createAccount`. This is what keeps an app password out of direct messages.

## Storage

App passwords are kept in `kakuna_app_passwords`, hashed with scrypt the way the reference PDS hashes them. Deleting an
account deletes its app passwords and their sessions.
