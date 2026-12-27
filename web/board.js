const byId = id => document.getElementById(id)
const path = '/api/sessions'
const picker = byId('picker')
const alias = byId('alias')
let sessions = []
let selected = null
let pending = null
let version = 0

function announce(text, error = false) {
  byId('feedback').classList.toggle('error', error)
  byId('feedback').textContent = text
}

function ticketRow(item, position) {
  const row = document.createElement('li')
  const stub = document.createElement('span')
  stub.className = 'stub'
  stub.textContent = position == null ? '#' + String(item.id).padStart(3, '0') : position === 1 ? 'Next' : position
  const name = document.createElement('strong')
  name.textContent = item.alias
  const release = document.createElement('button')
  release.className = 'release'
  release.textContent = position == null ? 'Release seat' : 'Leave line'
  release.setAttribute('aria-label', release.textContent + ' for ' + item.alias)
  release.onclick = () => {
    const target = path + '/' + selected.id + '/tickets/' + item.id + '/cancel'
    byId('confirm-title').textContent = 'Cancel the ticket for ' + item.alias + '?'
    byId('release').onclick = () => {
      byId('confirm').close()
      send(target, {})
    }
    byId('confirm').showModal()
  }
  row.append(stub, name, release)
  return row
}

function showSession(id) {
  selected = sessions.find(s => s.id === id) || sessions[0]
  byId('empty').hidden = !!selected
  byId('board').hidden = !selected
  byId('heading').textContent = selected?.title ?? 'Start your first session'
  picker.hidden = sessions.length < 2
  if (!selected) return
  picker.value = selected.id

  const { seated, waiting, capacity } = selected
  const free = capacity - seated.length
  byId('availability').textContent = free === 0 ? 'All seats taken' : free === 1 ? 'One seat open' : free + ' seats open'
  byId('next').textContent = waiting.length
    ? waiting[0].alias + ' gets the next seat that opens.'
    : free ? 'Take a seat with a made-up alias.' : 'Join the waitlist to get the next seat.'
  byId('enter').textContent = free ? 'Take a seat' : 'Join waitlist'
  byId('seats').replaceChildren()
  if (capacity <= 12) {
    for (let i = 0; i < capacity; i++) {
      const chair = document.createElement('span')
      chair.className = i < seated.length ? 'chair' : 'chair free'
      byId('seats').append(chair)
    }
  }
  byId('taken').textContent = seated.length + ' of ' + capacity
  byId('count').textContent = waiting.length + ' waiting'
  byId('seated').replaceChildren(...seated.map(item => ticketRow(item)))
  byId('waiting').replaceChildren(...waiting.map((item, index) => ticketRow(item, index + 1)))
  byId('open').hidden = !free
  byId('open').textContent = free === 1 ? 'One seat available.' : free + ' seats available.'
  byId('no-wait').hidden = waiting.length > 0
}

async function refresh(manual = false, id = selected?.id) {
  if (pending || document.querySelector('dialog[open]')) return
  const read = ++version
  try {
    const res = await fetch(path, {signal: AbortSignal.timeout(10000)})
    if (!res.ok) throw new Error('Board unavailable')
    const data = await res.json()
    if (read !== version) return
    byId('warning').textContent = ''
    if (!selected || selected.id !== id || JSON.stringify(data) !== JSON.stringify(sessions)) {
      sessions = data
      picker.replaceChildren(...sessions.map(s => new Option('#' + s.id + ' ' + s.title, s.id)))
      showSession(id)
    }
    if (manual) announce('Board refreshed.')
  } catch {
    if (read === version) byId('warning').textContent = 'Cannot reach the board. Check the local server, then refresh.'
  }
}

function describe(d) {
  switch (d.outcome) {
    case 'created': return 'Session opened.'
    case 'seated': return d.ticket.alias + ' took a seat.'
    case 'waitlisted': return d.ticket.alias + ' joined the waitlist.'
    case 'cancelled': return d.ticket.alias + ' left.' + (d.promoted ? ' ' + d.promoted.alias + ' took the open seat.' : '')
    case 'already_joined': return 'This alias already has a ticket. Choose another alias.'
    case 'session_not_found': return 'This session no longer exists. Choose another one.'
    case 'ticket_not_found': return 'This ticket is no longer active.'
    case 'key_conflict': return 'This request ID is in use. Refresh the board before trying again.'
    default: return d.message || 'Check the input and try again.'
  }
}

function send(url, body) {
  if (pending) return
  ++version
  pending = { url, body: JSON.stringify(body), key: crypto.randomUUID() }
  for (const control of document.querySelectorAll('main input, main select, #new, #refresh, .release, #enter')) {
    control.disabled = true
  }
  submitPending()
}

async function submitPending() {
  byId('retry').hidden = true
  byId('warning').textContent = ''
  announce('Saving…')
  try {
    const res = await fetch(pending.url, {
      method: 'POST',
      body: pending.body,
      headers: { 'Content-Type': 'application/json', 'Idempotency-Key': pending.key },
      signal: AbortSignal.timeout(12000)
    })
    if (res.status >= 500) throw new Error('Decision unknown')
    const d = await res.json()
    const replay = res.headers.get('Idempotency-Replayed') === 'true'
    announce((replay ? 'Original receipt. ' : '') + describe(d), !res.ok)
    pending = null
    for (const control of document.querySelectorAll(':disabled')) control.disabled = false
    if (res.ok) {
      alias.value = ''
      byId('session-form').reset()
    }
    await refresh(false, d.sessionId)
    if (selected) alias.focus({ preventScroll: true })
  } catch {
    announce('No receipt yet. Retry to check the same request without issuing a second ticket.', true)
    byId('retry').hidden = false
    byId('retry').focus()
  }
}

byId('retry').onclick = submitPending
byId('new').onclick = () => byId('create').showModal()
document.querySelectorAll('[data-close]').forEach(button => {
  button.onclick = () => button.closest('dialog').close()
})
byId('session-form').onsubmit = event => {
  event.preventDefault()
  byId('create').close()
  send(path, { title: byId('title').value, capacity: byId('capacity').valueAsNumber })
}
byId('join').onsubmit = event => {
  event.preventDefault()
  send(path + '/' + selected.id + '/tickets', { alias: alias.value })
}
picker.onchange = () => {
  ++version
  alias.value = ''
  announce('')
  showSession(Number(picker.value))
}
byId('refresh').onclick = () => refresh(true)
refresh()
setInterval(() => { if (!document.hidden) refresh() }, 5000)
