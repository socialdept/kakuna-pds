# kakuna

kakuna is a fork of [Cocoon](https://github.com/haileyok/cocoon) held to the reference PDS by
[ditto](https://github.com/socialdept/ditto). Upstream moves fast, so every change here has to survive a merge of
it. These rules keep the fork small enough to carry.

## Rules

1. **Our code goes in our own files.** New logic lives in `kakuna_<area>.go` in the package it belongs to, with its
   tests in `kakuna_<area>_test.go`. Models go in `models/kakuna.go`. Upstream never touches these files, so they never
   conflict.
2. **Upstream files get hooks, not bodies.** Where behavior has to change, the upstream file gets one call into our
   code, marked with a `// kakuna` comment on that line. `grep -rn '// kakuna'` lists every place the fork touches
   upstream.
3. **A small fix may stay inline.** A fix of 5 lines or fewer in one place, inside one function, is edited in place and
   marked the same way. A hook around a two-line fix is harder to read than the fix.
4. **Busy upstream files get at most one hook each.** `server/server.go`, `server/repo.go`,
   `server/handle_oauth_token.go` and `models/models.go` change in most upstream releases. `server.go`'s hook is the
   `s.kakunaSetup()` call in `New`, so our routes, middleware and renderer changes go in there, and our tables go in
   through one entry in the `AutoMigrate` list.
5. **No drive-by changes to upstream code.** No reformatting, renaming, reordering, comment fixes or import cleanup.
   Every changed line is a line that can conflict.
6. **`main` is ours, and one fix is one commit on it.** `main` is the default branch and releases are tagged from it.
   It is never rebased or force-pushed. Work happens on `feature/*` or `bug/*` branches and lands on `main` as one
   squashed commit per fix, named for what it fixes and removing its own `.ditto.yml` entries. A single commit can be
   read, reverted or sent upstream on its own.
7. **Upstream files stay as they are.** The README, AGENTS.md, docs, compose files and Dockerfile are upstream's. The
   fork's own material lives in new files: this one, `CLAUDE.md` and `.ditto.yml`. The Dockerfile's
   `COPY ./.ditto.yml /` line is the one exception.
8. **Dependencies stay as they are.** A new Go module is added only when a fix needs one.
9. **Our settings start with `KAKUNA_`.** Every environment variable the fork adds is named `KAKUNA_<NAME>`, so it
   never collides with a `COCOON_` one and it is clear which settings upstream does not know. Our code reads them
   itself, so `cmd/cocoon/main.go` and the server's config stay upstream's. Each one is listed under Configuration.
10. **Clear bug fixes are offered upstream.** The fix's commit is cherry-picked onto a branch from `upstream/main`.
   Once Cocoon merges it, the next sync brings in their version: keep theirs where the two conflict, and drop any
   leftover `// kakuna` marks for it. Opening a pull request on Cocoon is Miguel's call each time.

## Syncing with upstream

Cocoon is the `upstream` remote. A sync merges it into `main` on its own branch, so the merge is checked before it
lands.

```sh
git fetch upstream
git switch -c feature/sync-upstream main
git merge upstream/main
```

Conflicts should only come from hooks. Resolve them, then check every touch point with `grep -rn '// kakuna'`.
`git diff upstream/main...main` shows everything the fork changes at any time.

```sh
docker build -t kakuna:dev .
bun ~/Developer/ditto/src/cli.ts ci cocoon --image kakuna:dev
```

A run that exits 0 means the fork still holds, and the sync branch is merged into `main` without squashing, so the
upstream history stays intact. An `xpass` means upstream fixed something we expected to fail: remove its
`.ditto.yml` entry, and our code for it if there is any, on the sync branch.

## Configuration

| Variable | Purpose |
| --- | --- |
| `KAKUNA_MAIL_WEBHOOK_URL` | Sends every email to this URL as a webhook in place of SMTP. |
| `KAKUNA_MAIL_WEBHOOK_SECRET` | Signs each webhook request. Required when the URL is set. |
| `KAKUNA_THEME_DIR` | A theme directory for the account and OAuth pages. |

### Theme

The account pages (`/account/...`) and the OAuth sign-in and consent pages are Go templates in `server/templates`
with one stylesheet in `server/static`. A theme directory replaces any of them without a rebuild:

- `templates/*.html` is parsed after the built-in templates. A file named like a built-in page (`signin.html`,
  `authorize.html`) replaces that page. A `{{ define "name" }}` block replaces the built-in block of the same name,
  such as `meta`, `brand` or `logo` from `partials.html`, whatever file it is in.
- `static/` is served at `/static/` ahead of the built-in files. `static/style.css` replaces the stylesheet, and any
  other file (fonts, images) is served beside it.

A theme that is missing, empty or does not parse stops the server from starting. Dev builds read the theme again on
every render.

A replaced page keeps the built-in page's data and form fields. Upstream changes them from time to time, so compare a
theme's pages with `server/templates` after each sync.

### Mail webhook

With `KAKUNA_MAIL_WEBHOOK_URL` set, every email the PDS would send is POSTed there as JSON and SMTP is not used. The
host app sends the email itself, in its own design and name. A response outside 2xx, or no response within 10
seconds, is an error, handled the same way as a failed SMTP send. There are no retries, since the person can ask for
a new code.

```json
{
  "id": "0b0f6c1e-4f9a-4d8e-9c43-5d0e6f1a2b3c",
  "type": "password_reset",
  "to": "alice@example.com",
  "did": "did:plc:...",
  "handle": "alice.example.com",
  "code": "ABCDE-12345",
  "expires_at": "2026-11-30T23:10:00Z",
  "hostname": "pds.example.com"
}
```

`type` is one of `welcome`, `email_verification`, `password_reset`, `plc_operation`, `email_update`, `two_factor`
or `account_delete`. `welcome` has no `code` and no `expires_at`. `did` is left out when no account has that address.
`email_update` goes to the current address.

`id` is a UUID unique to each email, also sent as the `Kakuna-Id` header. A request with an `id` the host app has
already accepted is a duplicate and can be answered 2xx without sending again.

Each request carries `Kakuna-Timestamp` (Unix seconds) and `Kakuna-Signature`, which is `sha256=` followed by the hex
HMAC-SHA256 of `<timestamp>.<body>` keyed with `KAKUNA_MAIL_WEBHOOK_SECRET`. Check the signature against the raw body
and refuse old timestamps.

## Known results

`.ditto.yml` lists every scenario kakuna still fails, with the reason. A fix removes its entries in the same commit, so
the file is always the list of what is left.
