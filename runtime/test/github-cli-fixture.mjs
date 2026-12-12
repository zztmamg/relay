// A deterministic external CLI, never connected to a real GitHub account.
// Git objects are read from the test's real bare repository.
import { readFileSync, writeFileSync, appendFileSync, existsSync } from 'node:fs'
import { execFileSync } from 'node:child_process'
import { join } from 'node:path'
const [directory, command, path, ...flags] = process.argv.slice(2)
appendFileSync(join(directory, 'github-requests.jsonl'), JSON.stringify({ command, path, flags }) + '\n')
if (command !== 'api') throw new Error('Only API commands are expected')
const saved = join(directory, 'pull.json')
let value
if (path === 'user') value = { login: 'agent-bot', id: 1 }
else if (path === 'repos/acme/widgets') value = { name: 'acme/widgets', push: true }
else if (path.startsWith('repos/acme/widgets/git/ref/heads/')) {
  const branch = decodeURIComponent(path.slice('repos/acme/widgets/git/ref/heads/'.length))
  value = { object: { sha: execFileSync('git', ['--git-dir', join(directory, 'remote.git'), 'rev-parse', `refs/heads/${branch}`], { encoding: 'utf8' }).trim() } }
} else if (path.startsWith('repos/acme/widgets/pulls?')) value = existsSync(saved) ? [{ number: 7 }] : []
else if (path === 'repos/acme/widgets/pulls' && flags.includes('POST')) {
  const field = name => flags.find(flag => flag.startsWith(`${name}=`))?.slice(name.length + 1)
  const branch = field('head')
  const sha = execFileSync('git', ['--git-dir', join(directory, 'remote.git'), 'rev-parse', `refs/heads/${branch}`], { encoding: 'utf8' }).trim()
  value = { number: 7, title: field('title'), body: field('body'), state: 'open', merged: false,
    html_url: 'https://github.com/acme/widgets/pull/7', user: { login: 'agent-bot' },
    head: { sha, ref: branch, repo: { full_name: 'acme/widgets' } }, base: { ref: field('base'), repo: { full_name: 'acme/widgets' } } }
  if (existsSync(saved)) throw new Error('Duplicate creation')
  writeFileSync(saved, JSON.stringify(value))
} else if (path === 'repos/acme/widgets/pulls/7') value = JSON.parse(readFileSync(saved, 'utf8'))
else throw new Error(`Unexpected API path: ${path}`)
process.stdout.write(JSON.stringify(value))
