const { copyFileSync, mkdirSync, readFileSync, writeFileSync } = require('node:fs')
const { join } = require('node:path')
const sql = require('./statements.cjs')

const root = join(__dirname, '..')
const vendor = join(__dirname, 'node_modules', 'sql.js')
const output = join(root, 'dist')
const copy = (source, name) => copyFileSync(source, join(output, name))
mkdirSync(output, {recursive: true})
const template = readFileSync(join(root, 'web', 'index.html'), 'utf8')
const script = '<script defer src="./sql-wasm.js"></script>'
writeFileSync(join(output, 'index.html'), template.replace('<script type="module"', script + '\n  <script type="module"'))
for (const name of ['board.js', 'style.css']) {
  copy(join(root, 'web', name), name)
}
copy(join(root, 'site', 'database.mjs'), 'database.js')
copy(join(root, 'site', 'transport.js'), 'transport.js')
writeFileSync(join(output, 'statements.js'), 'export default ' + JSON.stringify(sql, null, 2) + '\n')
copy(join(vendor, 'dist', 'sql-wasm.wasm'), 'sql-wasm.wasm')
copy(join(vendor, 'dist', 'sql-wasm.js'), 'sql-wasm.js')
copy(join(vendor, 'LICENSE'), 'sql.js-LICENSE.txt')
