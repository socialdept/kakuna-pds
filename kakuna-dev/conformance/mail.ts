// Takes kakuna's mail webhook and answers GET /codes?to=&since= with {codes: [{code, date}]}, newest first, which is
// where kakuna-frontend's conformance suite reads emailed codes (KAKUNA_CONFORMANCE_MAIL).
import { createHmac, timingSafeEqual } from 'node:crypto'

const secret = process.env.MAIL_SECRET ?? ''
const codes: { to: string; code: string; date: number }[] = []

Bun.serve({
	hostname: '127.0.0.1',
	port: Number(process.env.MAIL_PORT ?? 2590),
	async fetch(req) {
		const url = new URL(req.url)
		if (req.method === 'POST' && url.pathname === '/mail') {
			const body = await req.text()
			const stamp = req.headers.get('kakuna-timestamp') ?? ''
			const want = Buffer.from(`sha256=${createHmac('sha256', secret).update(`${stamp}.${body}`).digest('hex')}`)
			const got = Buffer.from(req.headers.get('kakuna-signature') ?? '')
			if (got.length !== want.length || !timingSafeEqual(got, want)) return new Response('bad signature', { status: 401 })
			const mail = JSON.parse(body) as { to: string; code?: string }
			if (mail.code) codes.unshift({ to: mail.to.toLowerCase(), code: mail.code, date: Date.now() })
			return new Response(null, { status: 204 })
		}
		if (req.method === 'GET' && url.pathname === '/codes') {
			const to = (url.searchParams.get('to') ?? '').toLowerCase()
			const since = Number(url.searchParams.get('since') ?? 0)
			const found = codes.filter((c) => c.to === to && c.date >= since - 5000).map(({ code, date }) => ({ code, date }))
			return Response.json({ codes: found })
		}
		return new Response('not found', { status: 404 })
	},
})
