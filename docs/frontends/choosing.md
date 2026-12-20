# Choosing a frontend

The pages that answer `/oauth/authorize` and `/account` are a frontend kakuna serves, picked with `KAKUNA_FRONTEND`.
The routes, the API behind the pages and their safety checks stay the same whichever one is set.

Every frontend reads the reference PDS's branding settings, such as `PDS_SERVICE_NAME`, `PDS_LOGO_URL` and
`PDS_PRIMARY_COLOR`, so a name, a logo and colors need no frontend of your own. See
[Branding](../getting-started/configuration.md#branding).

| Value | Pages |
| --- | --- |
| `kakuna` | The [starter kit](https://github.com/socialdept/kakuna-frontend), which looks and reads like the reference PDS's pages and adds authenticator app, YubiKey and backup code settings. The image ships its build and sets this value. |
| `reference` | The reference PDS's own pages, `@atproto/oauth-provider-ui` 0.11.7. See [The reference pages](#the-reference-pages) for the two things they do not cover. |
| An absolute path | Any other frontend, built into that folder. See [Writing a frontend](contract.md). |
| `cocoon` | Cocoon's server-rendered pages. The default for a binary built without the image, since it has no other pages. |

With any value other than `cocoon`, the authorize page handles the OAuth `prompt` parameter as the reference does:
`none`, `login`, `consent`, `select_account` and `create`. A public client, one that does not authenticate to the PDS,
is asked for consent on every request and cannot use `prompt=none`. Cocoon's pages ignore `prompt`, and the server
metadata leaves out `prompt_values_supported` while they are in use.

## The reference pages

kakuna answers every call the reference pages make the way the reference PDS does, so they work for signing in, signing
up, approving apps, resetting passwords and managing the account. Two things are kakuna's own and the reference pages
do not know them:

- **Setting up a second factor other than emailed codes.** The pages have no screens to add or remove an authenticator
  app or a YubiKey, or to create backup codes. Accounts can only have the ones set up before the switch.
- **Signing in with one.** The pages ask for an emailed code. An account with an authenticator app, a YubiKey or
  backup codes signs in by entering that code in the same field, which the pages still label as the emailed code.

The starter kit covers both. A frontend that needs them follows the second factor part of [Writing a
frontend](contract.md#kakunas-additions).

## Serving your own build

Fork the starter kit or write a frontend from scratch, build it, and put the output in an image built from kakuna's:

```dockerfile
FROM ghcr.io/socialdept/kakuna-pds:0.3
COPY dist /opt/my-frontend
ENV KAKUNA_FRONTEND=/opt/my-frontend
```

A volume works the same way. kakuna checks the build when it starts and stops with an error when it fails any of the
[checks](contract.md#checks). `cocoon frontend check <dir>` runs the same checks on a folder and prints every reason it
would be refused.
`cocoon frontend preview <dir>` serves the build with sample accounts, so each page can be looked at before a server
runs it. See [Previewing](contract.md#previewing).

## Swapping a frontend on a running server

kakuna reads the frontend again, with no restart:

- on `SIGHUP`, such as `docker kill --signal HUP <container>`
- on a page load after `bundle-manifest.json` or `kakuna-frontend.json` changed, or after the folder `KAKUNA_FRONTEND`
  points to changed. Page loads look at most once a second.

A new build goes through every check before it is served. When it fails one, the server logs every reason and keeps
serving the build it had, so a bad build never takes the pages down. Only a build that fails at start-up stops the
server.

The swap is atomic: a page gets all of the old build or all of the new one. The old build's files are kept in memory
and still served for an hour after the swap, so a page opened just before it can still load the chunks it imports
later.

To swap builds on a mounted volume, put each build in a folder of its own and point `KAKUNA_FRONTEND` at a symlink to
the current one. Mount the parent folder, since a mount of the build folder itself keeps showing the old files after
the folder is replaced. kakuna follows the symlink again on every reload.

```sh
# /frontends is mounted into the container, and KAKUNA_FRONTEND=/frontends/current
cp -r dist /frontends/3f9a2c
ln -sfn 3f9a2c /frontends/current.new && mv -T /frontends/current.new /frontends/current
docker kill --signal HUP kakuna-pds
```

Renaming a new link over the old one changes it in one step, so a page load never finds the link missing. The signal
is optional, since the next page load notices the new folder. Writing a new build into the folder that is being served
also works, as `vite build --watch` does, and a build that is only half written is read again 10 seconds later.

A fork of the starter kit can also replace the one the image builds. Build `kakuna.Dockerfile` with
`--build-context frontend-src=<folder of the fork>`, and `KAKUNA_FRONTEND=kakuna` serves it.
