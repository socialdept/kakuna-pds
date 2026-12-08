# Record validation

Every record a write creates or updates is checked against its lexicon before it is stored, as the reference PDS
checks it. A record that fails is refused with 400 `InvalidRequest`, and the message names what failed: the record
key, a missing field or a wrong type. Cocoon answered `validationStatus: valid` for every record without checking it.

## The lexicons

The lexicons are the reference PDS's own set, built into the binary. A write never fetches a lexicon, and a lexicon
published on the network for a collection outside the set is not used.

| Namespace | Collections |
| --- | --- |
| `app.bsky` | Profiles, posts, likes, reposts, follows, blocks, lists, feeds, starter packs, labeler services, threadgates, postgates, verifications and the other Bluesky records |
| `chat.bsky` | `chat.bsky.actor.declaration` |
| `site.standard` | Publications, documents, subscriptions, recommendations and themes |
| `social.grain` | Photos, galleries, gallery items and favorites |
| `place.stream` | Livestreams and chat profiles |

The full list is the `"type": "record"` files under `server/kakuna_lexicons`.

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
