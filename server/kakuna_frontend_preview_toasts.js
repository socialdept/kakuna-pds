// Shows each email the preview's server would have sent as a toast with its code. It draws into a shadow root, so
// the page's styles and the toast's stay apart, and it only reads the preview's own /~preview/mail.

const host = document.createElement('kakuna-preview')
const root = host.attachShadow({ mode: 'open' })
const sheet = document.createElement('link')
sheet.rel = 'stylesheet'
sheet.href = '/~preview/toasts.css'
const stack = document.createElement('div')
stack.className = 'stack'
stack.setAttribute('aria-live', 'polite')
root.append(sheet, stack)
document.body.append(host)

// Emails already shown, kept for the tab so a page load does not show them again.
const seenKey = 'kakuna-preview-seen'
let seen
try {
  seen = new Set(JSON.parse(sessionStorage.getItem(seenKey) || '[]'))
} catch {
  seen = new Set()
}
function remember(id) {
  seen.add(id)
  try {
    sessionStorage.setItem(seenKey, JSON.stringify([...seen].slice(-100)))
  } catch {}
}

function el(tag, className, ...children) {
  const node = document.createElement(tag)
  if (className) node.className = className
  node.append(...children)
  return node
}

function show(mail) {
  const close = el('button', 'close', '×')
  close.type = 'button'
  close.setAttribute('aria-label', 'Dismiss')
  const toast = el('div', 'toast',
    el('div', 'head', el('span', 'from', 'Email to ' + (mail.to || mail.handle)), close),
    el('div', 'subject', mail.subject))
  if (mail.code) {
    const code = el('code', 'code', mail.code)
    const copy = el('button', 'copy', 'Copy')
    copy.type = 'button'
    copy.addEventListener('click', async () => {
      try {
        await navigator.clipboard.writeText(mail.code)
      } catch {
        const range = document.createRange()
        range.selectNodeContents(code)
        getSelection().removeAllRanges()
        getSelection().addRange(range)
        document.execCommand('copy')
      }
      copy.textContent = 'Copied'
    })
    toast.append(el('div', 'row', code, copy))
  }
  close.addEventListener('click', () => toast.remove())
  stack.prepend(toast)
  while (stack.children.length > 3) stack.lastElementChild.remove()
}

// A load or exit a sealed page tried, with where it went.
function warn(b) {
  const close = el('button', 'close', '×')
  close.type = 'button'
  close.setAttribute('aria-label', 'Dismiss')
  const link = el('a', '', 'All blocked attempts')
  link.href = '/~preview/blocked'
  const toast = el('div', 'toast blocked',
    el('div', 'head', el('span', 'from', 'Blocked'), close),
    el('div', 'subject', b.label),
    el('code', 'url', b.url || b.detail || b.kind),
    el('div', 'more', link))
  close.addEventListener('click', () => toast.remove())
  stack.prepend(toast)
  while (stack.children.length > 3) stack.lastElementChild.remove()
}

async function checkBlocked() {
  let list
  try {
    const res = await fetch('/~preview/blocked.json', { credentials: 'same-origin' })
    if (!res.ok) return
    list = await res.json()
  } catch {
    return
  }
  for (const b of list) {
    if (seen.has(b.id)) continue
    remember(b.id)
    warn(b)
  }
}

async function check() {
  let mail
  try {
    const res = await fetch('/~preview/mail', { credentials: 'same-origin' })
    if (!res.ok) return
    mail = await res.json()
  } catch {
    return
  }
  for (const m of mail) {
    if (seen.has(m.id)) continue
    remember(m.id)
    show(m)
  }
}

// Emails are only sent from API calls, so check after each one the page makes.
const pageFetch = window.fetch.bind(window)
window.fetch = async (...args) => {
  const res = await pageFetch(...args)
  const url = String(args[0] instanceof Request ? args[0].url : args[0])
  if (url.includes('/~api/') || url.includes('/xrpc/')) check()
if (document.querySelector('script[src="/~preview/sealed.js"]')) {
  window.addEventListener('kakuna-preview-blocked', checkBlocked)
  checkBlocked()
}
  return res
}
check()
