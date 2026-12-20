// The preview's helper panel. It draws into a shadow root, so the page's styles and the panel's stay apart, and it only
// talks to the preview's own /~preview/ endpoints.

const host = document.createElement('kakuna-preview')
const root = host.attachShadow({ mode: 'open' })
const sheet = document.createElement('link')
sheet.rel = 'stylesheet'
sheet.href = '/~preview/overlay.css'
root.append(sheet)

let state = null
let open = false
let tab = 'inbox'
let lastField = null
const otps = {}
let message = ''

const seenKey = 'kakuna-preview-seen'
function loadSeen() {
  try {
    return new Set(JSON.parse(sessionStorage.getItem(seenKey) || '[]'))
  } catch {
    return new Set()
  }
}
const seen = loadSeen()
function saveSeen() {
  try {
    sessionStorage.setItem(seenKey, JSON.stringify([...seen].slice(-200)))
  } catch {}
}

function h(tag, attrs, ...children) {
  const el = document.createElement(tag)
  for (const [k, v] of Object.entries(attrs || {})) {
    if (v === undefined || v === null || v === false) continue
    if (k.startsWith('on')) el.addEventListener(k.slice(2), v)
    else if (k === 'class') el.className = v
    else el.setAttribute(k, v === true ? '' : v)
  }
  for (const c of children.flat()) {
    if (c === null || c === undefined || c === false) continue
    el.append(c instanceof Node ? c : document.createTextNode(String(c)))
  }
  return el
}

// The page field a code goes into: the last one focused, or the page's one-time-code field.
document.addEventListener('focusin', (ev) => {
  const t = ev.target
  if (t instanceof HTMLInputElement && t !== host) lastField = t
})
function targetField() {
  if (lastField && lastField.isConnected) return lastField
  return document.querySelector('input[autocomplete="one-time-code"], input[inputmode="numeric"], input[name*="code" i], input[name*="token" i]')
}
function fill(value) {
  const field = targetField()
  if (!field) {
    flash('No field on the page to fill. Click the field first.')
    return
  }
  const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set
  setter.call(field, value)
  field.dispatchEvent(new Event('input', { bubbles: true }))
  field.dispatchEvent(new Event('change', { bubbles: true }))
  field.focus()
  flash('Filled in.')
}
async function copy(value) {
  try {
    await navigator.clipboard.writeText(value)
  } catch {
    const t = h('textarea', {}, value)
    root.append(t)
    t.select()
    document.execCommand('copy')
    t.remove()
  }
  flash('Copied.')
}

let flashTimer
function flash(text) {
  message = text
  render()
  clearTimeout(flashTimer)
  flashTimer = setTimeout(() => {
    message = ''
    render()
  }, 2000)
}

async function refresh() {
  try {
    const res = await fetch('/~preview/state', { credentials: 'same-origin' })
    if (!res.ok) return
    state = await res.json()
  } catch {
    return
  }
  for (const m of state.mail) {
    if (!seen.has(m.id)) {
      seen.add(m.id)
      toast(m)
    }
  }
  saveSeen()
  render()
}

async function act(body) {
  const res = await fetch('/~preview/action', {
    method: 'POST',
    credentials: 'same-origin',
    headers: { 'Content-Type': 'application/json', 'X-Kakuna-Preview': '1' },
    body: JSON.stringify(body),
  })
  const out = await res.json().catch(() => ({}))
  if (!res.ok) throw new Error(out.error || 'The action failed.')
  return out
}

function here() {
  return location.pathname + location.search
}
function openScenario(id, extra) {
  const q = new URLSearchParams(extra || {})
  location.assign('/~preview/open/' + encodeURIComponent(id) + (q.toString() ? '?' + q : ''))
}
function reopen(extra) {
  if (state && state.scenario) openScenario(state.scenario.id, extra)
  else location.reload()
}

const toasts = h('div', { class: 'toasts', 'aria-live': 'polite' })
function toast(m) {
  const kind = m.code ? 'New email with a code' : 'New email'
  const el = h('div', { class: 'toast' },
    h('div', { class: 'toast-head' }, h('strong', {}, kind), h('button', { class: 'ghost small', 'aria-label': 'Dismiss', onclick: () => el.remove() }, '×')),
    h('div', { class: 'muted' }, m.subject),
    m.code ? h('div', { class: 'code-row' }, h('code', { class: 'big' }, m.code),
      h('button', { onclick: () => fill(m.code) }, 'Fill'),
      h('button', { class: 'ghost', onclick: () => copy(m.code) }, 'Copy')) : null)
  toasts.prepend(el)
  setTimeout(() => el.remove(), 15000)
}

