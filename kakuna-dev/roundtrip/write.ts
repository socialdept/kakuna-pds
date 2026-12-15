// Creates a record as each active account in an accounts file, then reads it back, to show the repos still take
// writes after a move. Exits with an error naming the first account that cannot write.
//
//   bun write.ts <pds url> <accounts.json>

const [base, accountsFile] = process.argv.slice(2)
if (!accountsFile) throw new Error('usage: bun write.ts <pds url> <accounts.json>')
const { accounts } = JSON.parse(await Bun.file(accountsFile).text()) as { accounts: { did: string; handle: string; password: string }[] }

async function xrpc(method: string, opts: { auth?: string; body?: unknown; query?: Record<string, string> } = {}) {
	const url = new URL(`/xrpc/${method}`, base)
	for (const [k, v] of Object.entries(opts.query ?? {})) url.searchParams.set(k, v)
	const res = await fetch(url, {
		method: opts.body !== undefined ? 'POST' : 'GET',
		headers: { ...(opts.auth ? { authorization: opts.auth } : {}), ...(opts.body !== undefined ? { 'content-type': 'application/json' } : {}) },
		body: opts.body !== undefined ? JSON.stringify(opts.body) : undefined,
	})
	const text = await res.text()
	return { status: res.status, body: text ? JSON.parse(text) : {} }
}

for (const acct of accounts) {
	const session = await xrpc('com.atproto.server.createSession', { body: { identifier: acct.handle, password: acct.password } })
	if (session.status !== 200) throw new Error(`${acct.handle} cannot sign in: ${session.status} ${JSON.stringify(session.body)}`)
	if (session.body.active === false) continue
	const auth = `Bearer ${session.body.accessJwt}`
	const created = await xrpc('com.atproto.repo.createRecord', {
		auth,
		body: { repo: acct.did, collection: 'app.bsky.feed.post', record: { $type: 'app.bsky.feed.post', text: 'written after the move', createdAt: new Date().toISOString() } },
	})
	if (created.status !== 200) throw new Error(`${acct.handle} cannot write: ${created.status} ${JSON.stringify(created.body)}`)
	const read = await xrpc('com.atproto.repo.getRecord', { query: { repo: acct.did, collection: 'app.bsky.feed.post', rkey: created.body.uri.split('/').pop() } })
	if (read.status !== 200) throw new Error(`${acct.handle} cannot read its new record: ${read.status}`)
	console.log(`${acct.handle.split('.')[0]} wrote ${created.body.uri}`)
}
