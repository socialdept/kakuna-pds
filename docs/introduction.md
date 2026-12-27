# Introduction

kakuna is an AT Protocol PDS, a fork of [Cocoon](https://github.com/haileyok/cocoon) that is held to the reference
PDS's behavior by the [ditto](https://github.com/socialdept/ditto) conformance harness. It keeps Cocoon's settings and
data, and has its own image and compose files with what an operator needs to run it in production.

On top of Cocoon, kakuna:

- stops gracefully on SIGTERM, refuses to start on a failed migration, and checks the database in its health check
- puts both key files in each S3 backup, can encrypt the backup with a password, and reports a stale backup
- writes a backup on demand, and restores one into an empty database
- moves a whole PDS to and from the reference PDS's data directory, and between SQLite and PostgreSQL
- deletes blob data left behind by deleted accounts and blobs no record uses
- versions its own tables, and refuses to start on a database a newer version has upgraded
- changes some settings while it runs, through two admin methods
- reports each account's storage and recent writes, lists accounts, and adds invite codes in an operator's own format
- trusts a moderation service (Ozone) and sends reports to it, with record and blob takedowns
- has app passwords, with the reference's limits on what a session made with one can do
- serves the reference PDS's own sign-in, consent and account pages, a starter kit of its own, or any frontend built
  to its contract
- refuses the reference's reserved handles
- has the `com.atproto.admin` account and invite methods
- applies the reference PDS's rate limits
- can hand every email to a signed webhook in place of SMTP, and report account changes to another signed webhook
- validates records against their lexicons, and refuses records that point at blobs the account does not hold
- answers with the reference's error names

Every setting kakuna adds starts with `KAKUNA_`. Cocoon's `COCOON_*` settings work as they do in Cocoon, and
[Configuration](getting-started/configuration.md#cocoons-settings) lists them.

## A first look

Start a PDS with SQLite behind Caddy, after filling in `.env`:

```sh
docker compose up -d
```

Write a backup, with the database and both key files, to a zip:

```sh
docker compose exec kakuna /cocoon backup --out /data/cocoon/backup.zip
```

Serve the reference PDS's own sign-in, consent and account pages by setting this in `.env`:

```sh
KAKUNA_FRONTEND=reference
```

## Documentation

Start with [Installation](getting-started/installation.md), then [Configuration](getting-started/configuration.md).
The docs are grouped by area, and each group has an index of its own:

- **[Getting started](getting-started/README.md)**: [Installation](getting-started/installation.md),
  [Configuration](getting-started/configuration.md)
- **[Running a PDS](running/README.md)**: [Startup and shutdown](running/startup-and-shutdown.md),
  [Monitoring](running/monitoring.md), [Live settings](running/live-settings.md), [Usage](running/usage.md),
  [Upgrades](running/upgrades.md)
- **[Data](storage/README.md)**: [Backups and restore](storage/backups.md), [Keys and state files](storage/keys.md),
  [Moving between SQLite and PostgreSQL](storage/moving-databases.md),
  [Moving to and from the reference PDS](storage/reference-pds.md), [Running on SQLite](storage/sqlite.md),
  [Disk space](storage/disk-space.md)
- **[Accounts](accounts/README.md)**: [App passwords](accounts/app-passwords.md), [Handles](accounts/handles.md),
  [Deleting an account](accounts/deleting.md)
- **[Records and blobs](records/README.md)**: [Record validation](records/validation.md), [Blobs](records/blobs.md),
  [Repository imports](records/imports.md)
- **[Frontends](frontends/README.md)**: [Choosing a frontend](frontends/choosing.md),
  [Writing a frontend](frontends/contract.md)
- **[Services](services/README.md)**: [Moderation](services/moderation.md), [Rate limits](services/rate-limits.md),
  [Mail webhook](services/mail-webhook.md), [Account webhook](services/account-webhook.md)
- **[Matching the reference PDS](compatibility.md)**: The fixes to Cocoon's answers that clients may notice.
- **[Spaces](spaces.md)**: permissioned data, matching the reference PDS 0.7.1.
- **[Agents](agents.md)**: Cocoon's agent accounts, which act for a principal account.
- **[Benchmarks](benchmarks.md)**: kakuna and the reference PDS under the same load, at half a CPU and 1 GB.