function mailView() {
  if (!state.mail.length) {
    return h('p', { class: 'muted' }, 'No email yet. Emails the server would send, such as sign-in codes and confirmations, arrive here.')
  }
  return h('div', { class: 'list' }, state.mail.map((m) => h('article', { class: 'mail' },
    h('div', { class: 'mail-head' }, h('strong', {}, m.subject), h('span', { class: 'muted small' }, timeAgo(m.sentAt))),
    h('div', { class: 'muted small' }, 'From ' + (state.name || 'the PDS') + ' to ' + (m.to || m.handle)),
    h('p', { class: 'body' }, m.body),
    m.code ? h('div', { class: 'code-row' }, h('code', { class: 'big' }, m.code),
      h('button', { onclick: () => fill(m.code) }, 'Fill'),
      h('button', { class: 'ghost', onclick: () => copy(m.code) }, 'Copy')) : null,
    m.expiresAt ? h('div', { class: 'muted small' }, expiry(m.expiresAt)) : null)))
}

function timeAgo(iso) {
  const s = Math.max(0, Math.round((Date.now() - Date.parse(iso)) / 1000))
  if (s < 60) return s + ' s ago'
  return Math.round(s / 60) + ' min ago'
}
function expiry(iso) {
  const s = Math.round((Date.parse(iso) - Date.now()) / 1000)
  if (s <= 0) return 'This code has expired.'
  return 'Expires in ' + Math.ceil(s / 60) + ' min.'
}

function otpRow(key, label, onTouch) {
  const otp = otps[key]
  return h('div', { class: 'device' },
    h('div', { class: 'device-head' }, h('span', {}, label), h('button', { onclick: onTouch }, 'Touch key')),
    otp ? h('code', { class: 'wrap block' }, otp) : null,
    otp ? h('div', { class: 'code-row' },
      h('button', { onclick: () => fill(otp) }, 'Fill'),
      h('button', { class: 'ghost', onclick: () => copy(otp) }, 'Copy')) : null)
}

function touch(key, did, methodId) {
  return async () => {
    try {
      const out = await act({ action: 'touch', did, methodId })
      otps[key] = out.otp
      render()
    } catch (err) {
      flash(err.message)
    }
  }
}

function codesView() {
  const sections = []
  for (const a of state.accounts) {
    if (!a.authenticators.length && !a.keys.length && !a.backupCodes.length) continue
    sections.push(h('section', {},
      h('h3', {}, a.handle),
      a.authenticators.map((t) => h('div', { class: 'device' },
        h('div', { class: 'device-head' }, h('span', {}, t.name), h('span', { class: 'muted small', 'data-until': String(Date.now() + t.remaining * 1000) }, t.remaining + ' s')),
        h('div', { class: 'code-row' }, h('code', { class: 'big' }, t.code),
          h('button', { onclick: () => fill(t.code) }, 'Fill'),
          h('button', { class: 'ghost', onclick: () => copy(t.code) }, 'Copy')))),
      a.keys.map((k) => otpRow(a.did + k.methodId, k.name, touch(a.did + k.methodId, a.did, k.methodId))),
      a.backupCodes.length ? h('details', {}, h('summary', {}, a.backupCodes.length + ' backup codes'),
        h('div', { class: 'chips' }, a.backupCodes.map((c) => h('button', { class: 'chip', onclick: () => fill(c) }, c)))) : null))
  }
  sections.push(h('section', {},
    h('h3', {}, 'YubiKey to add'),
    h('p', { class: 'muted small' }, 'A key no account uses yet. Enter its secret key in the add-a-YubiKey form, then touch it for the code.'),
    h('code', { class: 'wrap block' }, state.spareKey.secretKey),
    h('div', { class: 'code-row' },
      h('button', { onclick: () => fill(state.spareKey.secretKey) }, 'Fill'),
      h('button', { class: 'ghost', onclick: () => copy(state.spareKey.secretKey) }, 'Copy')),
    otpRow('spare', 'Spare YubiKey', touch('spare', '', ''))))
  sections.push(h('section', {}, h('h3', {}, 'Sample input'),
    h('table', {}, state.inputs.map(([label, value]) => h('tr', {}, h('td', { class: 'muted small' }, label),
      h('td', {}, h('button', { class: 'chip', onclick: () => fill(value) }, value)))))))
  return h('div', { class: 'list' }, sections)
}

