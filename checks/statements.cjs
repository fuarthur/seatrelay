const { readdirSync, readFileSync } = require('node:fs')
const { join, basename } = require('node:path')

const dir = join(__dirname, '..', 'sql')
module.exports = Object.fromEntries(
  readdirSync(dir).filter(file => file.endsWith('.sql')).sort()
    .map(file => [basename(file, '.sql'), readFileSync(join(dir, file), 'utf8')])
)
