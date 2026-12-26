# Record validation

Every record a write creates or updates is checked against its lexicon before it is stored, as the reference PDS
checks it. A record that fails is refused with 400 `InvalidRequest`, and the message names what failed: the record
key, a missing field or a wrong type.

## The lexicons

The lexicons are the reference PDS's own set, built into the binary. A write never fetches a lexicon, and a lexicon
published on the network for a collection outside the set is not used.

| Namespace | Collections |
| --- | --- |
| `app.bsky` | Profiles, posts, likes, reposts, follows, blocks, lists, feeds, starter packs, labeler services, threadgates, postgates, verifications and the other Bluesky records |
| `chat.bsky` | `chat.bsky.actor.declaration` |
| `site.standard` | Publications, documents, subscriptions, recommendations and themes |
| `social.grain` | Photos, galleries, gallery items and favorites |
| `place.stream` | Livestreams, chat profiles and pinned chat records |
| `com.atproto` | Lexicon schemas, label records, space policies and memberspace members |
| `com.germnetwork` | `com.germnetwork.declaration` |

The full list is the `"type": "record"` files under `lexicons/`.

## The validate flag

`com.atproto.repo.createRecord`, `putRecord` and `applyWrites` take a `validate` flag. Each result carries the
record's `validationStatus`.

| `validate` | Collection in the set | Collection outside the set |
| --- | --- | --- |
| Not given | Checked, `valid` | Stored, `unknown` |
| `true` | Checked, `valid` | Refused, `Unknown lexicon type` |
| `false` | Not checked, no status | Not checked, no status |

A host app with its own collections can write them without `validate`, and they are stored as `unknown`. Writing them
with `validate: true` fails until their lexicons are part of a kakuna build.

## Lexicons fetched from the network

OAuth permission sets and Spaces types are the only lexicons the PDS fetches. It fetches identity documents and lexicon
records directly, without `HTTP_PROXY` and the other proxy settings. Outside development mode, a fetch needs HTTPS, a
DNS hostname and port 443, private addresses are refused even when DNS returns them or a redirect leads there, and
identity-document redirects are not followed. Each request has ten seconds, and a document larger than 512 KiB is
refused, as in the reference PDS. One lookup has thirty seconds, and all of one sign-in request a minute.

A lexicon record has to come from `com.atproto.sync.getRecord` with a signed commit and a proof that the record is in
it. The signature is checked against the authority's signing key, along with the record's content and NSID. A valid
proof shows the record was published. It can still be an older version of the record.

The permission sets and Spaces types that tokens were issued with are kept in the `lexicons` table, at most 1,000 and
16 MB. As in the reference PDS, the last good one is used while a lookup fails, also when the lexicon was deleted, and
it is looked up again after five minutes. To withdraw a permission set, publish one with no permissions under the
same name.
