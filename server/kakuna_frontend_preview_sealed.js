// Runs first on each sealed page. The content security policy blocks images, forms and requests to other sites, and
// reports each one here. What the policy cannot stop, this script stops where the browser lets it: leaving the page
// for another site, opening a window on one, WebRTC and link hints that resolve other names. Every attempt is sent to
// the preview, which logs it, lists it on /~preview/blocked and shows it as a toast.

;(() => {
  // The exact addresses of the sample apps' and the branding's own links, which a person may follow.
  const allowed = new Set(KAKUNA_PREVIEW_LINKS)
  const send = window.fetch.bind(window)
  const here = location.origin

  function external(raw) {
    try {
      const u = new URL(raw, location.href)
      return (u.protocol === 'http:' || u.protocol === 'https:') && u.origin !== here ? u.href : ''
    } catch {
      return ''
    }
  }

  function report(kind, url, detail) {
    send('/~preview/blocked', {
      method: 'POST',
      credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ kind, url: String(url).slice(0, 2048), detail: detail || '', page: location.pathname }),
    })
      .then(() => window.dispatchEvent(new Event('kakuna-preview-blocked')))
      .catch(() => {})
  }

  // Loads the policy blocked. Registered first and on capture, so a later listener cannot hide one.
  window.addEventListener(
    'securitypolicyviolation',
    (e) => {
      // The preview's own toast script wraps fetch, so a request the build made would name it as the source.
      const where = e.sourceFile && !e.sourceFile.includes('/~preview/') ? `${e.sourceFile}:${e.lineNumber}` : ''
      report(e.effectiveDirective, e.blockedURI, where)
    },
    true,
  )

  // Leaving for another site. The Navigation API cancels it where the browser has one.
  if (window.navigation) {
    window.navigation.addEventListener('navigate', (e) => {
      const url = external(e.destination.url)
      if (!url || (e.userInitiated && allowed.has(url))) return
      if (e.cancelable) e.preventDefault()
      if (e.formData) report('form-action', url, e.userInitiated ? 'submitted by a person' : 'submitted by a script')
      else report('navigation', url, e.userInitiated ? 'followed by a person' : 'sent by a script')
    })
  }

  // Links that open another site in a new tab or window, which the navigation above does not see.
  document.addEventListener(
    'click',
    (e) => {
      const a = e.target instanceof Element && e.target.closest('a[href]')
      if (!a || !a.target || a.target === '_self' || a.target === '_top' || a.target === '_parent') return
      const url = external(a.href)
      if (!url || allowed.has(url)) return
      e.preventDefault()
      report('new-window', url, 'followed by a person')
    },
    true,
  )

  const open = window.open.bind(window)
  window.open = (url, ...rest) => {
    const to = url === undefined ? '' : external(String(url))
    if (to) {
      report('new-window', to, 'opened by a script')
      return null
    }
    return open(url, ...rest)
  }

  // WebRTC can reach other machines without a request the policy sees.
  for (const name of ['RTCPeerConnection', 'webkitRTCPeerConnection']) {
    if (!(name in window)) continue
    window[name] = function () {
      report('webrtc', '', name)
      throw new DOMException('WebRTC is blocked in a sealed preview.', 'SecurityError')
    }
  }

  // Link hints resolve or connect to other names, and frames can reach a fresh copy of what this script replaced.
  const hints = new Set(['dns-prefetch', 'preconnect', 'prefetch', 'prerender', 'modulepreload', 'preload'])
  function inspect(node) {
    if (!(node instanceof Element)) return
    for (const el of [node, ...node.querySelectorAll('link, iframe, frame, object, embed')]) {
      const tag = el.localName
      if (tag === 'link') {
        const rels = (el.getAttribute('rel') || '').toLowerCase().split(/\s+/)
        const url = external(el.getAttribute('href') || '')
        if (url && rels.some((r) => hints.has(r))) {
          el.remove()
          report('link-hint', url, rels.join(' '))
        }
      } else if (tag === 'iframe' || tag === 'frame' || tag === 'object' || tag === 'embed') {
        el.remove()
        report('frame', el.getAttribute('src') || el.getAttribute('data') || '', tag)
      }
    }
  }
  new MutationObserver((records) => {
    for (const r of records) for (const n of r.addedNodes) inspect(n)
  }).observe(document, { childList: true, subtree: true })
})()
