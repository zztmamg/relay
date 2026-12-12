import { readFile, mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { spawnSync } from 'node:child_process'
import { load } from 'js-yaml'
import Ajv2020 from '@redocly/ajv/dist/2020.js'

// Validate actual handler replies. --runtime includes the real Go↔DSH chain.
const root = fileURLToPath(new URL('../', import.meta.url))
const dir = await mkdtemp(join(tmpdir(), 'relay-api-contract-'))
const runtime = process.argv.includes('--runtime')
try {
  const capture = join(dir, 'responses.json')
  const testName = runtime ? 'TestSuperagentProductIntegration' : 'TestProductOpenAPIContract'
  const go = spawnSync('go', ['test', './internal/httpapi', '-run', `^${testName}$`, '-count=1', '-timeout=12m'], {
    cwd: root, env: { ...process.env, ...(runtime ? { RELAY_DSH_INTEGRATION: '1', RELAY_API_RUNTIME_CONTRACT_CAPTURE: capture } : { RELAY_API_CONTRACT_CAPTURE: capture }) }, encoding: 'utf8', timeout: runtime ? 720000 : 120000,
  })
  if (go.error) throw go.error
  if (go.status !== 0) throw new Error(go.stdout + go.stderr)
  const doc = load(await readFile(new URL('openapi.yaml', import.meta.url), 'utf8'))
  const rows = JSON.parse(await readFile(capture, 'utf8').catch(error => {
    if (error.code === 'ENOENT') throw new Error(`${testName} did not export HTTP responses. Check for a missing or skipped test.`)
    throw error
  }))
  if (!Array.isArray(rows) || !rows.length) throw new Error(`${testName} exported no HTTP responses`)
  const ajv = new Ajv2020({ strict: false, allErrors: true, validateFormats: false })
  const ref = value => value?.$ref ? value.$ref.slice(2).split('/').reduce((node, key) => node[key], doc) : value
  let checks = 0
  const failures = []
  for (const row of rows) {
    const actual = row.path.split('/')
    const path = doc.paths[row.path] ? row.path : Object.keys(doc.paths).find(path => {
      const parts = path.split('/')
      return parts.length === actual.length && parts.every((part, i) => part === actual[i] || /^\{[^{}]+\}$/.test(part))
    })
    const operation = doc.paths[path]?.[row.method.toLowerCase()]
    if (!operation) throw new Error(`Undocumented operation: ${row.method} ${row.path}`)
    const response = ref(operation.responses[row.status] ?? operation.responses.default)
    const schemas = [[response.content['application/json'].schema, row.response, 'response']]
    if (row.status < 400 && row.request !== null && operation.requestBody) {
      schemas.push([ref(operation.requestBody).content['application/json'].schema, row.request, 'request'])
    }
    for (const [schema, value, direction] of schemas) {
      const validate = ajv.compile({ ...schema, components: doc.components })
      if (!validate(value)) failures.push(`${row.method} ${row.path} ${row.status} ${direction}: ${JSON.stringify(validate.errors)}`)
      checks++
    }
  }
  if (failures.length) throw new Error(failures.join('\n'))
  console.log(`OpenAPI${runtime ? ' Go↔DSH' : ''}: ${rows.length} actual HTTP replies and ${checks} request/response schema checks passed (formats excluded).`)
} finally { await rm(dir, { recursive: true, force: true }) }
