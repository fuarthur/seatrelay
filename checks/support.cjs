const assert = require('node:assert/strict')
const { spawn } = require('node:child_process')
const { once } = require('node:events')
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

module.exports = {start, stop, button, text, audit}
