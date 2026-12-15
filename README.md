# kakuna

An AT Protocol PDS in Go, held to the reference PDS by a conformance harness.

kakuna is a fork of [Cocoon](https://github.com/haileyok/cocoon) that answers the way the reference PDS does. Every
change is checked by [ditto](https://github.com/socialdept/ditto), which runs the same calls against kakuna and the
reference PDS and compares the answers. It adds what an operator needs to run a PDS in production: graceful shutdown,
encrypted backups with the keys in them, moves to and from the reference PDS and between SQLite and PostgreSQL,
moderation through Ozone, the reference's rate limits, app passwords, and a choice of sign-in and account pages. To
learn all about it, head over to [the documentation](https://socialde.pt/docs/kakuna-pds).

> [!IMPORTANT]
> kakuna is in beta. Read the release notes before you upgrade, since a new version can upgrade the database in a way
> an older one cannot read.

Here are a few short examples of what you can do.

Start a PDS with SQLite behind Caddy, after filling in `.env`:

```sh
docker compose up -d
```

Write a backup, with the database and both key files, to a zip:

```sh
docker compose exec kakuna /cocoon backup --out /data/cocoon/backup.zip
```

See what a move to the reference PDS would carry over, before writing its data directory:

```sh
docker compose run --rm --no-deps --entrypoint /cocoon kakuna export --dry-run
```

Change a setting while the PDS runs:

```sh
curl -u admin:$COCOON_ADMIN_PASSWORD https://pds.example.com/xrpc/garden.kakuna.admin.updateSettings \
  -H 'Content-Type: application/json' -d '{"settings":{"COCOON_REQUIRE_INVITE":"false"}}'
```

Serve the reference PDS's own sign-in, consent and account pages:

```sh
KAKUNA_FRONTEND=reference
```

## Documentation

You'll find the documentation on [https://socialde.pt/docs/kakuna-pds](https://socialde.pt/docs/kakuna-pds).

Find yourself stuck using kakuna? Found a bug? Do you have general questions or suggestions for improving it? Feel
free to [create an issue on GitHub](https://github.com/socialdept/kakuna-pds/issues).

## Testing

```sh
go vet ./...
go test -race ./...
```

The conformance check builds the development image and runs ditto against it, as
[KAKUNA.md](KAKUNA.md#syncing-with-upstream) describes.

## Contributing

kakuna follows Cocoon closely and merges its releases. [KAKUNA.md](KAKUNA.md) has the rules every change follows, so
that those merges stay small.

## License

The MIT License (MIT). See [LICENSE](LICENSE) for more information.
