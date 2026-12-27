const assert = require('node:assert/strict')
const { execFileSync, spawn } = require('node:child_process')
const { once } = require('node:events')
const { mkdtempSync, rmSync } = require('node:fs')
const { tmpdir } = require('node:os')
const { join } = require('node:path')
const { test } = require('node:test')
const { chromium } = require('playwright')
const axe = require('axe-core')

async function start(executable, database, servers) {
  const child = spawn(executable, ['-demo', '-db', database, '-port', '0'], { stdio: ['ignore', 'pipe', 'inherit'] })
  servers.push(child)
  const [line] = await Promise.race([
    once(child.stdout, 'data'),
    once(child, 'exit').then(([code]) => { throw Error('Server exited with code ' + code) })
  ])
  return new URL(line.toString().trim().split(' ').at(-1)).href
}

async function stop(server) {
  if (server.exitCode !== null || server.signalCode !== null) return
  const exited = once(server, 'exit')
  server.kill()
  await exited
}

const button = (page, name) => page.getByRole('button', {name, exact: true})
const text = (page, value) => page.getByText(value, { exact: true }).waitFor()

async function audit(page) {
  await page.evaluate(axe.source)
  const issues = await page.evaluate(async () => {
    const result = await axe.run(document, {runOnly: ['wcag2a', 'wcag2aa', 'wcag21aa']})
    return result.violations.map(v => [v.id, v.nodes.map(n => n.target)])
  })
  assert.deepEqual(issues, [])
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true)
}

test('check the desk in two browser contexts and recover a lost response', async t => {
  const dir = mkdtempSync(join(tmpdir(), 'seatrelay-'))
  t.after(() => rmSync(dir, {recursive: true, force: true}))
  const exe = join(dir, 'seatrelay' + (process.platform === 'win32' ? '.exe' : ''))
  execFileSync('go', ['build', '-o', exe, '.'], {cwd: join(__dirname, '..')})
  const db = join(dir, 'desk.db')
  const servers = []
  let browser
  try {
    const urls = await Promise.all([start(exe, db, servers), start(exe, db, servers)])
    browser = await chromium.launch({executablePath: process.env.CHROMIUM_PATH})
    const desktop = await browser.newPage({viewport: {width: 1280, height: 900}})
    const phone = await browser.newPage({viewport: {width: 390, height: 844}, isMobile: true, hasTouch: true})
    const errors = []
    for (const [i, page] of [desktop, phone].entries()) {
      page.setDefaultTimeout(5000)
      page.on('pageerror', e => errors.push(e.message))
      await page.goto(urls[i])
      await text(page, 'Indigo gets the next seat that opens.')
      await audit(page)
    }
    await button(desktop, 'Release seat for Finch').click()
    await button(desktop, 'Cancel ticket').click()
    await text(desktop, 'Finch left. Indigo took the open seat.')
    await button(phone, 'Refresh').click()
    await button(phone, 'Release seat for Indigo').waitFor()
    await button(phone, 'Leave line for Reed').click()
    await button(phone, 'Keep ticket').click()
    await button(phone, 'Leave line for Reed').waitFor()

    const keys = []
    desktop.on('request', r => {
      if (r.method() === 'POST') keys.push(r.headers()['idempotency-key'])
    })
    await desktop.route('**/tickets', async route => {
      const result = await route.fetch()
      assert.equal(result.status(), 201)
      await route.abort()
    }, {times: 1})
    await desktop.getByLabel('Your alias').fill('Elm')
    await button(desktop, 'Join waitlist').click()
    await button(desktop, 'Retry the same request').click()
    await text(desktop, 'Original receipt. Elm joined the waitlist.')
    await button(desktop, 'Leave line for Elm').waitFor()
    assert.equal(keys.length, 2)
    assert.ok(keys[0] && keys[0] === keys[1])
    assert.deepEqual(await desktop.locator('#waiting strong').allTextContents(), ['Reed','Elm'])

    await button(phone, 'New session').click()
    await phone.getByLabel('Topic').fill('Sorting workshop')
    await phone.getByLabel('Seats', {exact: true}).fill('1')
    await button(phone, 'Open session').click()
    await phone.getByRole('heading', {name: 'Sorting workshop'}).waitFor()
    await phone.getByLabel('Your alias').fill('Elm')
    await phone.getByLabel('Your alias').press('Enter')
    await text(phone, 'Elm took a seat.')
    await phone.getByLabel('Your alias').fill('elm')
    await button(phone, 'Join waitlist').click()
    await text(phone, 'This alias already has a ticket. Choose another alias.')
    await phone.getByLabel('Switch session').selectOption('1')
    await button(phone, 'Leave line for Elm').waitFor()
    await audit(phone)
    assert.deepEqual(errors, [])
  } finally {
    await Promise.all([browser?.close(), ...servers.map(stop)])
  }
})
