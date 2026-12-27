# Writing a frontend

A frontend is the build of a single-page app in the shape `@atproto/oauth-provider-ui` uses. Anything written
against the reference PDS's pages works on kakuna, and kakuna adds a few calls of its own on top. The
[starter kit](https://github.com/socialdept/kakuna-frontend) is one frontend built this way, in Svelte, and the
simplest place to start.

The kit's [conformance suite](https://github.com/socialdept/kakuna-frontend/blob/main/docs/testing/conformance.md) runs any
build through every flow against a running kakuna, with a small driver for the build's own fields and buttons.

## The build

The folder holds a `bundle-manifest.json` and the files it names, all in that folder with no subfolders. The manifest
maps each file name to its details, as the reference's build plugin writes it:

```json
{
  "account-page-B2.js": { "type": "chunk", "name": "account-page", "isEntry": true, "mime": "application/javascript" },
  "main-E5.css": { "type": "asset", "mime": "text/css" }
}
```

Four entry chunks are required, by `name`:

| Entry | Drawn for |
| --- | --- |
| `authorization-page` | `/oauth/authorize`: sign-in, account picker, sign-up, consent |
| `account-page` | `/account` and everything under it |
| `error-page` | Errors on either route |
| `cookie-error-page` | A browser that refused the device cookies |

Next to the manifest, `kakuna-frontend.json` names the version of this contract the frontend is built for:

```json
{ "contract": 1 }
```

kakuna refuses a frontend built for another version. A frontend without the file is served as one built for the
version the server speaks, with a warning in the log. The reference PDS's own pages need no file, since they only use
the reference's API. `bundle-manifest.json` keeps the reference's shape, so the version is not in it.

Every file is served under `/@atproto/oauth-provider/~assets/<file>`. Each page loads its own entry scripts and every
stylesheet in the manifest. Chunks the entries import are fetched by the browser from the same path, so a Vite build
needs `base: './'`.

## Checks

kakuna checks a frontend at start-up and on every reload, and refuses it when any of these fail. `cocoon frontend check
<dir>` runs the same checks and exits non-zero with every reason.

- `bundle-manifest.json` is a JSON object that maps each file name to an object with a `type` of `chunk` or `asset`.
- Four entries are chunks with `isEntry` true named `authorization-page`, `account-page`, `error-page` and
  `cookie-error-page`.
- The folder is flat: each name in the manifest is a plain file name, with no `/` or `\`, and the file is a regular
  file in that folder, not a symlink or a folder. An entry may carry its contents in base64 in `data` instead.
- No name starts with `.`, and the manifest does not name itself or `kakuna-frontend.json`.
- Each entry's `mime` is one of `application/javascript`, `text/javascript`, `text/css` or `application/json`. kakuna
  serves no other type, since a file of another type, such as `text/html` or `image/svg+xml`, could open as a page of
  its own on the PDS's address.
- The files the manifest names come to 64 MiB or less, since kakuna holds them in memory.
- `kakuna-frontend.json`, when present, is a regular file holding a JSON object whose `contract` is a whole number from
  1, and that number is the version the server speaks.

Files the manifest does not name, such as a license, are ignored and never served. The folder `KAKUNA_FRONTEND` names
may be a symlink, and it is resolved before the checks.

## Previewing

`cocoon frontend preview <dir>` runs the checks, then serves the build on `127.0.0.1` with sample accounts and an
in-memory API, and prints the address. Its index page links to every page: the authorize page signed out, with one or
two accounts, at consent with a permission set, a space grant or scopes that control the account, for a loopback
development app, at sign-up on one handle domain or a choice of them and at each kind of second factor, the
account page, the error page and the cookie error page. Each is written as the server writes it, with the same
hydration data, headers and content security policy, so a build that breaks the policy breaks in the preview too.

The API answers every endpoint on this page with the server's checks, CSRF included, and keeps each browser's changes
in memory for an hour. Branding comes from the same `PDS_*` settings.

The index lists each scenario as a card, with the sample accounts and test values below them. Every email the server
would send, such as a sign-in code or an email change confirmation, shows on the page as a toast with its subject and a
new code. That is one same-origin script, drawn in a shadow root. The fixed codes on the index keep working, for
scripted tests. The YubiKey page at `/~preview/yubikey` touches each account's key for a code, and holds a spare key
with its secret key for the add-a-YubiKey form.

When the page sends the browser back to the app, the preview shows what the app would get: the account, the app, the
URL with its parameters, and each requested scope in words, marked granted or not.

`--handle-domains`, or the server's own `COCOON_HANDLE_DOMAINS`, sets the domains the multi-domain sign-up offers, so
a theme that changes with the handle's domain can be checked. Every other scenario offers `.example.com` only.
`--no-toasts` serves the pages without the toast script, byte for byte as the server writes them.

`--sealed` is for reviewing a build you did not write. Pages may load images only from the preview, data URLs and the
branding's own image sources, and may submit forms only to the preview. A script the preview adds before the build's
cancels leaving for another site, windows and links that open one, WebRTC, link hints that resolve other names, and
frames, while still letting a person follow the exact links the sample apps and the branding show. Every attempt is
logged by the command, shown as a toast and listed at `/~preview/blocked` with the address and the page it came from.

Sealing is a review aid, not a guarantee. A content security policy cannot stop a page from leaving, so that part
depends on the script, and a build written to get past it can, for example in a browser without the Navigation API.
Treat any blocked attempt as a reason to read the build's code.
`--addr` sets the address, and `--trust-proxy` takes the page's address from `X-Forwarded-Proto` and
`X-Forwarded-Host` behind a proxy. A preview behind a proxy needs a hostname that shares no cookies with a PDS.

## The page

kakuna writes the HTML: one `<div id="root"></div>`, an inline script that sets the hydration data on `window`, then
the page's module scripts. The content security policy allows scripts and styles from the PDS only, plus that one
inline script and the branding stylesheet by hash. So:

- no inline `<script>` or `<style>` elements and no `style="..."` attributes. Set styles through the DOM
  (`element.style.x = ...`), which the policy allows.
- `connect-src` is the PDS itself. Images may come from anywhere over https.
- the page cannot be framed.

## Hydration data

Every page gets these on `window`:

| Global | Content |
| --- | --- |
| `__customizationData` | The reference's `CustomizationData`: `name`, `logo`, `links`, `availableUserDomains`, `inviteCodeRequired`, `show2FaWarningOnEmailUpdate` |
| `__kakunaContract` | The version of this contract, a number. It goes up when a change would break a frontend built for the one before, so a frontend can refuse to run or hide what the server does not have. Currently `1`. Images published from kakuna's releases carry it as the `garden.kakuna.frontend-contract` label, which can be read from the registry without running the image. `cocoon frontend contract` prints it. |

And per page:

| Page | Globals |
| --- | --- |
| `authorization-page` | `__authorizeData` (the client, scopes, permission sets, `spaces`, `spaceHandles`, and when set `uiLocales`, `loginHint`, `promptMode` and `selectedDid`), `__sessions` |
| `account-page` | `__deviceSessions` |
| `error-page` | `__errorStatus`, `__errorData` (`error`, `error_description`) |
| `cookie-error-page` | `__continueUrl` |

The shapes are the reference's, from `@atproto/oauth-provider-api` 0.12.5.

`spaces` holds the declaration of each space type the requested scopes name, by NSID, and `spaceHandles` the verified
handle of each space authority DID, so the consent screen can describe `space:` grants. `promptMode` is the request's
OAuth `prompt` value. A public client always gets `consent`, unless it asked for `create`. `selectedDid` is the signed-in
account the login hint names.

## The reference's API

The pages call `/@atproto/oauth-provider/~api/<endpoint>` with JSON, as in `@atproto/oauth-provider-api`:

- sign-in and consent: `sign-in`, `sign-out`, `device-sessions`, `consent-terms`, `consent`, `reject`
- accounts: `sign-up`, `verify-handle-availability`, `reset-password-request`, `reset-password-confirm`
- account management: `update-email-request`, `update-email-confirm`, `verify-email-request`, `verify-email-confirm`,
  `enable-email-otp`, `disable-email-otp`, `update-handle`, `deactivate-account`, `reactivate-account`,
  `delete-account-request`, `delete-account-confirm`, `account-sessions`, `oauth-sessions`,
  `revoke-account-session`, `revoke-oauth-session`

`consent-terms` lists the terms an account must agree to before it authorizes an app. The reference PDS lists none, so
kakuna answers `{"terms": []}`, and `consent` takes the ticked ones in `acceptedTerms`.

Each call is checked as the reference checks it. A `fetch` from the page passes without extra work, except the CSRF
token:

- `Sec-Fetch-Mode` and `Sec-Fetch-Site` must be `same-origin`, and the `Referer` must be a page on the PDS.
- the `csrf-token` cookie goes back in the `x-csrf-token` header.
- on the authorize page, the `Referer` carries the OAuth request's `request_uri`.

## kakuna's additions

The sign-in call's second factor error carries a `factors` list: `emailOtp`, or any of `totp`, `yubikey` and
`backupCode`. The code goes back in the `emailOtp` field whichever factor it is, so a frontend that only knows emailed
codes still works for those accounts.

Authenticator apps, YubiKeys and backup codes are managed through `garden.kakuna.account.*` XRPC methods, checked like
the reference's API and answering errors as `{"error", "message"}`. Their lexicons are in `lexicons/garden` in the
kakuna repo, so TypeScript types can be generated from them.

| Method | Does |
| --- | --- |
| `getTwoFactor` | The account's methods, whether emailed codes are on, unused backup codes, and whether YubiKeys can be added (`yubicoCloud`) |
| `requestTwoFactorEmail` | Mails a code that confirms adding the first method to an account with emailed codes |
| `startTotp`, `addTotp` | Adds an authenticator app |
| `addYubikey` | Adds a YubiKey |
| `removeTwoFactor` | Removes a method |
| `createBackupCodes` | Replaces the backup codes |

## Languages

Calls that lead to an email (sign-up, password reset and the requests for emailed codes) take the page's language
in a `locale` field, as the reference's API defines them. The authorize page's `uiLocales` carries the app's
preferred languages.