function accountsView() {
  return h('div', { class: 'list' }, state.accounts.map((a) => h('section', { class: 'account' },
    h('div', { class: 'device-head' }, h('strong', {}, a.handle), a.signedIn ? h('span', { class: 'tag' }, 'Signed in here') : null),
    a.name ? h('div', { class: 'muted small' }, a.name) : null,
    h('dl', {},
      h('dt', {}, 'Email'), h('dd', {}, (a.email || 'None') + (a.email ? (a.emailVerified ? ', confirmed' : ', not confirmed') : '')),
      h('dt', {}, 'Second factor'), h('dd', {}, { none: 'None', email: 'Emailed codes', app: 'Authenticator app or YubiKey' }[a.twoFactor]),
      a.deactivated ? [h('dt', {}, 'Status'), h('dd', {}, 'Deactivated')] : null,
      h('dt', {}, 'DID'), h('dd', { class: 'wrap small' }, a.did)),
    h('div', { class: 'code-row' }, h('button', { class: 'ghost', onclick: () => fill(a.handle) }, 'Fill handle'),
      h('button', { class: 'ghost', onclick: () => fill(state.inputs[0][1]) }, 'Fill password'))))
    .concat(h('p', { class: 'muted small' }, 'Every account signs in with the password ' + state.inputs[0][1] + '.')))
}

function scenarioView() {
  const groups = {}
  for (const sc of state.scenarios) (groups[sc.group] ||= []).push(sc)
  const select = h('select', { 'aria-label': 'Scenario', onchange: (ev) => openScenario(ev.target.value) },
    Object.entries(groups).map(([g, list]) => h('optgroup', { label: g },
      list.map((sc) => h('option', { value: sc.id, selected: state.scenario && state.scenario.id === sc.id }, sc.title)))))
  if (!state.scenario) select.prepend(h('option', { value: '', selected: true, disabled: true }, 'Choose a scenario'))

  const apps = h('select', {
    'aria-label': 'App',
    onchange: async (ev) => {
      try {
        await act({ action: 'client', clientId: ev.target.value })
        reopen()
      } catch (err) {
        flash(err.message)
      }
    },
  }, state.apps.map((a) => h('option', { value: a.id, selected: a.id === state.clientId }, a.label + (a.loaded ? ' (loaded)' : ''))))

  const urlInput = h('input', { type: 'url', placeholder: 'https://app.example/client-metadata.json', 'aria-label': 'client_id URL' })
  const load = h('form', {
    class: 'row',
    onsubmit: async (ev) => {
      ev.preventDefault()
      flash('Loading…')
      try {
        await act({ action: 'load', url: urlInput.value })
        reopen()
      } catch (err) {
        flash(err.message)
      }
    },
  }, urlInput, h('button', { type: 'submit' }, 'Load'))

  const lang = h('input', { value: state.lang || '', placeholder: 'en', 'aria-label': 'Locale', list: 'kakuna-preview-locales' })
  const langForm = h('form', {
    class: 'row',
    onsubmit: (ev) => {
      ev.preventDefault()
      reopen({ lang: lang.value.trim() })
    },
  }, lang, h('datalist', { id: 'kakuna-preview-locales' }, ['en', 'es', 'fr', 'de', 'ja', 'pt-BR'].map((l) => h('option', { value: l }))),
  h('button', { type: 'submit' }, 'Apply'))

  return h('div', { class: 'list' },
    h('section', {}, h('h3', {}, 'Scenario'), select,
      state.scenario && state.scenario.note ? h('p', { class: 'muted small' }, state.scenario.note) : null,
      h('div', { class: 'row' },
        h('button', { onclick: () => reopen() }, 'Restart'),
        h('a', { class: 'button ghost', href: '/~preview/reset?to=' + encodeURIComponent(here()) }, 'Sign out everywhere'),
        h('a', { class: 'button ghost', href: '/' }, 'All pages'))),
    h('section', {}, h('h3', {}, 'App'), apps,
      h('label', { class: 'check' }, h('input', {
        type: 'checkbox', checked: state.trusted,
        onchange: async (ev) => {
          try {
            await act({ action: 'trusted', trusted: ev.target.checked })
            reopen()
          } catch (err) {
            flash(err.message)
          }
        },
      }), 'Show as trusted'),
      h('p', { class: 'muted small' }, 'Sets clientTrusted and clientFirstParty. kakuna sends false for every app. The reference PDS can mark apps as trusted, which shows their name and logo.'),
      h('p', { class: 'muted small' }, 'Load an app by its client_id URL. Its metadata is fetched once, with the server\'s checks.'), load),
    h('section', {}, h('h3', {}, 'Language'), h('p', { class: 'muted small' }, 'Sets uiLocales on the sign-in pages. The account pages follow the browser.'), langForm),
    h('section', {}, h('a', { class: 'button ghost', href: '/~preview/overlay/off?to=' + encodeURIComponent(here()) }, 'Show the exact page'),
      h('p', { class: 'muted small' }, 'Serves pages without this panel, byte for byte as the server writes them. The index turns it back on.')))
}

