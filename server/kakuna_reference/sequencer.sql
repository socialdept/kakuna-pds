-- The reference PDS 0.7.1 (ghcr.io/bluesky-social/pds:0.4.7001) sequencer database, as its own migrations leave it.
CREATE TABLE IF NOT EXISTS "kysely_migration" ("name" varchar(255) not null primary key, "timestamp" varchar(255) not null);
INSERT INTO kysely_migration VALUES('001','2026-12-14T06:33:25.523Z');
CREATE TABLE IF NOT EXISTS "kysely_migration_lock" ("id" varchar(255) not null primary key, "is_locked" integer default 0 not null);
INSERT INTO kysely_migration_lock VALUES('migration_lock',0);
CREATE TABLE IF NOT EXISTS "repo_seq" ("seq" integer primary key autoincrement, "did" varchar not null, "eventType" varchar not null, "event" blob not null, "invalidated" int2 default 0 not null, "sequencedAt" varchar not null);
CREATE INDEX "repo_seq_did_idx" on "repo_seq" ("did");
CREATE INDEX "repo_seq_event_type_idx" on "repo_seq" ("eventType");
CREATE INDEX "repo_seq_sequenced_at_index" on "repo_seq" ("sequencedAt");
