// Fills a PDS with what the round trip checks: two accounts with records, a blob, preferences, an app password, an
// invite code, a taken-down record and a deactivated account. Writes the accounts and their passwords as JSON.
//
//   bun populate.ts <pds url> <admin password> <handle domain> > accounts.json

const [base, adminPassword, domain] = process.argv.slice(2)
if (!domain) throw new Error('usage: bun populate.ts <pds url> <admin password> <handle domain>')
const admin = 'Basic ' + btoa(`admin:${adminPassword}`)

async function xrpc(method: string, opts: { auth?: string; body?: unknown; raw?: Uint8Array; type?: string; query?: Record<string, string> } = {}) {
	const url = new URL(`/xrpc/${method}`, base)
	for (const [k, v] of Object.entries(opts.query ?? {})) url.searchParams.set(k, v)
	const write = opts.body !== undefined || opts.raw
	const res = await fetch(url, {
		method: write ? 'POST' : 'GET',
		headers: {
			...(opts.auth ? { authorization: opts.auth } : {}),
			...(write ? { 'content-type': opts.type ?? 'application/json' } : {}),
		},
		body: opts.raw ?? (opts.body !== undefined ? JSON.stringify(opts.body) : undefined),
	})
	const text = await res.text()
	if (!res.ok) throw new Error(`${method} answered ${res.status} ${text}`)
	return text ? JSON.parse(text) : {}
}

const stamp = Date.now().toString(36)
const accounts = []
for (const name of ['alice', 'bob']) {
	const handle = `${name}${stamp}.${domain}`
	const password = `pw-${name}-${stamp}`
	const created = await xrpc('com.atproto.server.createAccount', { body: { handle, email: `${name}${stamp}@example.com`, password } })
	const auth = `Bearer ${created.accessJwt}`
	const did = created.did as string
	accounts.push({ did, handle, password, auth })

	await xrpc('com.atproto.repo.putRecord', {
		auth,
		body: { repo: did, collection: 'app.bsky.actor.profile', rkey: 'self', record: { $type: 'app.bsky.actor.profile', displayName: name } },
	})
	for (let i = 0; i < 3; i++) {
		await xrpc('com.atproto.repo.createRecord', {
			auth,
			body: { repo: did, collection: 'app.bsky.feed.post', record: { $type: 'app.bsky.feed.post', text: `${name} ${i}`, createdAt: new Date().toISOString() } },
		})
	}
	// A 1x1 PNG, referenced from a post so the blob is kept.
	const png = Uint8Array.from(atob('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=='), (c) => c.charCodeAt(0))
	const { blob } = await xrpc('com.atproto.repo.uploadBlob', { auth, raw: png, type: 'image/png' })
	await xrpc('com.atproto.repo.createRecord', {
		auth,
		body: {
			repo: did,
			collection: 'app.bsky.feed.post',
			record: {
				$type: 'app.bsky.feed.post',
				text: `${name} image`,
				createdAt: new Date().toISOString(),
				embed: { $type: 'app.bsky.embed.images', images: [{ alt: '', image: blob, aspectRatio: { width: 1, height: 1 } }] },
			},
		},
	})
	await xrpc('app.bsky.actor.putPreferences', {
		auth,
		body: { preferences: [{ $type: 'app.bsky.actor.defs#adultContentPref', enabled: name === 'alice' }] },
	})
	const appPassword = await xrpc('com.atproto.server.createAppPassword', { auth, body: { name: 'roundtrip' } })
	Object.assign(accounts.at(-1)!, { appPassword: appPassword.password })
}

const [alice, bob] = accounts
const invite = await xrpc('com.atproto.server.createInviteCode', { auth: admin, body: { useCount: 3, forAccount: alice.did } })

// Take down one of bob's posts.
const posts = await xrpc('com.atproto.repo.listRecords', { query: { repo: bob.did, collection: 'app.bsky.feed.post' } })
const taken = posts.records[0]
await xrpc('com.atproto.admin.updateSubjectStatus', {
	auth: admin,
	body: { subject: { $type: 'com.atproto.repo.strongRef', uri: taken.uri, cid: taken.cid }, takedown: { applied: true, ref: 'roundtrip' } },
})

// Deactivate bob.
await xrpc('com.atproto.server.deactivateAccount', { auth: bob.auth, body: {} })

console.log(JSON.stringify({ accounts: accounts.map(({ auth, ...a }) => a), invite: invite.code, takenDown: [taken.uri] }, null, 2))
