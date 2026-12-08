# Monitoring

## Health check

`/xrpc/_health` runs `select 1` against the database and answers 503 `Service Unavailable` when it fails. The compose
files use it as the container's health check. While S3 backups are on, it also reports the last backup:

```json
{"version": "cocoon dev", "backup": {"lastSuccess": "2026-12-05T18:00:02Z", "stale": false}}
```

`stale` is true when no backup has finished in the last 2 hours. The health check still answers 200, so a supervisor
does not restart a PDS that is otherwise fine. Alert on `stale`, or on the backup metrics.

## Metrics

Prometheus metrics are served at `/metrics` on `METRICS_LISTEN_ADDRESS`, `0.0.0.0:6009` by default. The same listener
serves Go's pprof profiler, so keep it on loopback or a private network. See
[Installation](../getting-started/installation.md#keep-the-app-and-metrics-off-the-network).

| Metric | What it measures |
| --- | --- |
| `kakuna_backup_last_success_timestamp_seconds` | When the last S3 backup finished, as a Unix time. |
| `kakuna_backup_failures_total` | Backups that failed to build or upload. |
| `cocoon_relays_connected` | Relays connected, by host. |
| `cocoon_relay_sends` | Events sent to each relay. |
| `cocoon_repo_operations` | Repo operations. |

The Go runtime and process metrics (`go_*`, `process_*`) are served too.

## What to watch

- **Health:** `/xrpc/_health` answering anything but 200, or `backup.stale` true.
- **Backups:** `kakuna_backup_failures_total` going up, or the last success older than 2 hours. Failures are logged
  with the error.
- **Disk:** the size of the data directory and the S3 buckets. The daily blob sweep logs `swept blobs` with what it
  deleted. See [Disk space](../storage/disk-space.md).
- **Startup:** a container that restarts in a loop, which is how a failed migration shows. See
  [Startup and shutdown](startup-and-shutdown.md).
