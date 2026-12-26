# Mail webhook

The mail webhook is for a PDS that runs behind an app, the host app, whose users sign up and sign in through it.
Every email the PDS sends those users, from the welcome email to password reset codes, should look like it comes from
that app. The webhook hands each email to the host app, which renders it with its own templates and brand and sends it
through its own mail provider. The PDS's email templates are never edited or replaced, and the wording of every email
is kept in the host app.

With `KAKUNA_MAIL_WEBHOOK_URL` set, every email the PDS would send is POSTed there as JSON and SMTP is not used.
`KAKUNA_MAIL_WEBHOOK_SECRET` is required with it. Without the secret, or with a URL that is not `http` or `https`, the
PDS still starts and every email fails. Both settings can be changed while the PDS runs, see
[Live settings](../running/live-settings.md).

A response outside 2xx, or no response within 10 seconds, is an error, handled the same way as a failed SMTP send.
There are no retries, since the person can ask for a new code.

## The request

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

| `type` | Sent for |
| --- | --- |
| `welcome` | A new account. Has no `code` and no `expires_at`. |
| `email_verification` | Confirming an email address. |
| `password_reset` | A password reset. |
| `plc_operation` | Signing a PLC operation. |
| `email_update` | Changing the email address. Goes to the current address. |
| `two_factor` | An email sign-in code. |
| `account_delete` | Deleting the account. |
| `admin_message` | `com.atproto.admin.sendEmail`. Carries `subject` and `content`, which no other type has. |

`did` is left out when no account has that address.

`expires_at` is when the code stops working: 15 minutes after it is sent, or 10 for `two_factor`.

## Duplicates

`id` is a UUID unique to each email, also sent as the `Kakuna-Id` header. A request with an `id` the host app has
already accepted is a duplicate, and can be answered 2xx without sending again.

## Signatures

Each request carries `Kakuna-Timestamp` (Unix seconds) and `Kakuna-Signature`, which is `sha256=` followed by the hex
HMAC-SHA256 of `<timestamp>.<body>` keyed with `KAKUNA_MAIL_WEBHOOK_SECRET`. Check the signature against the raw body,
and refuse old timestamps.
