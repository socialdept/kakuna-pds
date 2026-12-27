# Installation

kakuna runs with Docker Compose, from a checkout of this repository. Copy `.env.example` to `.env`, fill in the
required settings (`COCOON_DID`, `COCOON_HOSTNAME`, `COCOON_CONTACT_EMAIL`, `COCOON_ADMIN_PASSWORD` and
`COCOON_SESSION_SECRET`), and start it:

```sh
docker compose up -d
```

`compose.yaml` runs kakuna's published image, `ghcr.io/socialdept/kakuna-pds`, with SQLite, behind Caddy, which gets
the TLS certificates. `init-keys` writes the rotation key and the JWK to `./keys`, readable by their owner only, and the
database goes in `./data`. A first invite code is written to `./keys/initial-invite-code.txt`.

## Choosing the image

Each release tag publishes the image for amd64 and arm64. A release such as `v0.3.0` is published as `0.3.0`, `0.3`
and `latest`. A prerelease such as `v0.4.0-beta.1` is published only as `0.4.0-beta.1`. The compose files run `0.3`
by default, the newest 0.3 release. Set `KAKUNA_VERSION` in `.env` to run another:

```sh
KAKUNA_VERSION=0.3.0
```

To run a build of the checkout instead, such as a branch with an unreleased fix, build it in place of the published
image:

```sh
docker compose up -d --build
```

The checkout also has Cocoon's `docker-compose.yaml`, which runs Cocoon's published image. Compose reads
`compose.yaml` first, so a plain `docker compose` command uses kakuna's file.

## What the compose file sets

- **Every setting in `.env` reaches the PDS**, so a `KAKUNA_*` setting only needs adding to `.env`.
  [Configuration](configuration.md) lists them all.
- **The PDS listens on `127.0.0.1:8080` and its metrics on `127.0.0.1:6009`.** The service uses the host's network,
  and Caddy serves the PDS to the internet with HTTPS. The metrics listener also serves Go's pprof profiler, so it
  listens on loopback only.
- **Shutdown gets 10 seconds**, which covers `KAKUNA_SHUTDOWN_TIMEOUT`'s default of 8. Raise `stop_grace_period`
  with the timeout. See [Startup and shutdown](../running/startup-and-shutdown.md).

## With PostgreSQL

```sh
docker compose -f compose.postgres.yaml up -d
```

Set `POSTGRES_PASSWORD` in `.env` as well. The PDS, PostgreSQL and Caddy share a compose network, and only Caddy
publishes ports. `KAKUNA_STATE_DIR` is set to `/data/cocoon`, the folder kept on a volume, since there is no SQLite
database folder to default to. The hourly S3 backups dump the database with `pg_dump`. See [Backups and restore](../storage/backups.md). A PDS can move between SQLite and PostgreSQL later, see
[Moving between SQLite and PostgreSQL](../storage/moving-databases.md).

The database and its user are both named `kakuna`. A database created with Cocoon's `docker-compose.postgres.yaml`
uses `cocoon` for both, so set `POSTGRES_USER=cocoon` and `POSTGRES_DB=cocoon` in `.env` to keep using it.

## Moving from Cocoon's compose file

kakuna's compose files use the same `./data` and `./keys` folders and the same `.env`. Stop the old services, then
start kakuna's:

```sh
docker compose -f docker-compose.yaml down
docker compose up -d
```

With PostgreSQL, stop the old services with `-f docker-compose.postgres.yaml` and start kakuna's with
`-f compose.postgres.yaml`, keeping `POSTGRES_USER=cocoon` and `POSTGRES_DB=cocoon` as above.

The services are named `kakuna`, `init-keys`, `create-invite` and `caddy`, so commands that named `cocoon` name
`kakuna` now. Both files take their project name from the checkout's folder, so Caddy keeps its certificates.

## After the first start

Check that `https://<hostname>/xrpc/_health` answers 200, and that the log shows no migration error. Then set up what
[Monitoring](../running/monitoring.md) describes.
