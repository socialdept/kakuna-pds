# Choosing a frontend

The pages that answer `/oauth/authorize` and `/account` are a frontend kakuna serves, picked with `KAKUNA_FRONTEND`.
The routes, the API behind the pages and their safety checks stay the same whichever one is set.

| Value | Pages |
| --- | --- |
| `kakuna` | The [starter kit](https://github.com/socialdept/kakuna-frontend), which looks and reads like the reference PDS's pages and adds authenticator app, YubiKey and backup code settings. The image ships its build and sets this value. |
| `reference` | The reference PDS's own pages, `@atproto/oauth-provider-ui` 0.11.3. See [The reference pages](#the-reference-pages) for the two things they do not cover. |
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

Fork the starter kit or write a frontend from scratch, build it, and put the output in an image built from kakuna's
(`kakuna:latest` is the tag `compose.yaml` builds):

```dockerfile
FROM kakuna
COPY dist /opt/my-frontend
ENV KAKUNA_FRONTEND=/opt/my-frontend
```

A volume works the same way. kakuna reads the build when it starts and stops with an error when the folder has no
`bundle-manifest.json` or one of the four pages is missing. With `KAKUNA_DEV_MODE` on, a new build shows up on the next
page load, so `vite build --watch` into a mounted folder works as a development loop.

A fork of the starter kit can also replace the one the image builds. Build `kakuna.Dockerfile` with
`--build-context frontend-src=<folder of the fork>`, and `KAKUNA_FRONTEND=kakuna` serves it.

Branding comes from the reference's `PDS_*` settings in [Configuration](../getting-started/configuration.md#branding-the-reference-pages)
whichever frontend is set.
