# Installation

kakuna is set up the way Cocoon is. Follow the
[Quick Start in Cocoon's README](https://github.com/haileyok/cocoon#quick-start-with-docker-compose): copy `.env.example` to `.env`, fill
in the required settings, and start it with Docker Compose. `init-keys` writes the rotation key and the JWK to
`./keys`, readable by their owner only, and the database goes in `./data`.

## Changes to the compose file

The compose files are Cocoon's, so a few lines of `docker-compose.yaml` need changing before the first start.

### Build the image

Each service names Cocoon's published image, `ghcr.io/haileyok/cocoon:latest`, beside its `build:` section. Build it
from this checkout before starting:

```sh
docker compose build
docker compose up -d
```

> [!WARNING]
> Never run `docker compose pull`. It replaces the local build with Cocoon's own image, which runs Cocoon in place of
> kakuna on the same data.

### Keep the app and metrics off the network

The `cocoon` service uses the host's network, so its listeners are reachable on every interface of the host. Bind both
to loopback, where Caddy and the health check reach them:

```yaml
    environment:
      COCOON_ADDR: "127.0.0.1:8080"
      METRICS_LISTEN_ADDRESS: "127.0.0.1:6009"
```

`COCOON_ADDR: ":8080"` serves the PDS to anyone who can reach port 8080, past Caddy and its HTTPS. The metrics listener
defaults to `0.0.0.0:6009` and also serves Go's pprof profiler.

### Pass kakuna's settings

Compose only passes the variables listed under the service's `environment:`. Add each `KAKUNA_*` setting the PDS uses
there, the same way as the `COCOON_*` ones:

```yaml
    environment:
      KAKUNA_BACKUP_PASSWORD: ${KAKUNA_BACKUP_PASSWORD:-}
      KAKUNA_RATE_LIMITS_ENABLED: ${KAKUNA_RATE_LIMITS_ENABLED:-false}
```

[Configuration](configuration.md) lists them all.

## With PostgreSQL

`docker-compose.postgres.yaml` runs the PDS against PostgreSQL. Its app service publishes port 8080 on every interface,
past Caddy, so remove the `ports:` entry under `cocoon`. Caddy reaches the app over the compose network without it.
Set `KAKUNA_STATE_DIR` to `/data/cocoon`, the directory that file keeps on a volume, since there is no SQLite database
directory to default to. Back up PostgreSQL yourself, since kakuna's S3 backups cover SQLite only. See
[Backups and restore](../storage/backups.md).

## After the first start

Check that `https://<hostname>/xrpc/_health` answers 200, and that the log shows no migration error. Then set up what
[Monitoring](../running/monitoring.md) describes.
