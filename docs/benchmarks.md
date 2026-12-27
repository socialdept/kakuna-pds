# Benchmarks

kakuna and the reference PDS, measured with the same load on the same machine, each in a container limited to half a
CPU and 1 GB of memory.

| | Reference PDS 0.7.1 | kakuna | kakuna against the reference |
| --- | ---: | ---: | ---: |
| `createRecord` per second | 7.4 | 64.9 | 8.8 times |
| `createRecord` p50 | 1,475 ms | 196 ms | |
| `applyWrites` per second | 4.7 | 41.3 | 8.8 times |
| `putRecord` per second | 3.2 | 26.0 | 8.1 times |
| `deleteRecord` per second | 3.2 | 32.6 | 10 times |
| `getRecord` per second | 10.6 | 197 | 19 times |
| `getRecord` p50 | 190 ms | 12 ms | |
| `listRecords` per second | 5.7 | 108 | 19 times |
| `describeRepo` per second | 3.4 | 63.3 | 19 times |
| `com.atproto.sync.getRecord` per second | 5.2 | 99.4 | 19 times |
| `com.atproto.sync.getRecord` p50 | 3,108 ms | 16 ms | |
| `getRepo` per second | 3.7 | 26.8 | 7.2 times |
| `getRepo` of a 100,000 record repo, p50 | 66 s | 20.5 s | 3.2 times as fast |
| Writes to a 100,000 record repo, per second | 15.6 | 57.9 | 3.7 times |
| `getRecord` on a small account during those writes, per second | 15.7 | 153 | 9.8 times |
| Firehose events per consumer in 60 s, 8 consumers | 32 | 7,704 | 240 times |
| `getTimeline` through the PDS to an AppView, per second | 6.1 | 333 | 55 times |
| `getProfile` through the PDS to an AppView, per second | 4.3 | 249 | 58 times |
| Seeding 1,000,000 records, per second | 178 | 3,666 | 21 times |
| Creating 1,000 accounts | 221 s | 294 s | 0.75 times |
| Data after seeding | 1,982 MB | 1,746 MB | |
| Process memory, most used | 426 MB | 224 MB | |

Account creation is the one place the reference is faster. kakuna hashes each new password twice, once for Cocoon and
once in the reference's format, so the account can [move to the reference PDS](storage/reference-pds.md) later with its
password.

## How it was measured

The load comes from the `bench` command of [ditto](https://github.com/socialdept/ditto), the conformance harness kakuna
is checked with, from version 0.2.16. Its [benchmarks page](https://github.com/socialdept/ditto/blob/main/docs/running/bench.md)
lists every option and what each workload does.

| | |
| --- | --- |
| Images | `ghcr.io/bluesky-social/pds:0.4.7001` (`@atproto/pds` 0.7.1), and kakuna built from `kakuna.Dockerfile` on 2026-12-25 |
| Limits | `--cpus 0.5 --memory 1g` for each PDS |
| Data | Size S, seed `s1`: 1,000 accounts and 1,000,000 records, among them repos of 100,000 records |
| Load | 32 loops for 60 seconds per workload: writes, reads, sync, writes beside a large repo, firehose, AppView forwarding |
| Machine | Docker Desktop on an Intel Core i7-9750H with 16 GB of memory |

Both runs were on 2026-12-25, and their workloads ran with nothing else under load on the machine. Each figure is from
one run. Repeat runs of one build on this machine differ by about 10%.

To run it yourself, from a ditto checkout at 0.2.16 or later:

```sh
bun src/cli.ts bench cocoon --image <kakuna image> --size S --seed s1 --cpus 0.5 --memory 1g \
  --env KAKUNA_DEV_MODE=true
```

This runs the reference first, at the version ditto pins, then kakuna. Add `--candidate-only` to run only
kakuna, for comparing a new build against an earlier run.

`KAKUNA_DEV_MODE` lets kakuna reach the bench's PLC directory and stub services over plain HTTP. It does not change
how records are read or written.