const tabs = [
  ['inbox', 'Inbox'],
  ['codes', 'Codes'],
  ['accounts', 'Accounts'],
  ['scenario', 'Scenario'],
]

function render() {
  if (!state) return
  const unread = state.mail.length
  const shell = h('div', { class: 'shell' })
  if (open) {
    const body = { inbox: mailView, codes: codesView, accounts: accountsView, scenario: scenarioView }[tab]()
    shell.append(h('div', { class: 'panel', role: 'dialog', 'aria-label': 'Preview helpers' },
      h('header', {},
        h('div', { class: 'title' }, h('strong', {}, 'Preview'), state.scenario ? h('span', { class: 'muted small' }, state.scenario.title) : null),
        h('button', { class: 'ghost small', 'aria-label': 'Close', onclick: () => { open = false; render() } }, '×')),
      h('nav', { role: 'tablist' }, tabs.map(([id, label]) => h('button', {
        role: 'tab', class: id === tab ? 'tab on' : 'tab', 'aria-selected': id === tab ? 'true' : 'false',
        onclick: () => { tab = id; render() },
      }, label, id === 'inbox' && unread ? h('span', { class: 'count' }, unread) : null))),
      h('div', { class: 'content' }, body),
      message ? h('div', { class: 'flash' }, message) : null))
  } else if (message) {
    shell.append(h('div', { class: 'flash floating' }, message))
  }
  shell.append(h('button', { class: 'launcher', 'aria-expanded': open ? 'true' : 'false', onclick: () => { open = !open; render() } },
    'Preview', unread ? h('span', { class: 'count' }, unread) : null))
  const scroll = root.querySelector('.content')?.scrollTop
  root.querySelector('.shell')?.remove()
  root.append(shell)
  if (scroll) {
    const c = root.querySelector('.content')
    if (c) c.scrollTop = scroll
  }
}

root.append(toasts)
document.body.append(host)

// Refresh after each call the page makes, so a code shows up as soon as the page asks for one, and every few seconds
// for the authenticator codes.
const pageFetch = window.fetch.bind(window)
window.fetch = async (...args) => {
  const res = await pageFetch(...args)
  const url = String(args[0] instanceof Request ? args[0].url : args[0])
  if (url.includes('/~api/') || url.includes('/xrpc/')) refresh()
  return res
}
refresh()
// Count the authenticator codes down between refreshes, and fetch the next code when one runs out.
setInterval(() => {
  for (const el of root.querySelectorAll('[data-until]')) {
    const left = Math.round((Number(el.dataset.until) - Date.now()) / 1000)
    if (left <= 0) refresh()
    else el.textContent = left + ' s'
  }
}, 1000)
setInterval(() => {
  if (document.visibilityState !== 'visible') return
  const focused = root.activeElement
  if (focused && (focused.tagName === 'INPUT' || focused.tagName === 'SELECT')) return
  refresh()
}, 3000)
