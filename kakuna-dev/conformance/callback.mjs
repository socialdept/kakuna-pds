// Answers the suite's OAuth redirect at http://127.0.0.1/conformance/callback, as the suite does in the browser.
import { createServer } from 'node:http'

createServer((_, res) => res.writeHead(200, { 'content-type': 'text/plain' }).end('back at the app')).listen(80, '127.0.0.1')
