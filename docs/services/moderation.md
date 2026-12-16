# Moderation

kakuna trusts one moderation service, such as an Ozone instance, and sends reports to it, as the reference PDS does
with `PDS_MOD_SERVICE_*` and `PDS_REPORT_SERVICE_*`.

```sh
KAKUNA_MOD_SERVICE_URL=https://ozone.example.com
KAKUNA_MOD_SERVICE_DID=did:plc:...
```

A URL without its DID stops the PDS at startup.

- **Reports:** `com.atproto.moderation.createReport` goes to the report service, `KAKUNA_REPORT_SERVICE_URL` and
  `KAKUNA_REPORT_SERVICE_DID`, which default to the moderation service.
- **Ozone calls:** `tools.ozone.*` calls go to the moderation service.
- **Moderator access:** tokens the moderation service signs for this PDS can call the moderator admin methods below.
  Like the reference, they do not open taken-down or deactivated content to sync, which only the admin password does.
- **Preferences:** the moderation service can read any account's `app.bsky.actor.getPreferences`, named with a `did`
  parameter, as on the reference. The call cannot be sent on to another app view with `atproto-proxy`.

## Takedowns

`com.atproto.admin.updateSubjectStatus` takes down an account, a record or a blob, and `getSubjectStatus` reads it
back.

- **A taken-down account** cannot sign in, through the API or the account and OAuth pages, and its invite codes are
  refused at sign-up.
- **A taken-down record** is not found by `getRecord` and is left out of `listRecords`. `sync.getRecord` and `getRepo`
  still serve it, since it is still in the repo.
- **A taken-down blob** is not found by `getBlob` and cannot be uploaded again. `listBlobs` still lists it.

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
