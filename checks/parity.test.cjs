const assert = require('node:assert/strict')
const { execFileSync } = require('node:child_process')
const { mkdtempSync, rmSync } = require('node:fs')
const { join } = require('node:path')
const { tmpdir } = require('node:os')
const { test } = require('node:test')
const initSqlJs = require('sql.js')
const { start, stop } = require('./support.cjs')
const sql = require('./statements.cjs')

async function openBrowserDB(t) {
  const { openQueue } = await import('../site/database.mjs')
  const SQL = await initSqlJs()
  const db = new SQL.Database()
  t.after(() => db.close())
  return { db, desk: openQueue(db, sql) }
}

test('compare each SQLite WebAssembly receipt and board with a running Go server', async t => {
  const dir = mkdtempSync(join(tmpdir(), 'seatrelay-test-'))
  const servers = []
  t.after(async () => {
    await Promise.all(servers.map(stop))
    rmSync(dir, {recursive: true, force: true})
  })
  const exe = join(dir, process.platform === 'win32' ? 'queue.exe' : 'queue')
  execFileSync('go', ['build', '-o', exe, '.'], {cwd: join(__dirname, '..')})
  const base = await start(exe, join(dir, 'native.db'), servers)
  const api = new URL('api/sessions', base).href
  const { desk } = await openBrowserDB(t)
  async function compareBoard() {
    const result = await fetch(api)
    assert.equal(result.status, 200)
    assert.deepEqual(desk.readBoard(), await result.json())
  }
  await compareBoard()

  async function compare(key, action, outcome, replayed = false) {
    const { sessionId, ticketId, ...body } = action
    const path = sessionId ? '/' + sessionId + '/tickets' + (ticketId ? '/' + ticketId + '/cancel' : '') : ''
    const result = await fetch(api + path, {
      method: 'POST', body: JSON.stringify(body),
      headers: { 'Content-Type': 'application/json', 'Idempotency-Key': key }
    })
    const expected = {
      data: await result.json(),
      status: result.status,
      replayed: result.headers.get('Idempotency-Replayed') === 'true'
    }
    assert.equal(expected.data.outcome, outcome)
    assert.equal(expected.replayed, replayed)
    const reply = desk.submit({key, action})
    assert.deepEqual(reply, expected)
    await compareBoard()
    return reply.data
  }

  const clover = { sessionId: 1, alias: 'Clover' }
  await compare('join', {...clover, alias: '  Clover  '}, 'waitlisted')
  await compare('join', clover, 'waitlisted', true)
  await compare('join', {...clover, alias: 'Juniper'}, 'key_conflict')
  await compare('other', {...clover, alias: 'clover'}, 'already_joined')
  const release = { sessionId: 1, ticketId: 1 }
  const first = await compare('release', release, 'cancelled')
  assert.equal(first.promoted.alias, 'Indigo')
  await compare('release', release, 'cancelled', true)
  await compare('expired', release, 'ticket_not_found')
  const waiting = await compare('waiting', {sessionId: 1, ticketId: 5}, 'cancelled')
  assert.equal(waiting.promoted, undefined)
  const next = await compare('maple', {sessionId: 1, ticketId: 2}, 'cancelled')
  assert.equal(next.promoted.alias, 'Clover')
  await compare('join', clover, 'waitlisted', true)
  await compare('missing', {sessionId: 2, alias: 'Yew'}, 'session_not_found')
  await compare('bad', {title: '  ', capacity: 2}, 'invalid_request')
  await compare('bad', {title: 'One\ntwo', capacity: 2}, 'invalid_request')
  await compare('bad', {title: '🌍'.repeat(81), capacity: 2}, 'invalid_request')
  await compare('bad', {title: 'Trees', capacity: 101}, 'invalid_request')
  await compare('bad', {title: '  Trees 🪴 ', capacity: 1}, 'created')
  await compare('bad', {title: 'Trees 🪴', capacity: 1}, 'created', true)
  await compare('missing', {sessionId: 2, alias: 'Yew'}, 'session_not_found', true)
  await compare('alias', {sessionId: 2, alias: '42 birds'}, 'invalid_request')
  await compare('alias', {sessionId: 2, alias: 'Clover'}, 'seated')
  await compare('second', {sessionId: 2, alias: 'Elm'}, 'waitlisted')
  await compare('fresh', {sessionId: 1, alias: 'Maple'}, 'waitlisted')
  await compare('maple', {sessionId: 1, ticketId: 2}, 'cancelled', true)
  assert.deepEqual(desk.readBoard()[1].waiting.map(t => t.alias), ['Maple'])
})

test('a failed WebAssembly receipt leaves the board unchanged and the request retryable', async t => {
  const { db, desk } = await openBrowserDB(t)
  const before = desk.readBoard()
  const request = {key: 'test-fault', action: {sessionId: 1, ticketId: 2}}
  db.run("CREATE TRIGGER fail_receipt BEFORE INSERT ON receipts BEGIN SELECT RAISE(ABORT,'write failed'); END")
  assert.throws(() => desk.submit(request), /write failed/)
  assert.deepEqual(desk.readBoard(), before)
  db.run('DROP TRIGGER fail_receipt')
  const saved = desk.submit(request)
  assert.equal(saved.replayed, false)
  assert.equal(saved.data.promoted.alias, 'Indigo')
  assert.deepEqual(desk.submit(request), {...saved, replayed: true})
})
