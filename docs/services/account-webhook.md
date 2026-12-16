# Account webhook

The account webhook sends a request whenever an account changes, so a service that acts on account changes does not
have to poll every account or watch requests to find out.

With `KAKUNA_ACCOUNT_WEBHOOK_URL` set, every change is POSTed there as JSON. `KAKUNA_ACCOUNT_WEBHOOK_SECRET` is
required with it. Both settings can be changed while the PDS runs, see [Live settings](../running/live-settings.md).

The PDS compares each account with the state it last saw, every 2 seconds, so a change is reported whichever way it
was made: by the account, through an admin method, or by editing the database. Two changes to the same field within
one look are reported as one. While the webhook is off, the PDS keeps its record of each account current every 30
seconds and sends nothing, so turning it on reports changes from then on.

## The request

```json
{
  "id": "0b0f6c1e-4f9a-4d8e-9c43-5d0e6f1a2b3c",
  "type": "handle_changed",
  "did": "did:plc:...",
  "handle": "alice.example.com",
  "previous_handle": "alice.pds.example.com",
  "email": "alice@example.com",
  "email_confirmed": true,
  "status": "active",
  "time": "2026-12-16T05:10:00Z",
  "hostname": "pds.example.com"
}
```

| `type` | Sent when |
| --- | --- |
| `created` | An account is created. Carries `invite_code` when it signed up with one. |
| `handle_changed` | The handle changes. Carries `previous_handle`. |
| `email_changed` | The email address changes. Carries `previous_email`. |
| `email_confirmed` | The email address is confirmed. |
| `password_changed` | The password changes. The request carries no password. |
| `deactivated`, `activated` | The account is deactivated or activated again. |
| `taken_down`, `takedown_reversed` | An admin takes the account down or reverses it. `taken_down` carries `takedown_ref`. |
| `deleted` | The account is deleted. `status` is `deleted`. |

Every request carries the account as it is after the change. `status` is `active`, `deactivated`, `takendown` or
`deleted`. Several changes found in one look are sent as separate requests.

## Delivery

Changes are queued in the database in the same step that records them, so a restart loses none, and are sent one at
a time, oldest first. A response outside 2xx, or no response within 10 seconds, is a failure. The same request is
sent again after 5 seconds, then twice as long each time up to 10 minutes, and nothing newer is sent until it is
accepted. A request that has failed for a day is dropped, logged and counted in `kakuna_account_webhook_dropped_total`.

`id` is a UUID unique to each change, also sent as the `Kakuna-Id` header. A retry carries the same `id`, so a request
with an `id` that was already accepted can be answered 2xx and skipped.

## Signatures

Signed the same way as the [mail webhook](mail-webhook.md#signatures): `Kakuna-Timestamp` and `Kakuna-Signature`,
the HMAC-SHA256 of `<timestamp>.<body>` keyed with `KAKUNA_ACCOUNT_WEBHOOK_SECRET`.
