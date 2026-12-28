# Monitoring

## Health check

`/xrpc/_health` runs `select 1` against the database and answers 503 `Service Unavailable` when it fails. The compose
files use it as the container's health check. While S3 backups are on, it also reports the last backup:

```json
{"version": "kakuna v0.1.1", "backup": {"lastSuccess": "2026-12-05T18:00:02Z", "stale": false}}
```

`version` is kakuna and the release tag the image was built from. A build between releases adds the number of
commits since that tag and the commit, as in `kakuna v0.1.1-3-g1a2b3c4`.

`stale` is true when no backup has finished in the last 2 hours. The health check still answers 200, so a supervisor
does not restart a PDS that is otherwise fine. Alert on `stale`, or on the backup metrics.

Until `COCOON_SPACES_MIGRATION` is `complete`, the health check also reports the Spaces key migration's progress in
`spacesMigration`.

## Metrics

Prometheus metrics are served at `/metrics` on `METRICS_LISTEN_ADDRESS`, `0.0.0.0:6009` by default. The same listener
serves Go's pprof profiler, so keep it on loopback or a private network. See
[Installation](../getting-started/installation.md#what-the-compose-file-sets).

| Metric | What it measures |
| --- | --- |
| `kakuna_backup_last_success_timestamp_seconds` | When the last S3 backup finished, as a Unix time, or 0 when there has been none. |
| `kakuna_backup_failures_total` | Backups that failed to build or upload. |
| `kakuna_relays_connected` | Open `subscribeRepos` connections. |
| `kakuna_relay_sends` | Frames sent to `subscribeRepos` connections, by `kind`. |
| `kakuna_relay_request_crawl_total` | `requestCrawl` calls to each relay in `COCOON_RELAYS`, by `relay` and `result`. |
| `kakuna_repo_operations` | Repo operations, by `kind`. |
| `kakuna_outbound_requests_total`, `kakuna_outbound_request_duration_seconds` | Requests the PDS makes to other services, by `service`, `host` and `result`. Each retry and redirect counts. |
| `kakuna_account_webhook_dropped_total` | Account webhook deliveries dropped after failing for a day. See [Account webhook](../services/account-webhook.md). |
| `kakuna_unix_socket_no_client_ip_total` | Requests on a Unix socket with no client address, by `reason`. See [Over a Unix socket](../services/rate-limits.md#over-a-unix-socket). |

The backup metrics are served while hourly S3 backups are turned on, on SQLite and PostgreSQL. A backup download that
fails to build also counts in `kakuna_backup_failures_total`.

Every HTTP request is counted and timed under the `kakuna_` prefix, such as `kakuna_requests_total` and
`kakuna_request_duration_seconds`. The Go runtime and process metrics (`go_*`, `process_*`) are served too. Before kakuna 0.1.2, Cocoon's metrics and the
request metrics used the `cocoon_` prefix. Two firehose counters still do: `cocoon_events_enqueued_for_broadcast_total`
and `cocoon_events_broadcast_total`.

## What to watch

- **Health:** `/xrpc/_health` answering anything but 200, or `backup.stale` true.
- **Backups:** `kakuna_backup_failures_total` going up, or the last success older than 2 hours. Failures are logged
  with the error and the time of the last good backup. In Prometheus,
  `time() - kakuna_backup_last_success_timestamp_seconds > 3 * 3600` alerts after three hours without one. Choose
  more if uploads take longer.
- **Admin password:** each request it was accepted for is logged as `admin password used`. See
  [Limits that always apply](../services/rate-limits.md#limits-that-always-apply).
- **Refused requests:** a request answered with an XRPC error logs it under `xrpcError`, as its `error` name and
  `message`, so refusals with the same status, such as two kinds of 401, can be told apart. A 5xx logs only the name.
  Each request line also has the client's `user-agent`, when it sent one.
- **Unix socket:** warnings that requests reached the socket without a client address. See
  [Over a Unix socket](../services/rate-limits.md#over-a-unix-socket).
- **Disk:** the size of the data directory and the S3 buckets. The daily blob sweep logs `swept blobs` with what it
  deleted. See [Disk space](../storage/disk-space.md).
- **Startup:** a container that restarts in a loop, which is how a failed migration shows. See
  [Startup and shutdown](startup-and-shutdown.md).
