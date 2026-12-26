# Running on SQLite

These settings and notes apply to SQLite, the default database. PostgreSQL has its own durability and memory settings.

## Durability

SQLite runs with `synchronous=NORMAL` by default, as the reference PDS does. A power loss or an OS crash can then lose
the newest writes, but never corrupts the database. On ext4 (Linux 5.4 or newer) and XFS (Linux 5.12 or newer) the disk
stores them about a second later and nobody waits for that, so a crash can cost about the last second, or two to three
seconds under constant full load. On other file systems, including btrfs, ZFS and FUSE mounts, the system stores them
after about half a minute, ZFS after 5 to 10 seconds, and writes may have to wait for it.

`COCOON_SQLITE_SYNCHRONOUS_FULL=true` syncs the disk on every commit, like the reference's
`PDS_SQLITE_SYNCHRONOUS_FULL`. Writers then wait now and then while the write-ahead log is copied into the database, for
up to 2.5 seconds on a slow disk. On a disk that proves fast enough, that copy happens in the background.

kakuna's image builds SQLite with `fdatasync`, as Cocoon's does, so a sync writes the file's data without its metadata.
The startup log line `connected to SQLite database` says whether it is on.

## Memory mapping

kakuna reads the database through a memory mapping by default, which takes less of the CPU once all of the file is in
memory. It needs 64-bit Linux and a file system that allows it. When the system needs the memory for other things,
kakuna goes back to system calls until the file is in memory again. It checks after a minute, then less and less often,
but at least once an hour, and the log says each change.

With a mapping the process looks larger (RSS) by the parts of the database it has read, but that memory is the system's
page cache. On ZFS it is a second copy of what ZFS caches itself, so `COCOON_SQLITE_MMAP=false` can be the better choice
there.

## Reading the file into memory

At startup, and some minutes before each backup, kakuna reads the database file once from front to back (on Linux), so
the system has it in memory. On a spinning disk this makes a large difference: without it each request waits for one
place on the disk after another, and a backup of 1 GB takes a quarter of an hour or more instead of half a minute.

It only reads the file when it is smaller than the available memory, which is capped by a container's memory limit. Give
the server, or its container, more memory than `cocoon.db`, plus some for kakuna itself. Twice the database is better,
since the copy a backup makes is as large and otherwise pushes parts of the database out. The log says at each start
whether the file was read. The system gives that memory up when other programs need it.

## The write-ahead log

SQLite writes to a log beside the database first (`cocoon.db-wal`), and kakuna copies it into the database in the
background. Leave room for it:

- Under constant full load it grows to about 400 MB, or 600 MB on a very slow disk.
- While a backup runs it grows by everything written meanwhile. At 46 GB on an NVMe disk the copy took 8.5 minutes,
  and with 50 new posts a second the log grew to 3 GB.
- From 225 MB on, writes may wait for the disk if it cannot keep up. On a slow disk they wait longer and longer under
  constant full load, in the end for half a minute or more. That is what keeps the log from growing further.

SQLite reuses the file but never shrinks it, not even at a restart. This gives the space back, also while kakuna runs,
though writes may wait for a moment:

```sh
sqlite3 ./data/cocoon.db 'PRAGMA wal_checkpoint(TRUNCATE)'
```

Run it when no backup is running. During one it gives nothing back, and if the program running it has a busy timeout,
every write waits for that long. The same goes for `FULL` and `RESTART`. The image does not include `sqlite3`, so run
it on the host.
