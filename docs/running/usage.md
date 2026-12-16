# Usage

An admin can see how much each account stores and what it has written lately, list every account, and add invite
codes of their own. The reference PDS keeps one SQLite file per account, which an admin can read directly. kakuna
keeps every account in one database, so it answers through admin methods behind the admin password.

```sh
curl -u admin:$COCOON_ADMIN_PASSWORD https://pds.example.com/xrpc/garden.kakuna.admin.getStorage
```

| Method | What it does |
| --- | --- |
| `garden.kakuna.admin.getStorage` | Answers `bytes`, the whole database on disk (the SQLite file and its write-ahead log, or the PostgreSQL database), `accounts`, each account's share of it by DID, and `repos`, the size of each account's repo blocks by DID. An account's share is its repo blocks, its records and the blobs kept in the database. Indexes and shared tables are not split by account, so the shares add up to less than `bytes`. Blobs in S3 are not counted. |
| `garden.kakuna.admin.getAccountActivity` | Takes `did` and `limit` (1 to 100, 5 by default). Answers `collections`, each collection the account has records in with `count` and `lastAt`, most records first, and `latest`, the account's newest records as `uri` and `indexedAt`. An unknown account is 400 `NotFound`. |
| `garden.kakuna.admin.addInviteCodes` | Takes `codes`, from 1 to 1,000 codes of letters, digits and single dashes, up to 64 characters each, and `useCount`. Adds each one as an admin code, the same as one `com.atproto.server.createInviteCodes` made, and answers `created`, the codes it added. A code that is already taken is left out. |
| `garden.kakuna.admin.listAccounts` | Takes `limit` (1 to 500, 100 by default), `cursor`, `status` (`active`, `deactivated` or `takendown`) and `since`, an RFC 3339 time that leaves out accounts created before it. Answers `accounts`, ordered by DID, each with `did`, `handle`, `email`, `emailConfirmedAt`, `status`, `takedownRef`, `inviteCode` (the code it signed up with), `createdAt` and `deactivatedAt`. A full page also answers `cursor`, which gets the next page. |

Times are in the reference's format, `2006-01-02T15:04:05.000Z`. A record's time is when its commit was written.
