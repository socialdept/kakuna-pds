# Moderation

kakuna trusts one moderation service, such as an Ozone instance, and sends reports to it, as the reference PDS does
with `PDS_MOD_SERVICE_*` and `PDS_REPORT_SERVICE_*`.

```sh
KAKUNA_MOD_SERVICE_URL=https://ozone.example.com
KAKUNA_MOD_SERVICE_DID=did:plc:...
```

A URL without its DID stops the PDS at startup.

Cocoon's own `COCOON_MOD_PROXY` and `COCOON_REPORT_PROXY` also route Ozone calls and reports. Each names the service as
`did#serviceId`, and its address comes from its DID document. Where both are set, kakuna's settings are used. Only
kakuna's give the service moderator access and preference reads. With neither set, a report or an Ozone moderation
call that names no service with `atproto-proxy` is answered 400 `InvalidRequest` (No service configured for the
method).

- **Reports:** `com.atproto.moderation.createReport` goes to the report service, `KAKUNA_REPORT_SERVICE_URL` and
  `KAKUNA_REPORT_SERVICE_DID`, which default to the moderation service.
- **Ozone calls:** `tools.ozone.*` calls that name no service with `atproto-proxy` go to the moderation service.
- **Moderator access:** tokens the moderation service signs for this PDS can call the moderator admin methods below.
  Like the reference, they do not open taken-down or deactivated content to sync, which only the admin password does.
- **Preferences:** the moderation service can read any account's `app.bsky.actor.getPreferences`, named with a `did`
  parameter, as on the reference. The call cannot be sent on to another app view with `atproto-proxy`.

## Takedowns

`com.atproto.admin.updateSubjectStatus` takes down an account, a record or a blob, and `getSubjectStatus` reads it
back.

- **A taken-down account** cannot sign in, through the API or the account and OAuth pages, and its invite codes are
  refused at sign-up. As on the reference, `createSession` with `allowTakendown` gives it a session that can only do
  what moving away needs, such as `getServiceAuth`, `sync.getRepo` and `signPlcOperation`.
- **A taken-down record** is not found by `getRecord` and is left out of `listRecords`. `sync.getRecord` and `getRepo`
  still serve it, since it is still in the repo.
- **A taken-down blob** is not found by `getBlob`, cannot be uploaded again and cannot be put in another record.
  `listBlobs` still lists it.

Unlike on the reference, `getRecord` and `getBlob` still serve a taken-down record or blob to a request with the admin
password, so it can be reviewed.

## Admin methods

Methods marked moderator accept the admin password or a token from the moderation service. The rest take the admin
password only.

| Method | Who |
| --- | --- |
| `com.atproto.admin.getSubjectStatus`, `updateSubjectStatus` | moderator |
| `com.atproto.admin.getAccountInfo`, `getAccountInfos` | moderator |
| `com.atproto.admin.sendEmail` | moderator |
| `com.atproto.admin.getInviteCodes`, `disableInviteCodes` | moderator |
| `com.atproto.admin.disableAccountInvites`, `enableAccountInvites` | moderator |
| `com.atproto.admin.updateAccountHandle`, `updateAccountEmail`, `updateAccountPassword` | admin |
| `com.atproto.admin.deleteAccount` | admin |
| `garden.kakuna.admin.getSettings`, `updateSettings` | admin, see [Live settings](../running/live-settings.md) |
| `garden.kakuna.admin.getStorage`, `getAccountActivity`, `addInviteCodes` | admin, see [Usage](../running/usage.md) |
| `garden.kakuna.admin.getBackup` | admin, see [Backups](../storage/backups.md#downloading-a-backup) |

`updateAccountHandle` runs the same checks as `com.atproto.identity.updateHandle`, except that it allows
[reserved names](../accounts/handles.md#reserved-names), as the reference PDS does.
`updateAccountEmail` stores the address in lowercase, marks it unconfirmed, clears every email code sent to the old
address and turns off the email sign-in code.
