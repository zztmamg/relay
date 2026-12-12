import { build } from 'esbuild'
import { createHash } from 'node:crypto'
import { createRequire } from 'node:module'
import { readFile, writeFile, mkdir, copyFile, cp, access, rm } from 'node:fs/promises'
import { execFileSync } from 'node:child_process'
import { resolve, dirname, basename, join } from 'node:path'

const require = createRequire(import.meta.url)
const destination = resolve(process.argv[2])
await mkdir(destination, { recursive: true })
// The upstream helper uses caller-relative lazy require and import.meta.resolve
// for native modules and its private process runner. Preserve real npm package
// directories instead of turning those entries into an incomplete single file.
// esbuild supplies only the static dependency inventory; its output is unused.
const entries = ['@deepseek-ai/dsh-ssh/helper', '@deepseek-ai/dsh-ptc-runtime-node/process', '@deepseek-ai/dsh-subprocess-local/runner',
  'koffi', 'node-pty', '@deepseek-ai/node-addon-system/landlock-run', '@deepseek-ai/node-addon-system/flock'].map(entry => require.resolve(entry))
const inventory = await build({ entryPoints:entries, bundle:true, platform:'node', target:'node24', format:'esm', external:['*.node'], outdir:join(destination, '.inventory'), write:false, metafile:true })
const packages = new Map()
for (const input of [...Object.keys(inventory.metafile.inputs), ...entries]) {
  let directory = dirname(resolve(input))
  while (directory !== dirname(directory)) {
    try {
      await access(join(directory, 'package.json'))
      const metadata = JSON.parse(await readFile(join(directory, 'package.json'), 'utf8'))
      if (!metadata.name) { directory = dirname(directory); continue }
      const previous = packages.get(metadata.name)
      if (previous && previous.version !== metadata.version) throw new Error(`Node deployment contains conflicting versions of ${metadata.name}`)
      packages.set(metadata.name, { directory, version:metadata.version })
      break
    } catch (error) { if (error.code !== 'ENOENT') throw error }
    directory = dirname(directory)
  }
}
const packageRoot = join(destination, 'dsh-packages')
await mkdir(join(packageRoot, 'node_modules'), { recursive:true })
for (const [name, { directory }] of packages) {
  await cp(directory, join(packageRoot, 'node_modules', name), { recursive:true, dereference:true,
    filter:path => path === directory || !['node_modules', '.git', 'test', 'tests'].includes(basename(path)) })
}
execFileSync('tar', ['-czf', join(destination, 'dsh-packages.tgz'), '-C', packageRoot, 'node_modules'])
await rm(packageRoot, { recursive:true, force:true })
// These digests are used only by the original SSH handshake protocol.
const digest = async path => createHash('sha256').update(await readFile(path)).digest('hex')
const ripgrep = JSON.parse(await readFile(new URL('node_modules/@vscode/ripgrep/package.json', import.meta.url), 'utf8'))
await writeFile(resolve(destination, 'manifest.json'), JSON.stringify({ helperHash:await digest(require.resolve('@deepseek-ai/dsh-ssh/helper')),
  ptcHash:await digest(require.resolve('@deepseek-ai/dsh-ptc-runtime-node/process')), ripgrepVersion:ripgrep.version,
  nativeVersions:{ system:packages.get('@deepseek-ai/node-addon-system').version, koffi:packages.get('koffi').version } }))
await copyFile(new URL('node-setup.mjs', import.meta.url), resolve(destination, 'setup.mjs'))
await copyFile(new URL('node_modules/@deepseek-ai/dsh-ssh/LICENSE', import.meta.url), resolve(destination, 'LICENSE-DSH'))
