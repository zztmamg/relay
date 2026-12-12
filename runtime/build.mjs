import { build } from 'esbuild'
import { mkdir, readFile, writeFile } from 'node:fs/promises'
import { fileURLToPath } from 'node:url'
import { parse } from 'yaml'

const root = fileURLToPath(new URL('.', import.meta.url))
await mkdir(new URL('lib/', import.meta.url), { recursive: true })
// Keep the exact upstream presets, without its automatic GitHub/Feishu sources.
const upstream = parse(await readFile(new URL('vendor/superagent/cordis.patch.yml', import.meta.url), 'utf8'), { customTags: [{ tag: 'tag:yaml.org,2002:js', resolve: value => value }] })
// YAML's !!js values must remain tagged expressions. Slice the preset portion
// verbatim instead of serializing and silently converting those expressions.
const source = await readFile(new URL('vendor/superagent/cordis.patch.yml', import.meta.url), 'utf8')
if (!upstream[0].insert.some(entry => entry.id === 'dsh-superagent-worker-preset')) throw new Error('Upstream preset structure changed')
const at = source.indexOf('    - id: dsh-superagent-worker-preset')
await writeFile(new URL('lib/presets.patch.yml', import.meta.url), '- insert:\n' + source.slice(at))
await build({
  absWorkingDir: root, entryPoints: ['src/plugin.ts'], outfile: 'lib/plugin.js',
  bundle: true, platform: 'node', target: 'node24', format: 'esm', packages: 'external', sourcemap: true,
  plugins: [{ name: 'upstream-assets', setup(builder) {
    builder.onLoad({ filter: /vendor\/superagent\/src\/infra\/paths\.ts$/ }, () => ({
      contents: `import { fileURLToPath } from 'node:url'; import { join } from 'node:path';
export const packageRoot = () => fileURLToPath(new URL('../vendor/superagent/', import.meta.url));
export const packagePath = (...parts) => join(packageRoot(), ...parts);`, loader: 'js',
    }))
  } }],
})
