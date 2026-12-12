// Node onboarding only. Execution remains the fixed DSH OpenSSH helper.
import { execFileSync, spawn } from 'node:child_process'
import { openSync, closeSync } from 'node:fs'
import { randomUUID } from 'node:crypto'
import { readFile, writeFile, mkdir, chmod, rename, mkdtemp, rm } from 'node:fs/promises'
import { dirname, join } from 'node:path'
import { hostname, tmpdir } from 'node:os'

const [serverInput, code] = process.argv.slice(2)

// The node name becomes an SSH alias on the control host, so it cannot contain
// a dot: a machine named like a real domain would capture the control host's
// own connections to that domain. Ask instead of guessing a replacement.
const validNodeName = /^[a-zA-Z0-9][a-zA-Z0-9_-]{0,62}$/
async function nodeName() {
  const preset = process.env.RELAY_NODE_NAME?.trim()
  if (preset) {
    if (!validNodeName.test(preset)) throw new Error('RELAY_NODE_NAME 只能使用字母、数字、下划线或连字符，不能含点号，最多 63 个字符。')
    return preset
  }
  const system = hostname()
  if (validNodeName.test(system)) return system
  const { createReadStream, createWriteStream } = await import('node:fs')
  const { createInterface } = await import('node:readline/promises')
  let terminal
  try {
    // The installer runs from a pipe, so stdin is not the keyboard.
    const input = createReadStream('/dev/tty'), output = createWriteStream('/dev/tty')
    await new Promise((resolve, reject) => { input.once('open', resolve); input.once('error', reject) })
    terminal = createInterface({ input, output })
  } catch {
    throw new Error(`本机主机名“${system}”含点号或其他不支持的字符，不能用作节点名称。请在接入命令的 bash 前加上 RELAY_NODE_NAME=名称 后重新运行。`)
  }
  try {
    console.log(`本机主机名“${system}”含点号或其他不支持的字符，不能用作节点名称。`)
    for (;;) {
      const answer = (await terminal.question('请输入节点名称（字母、数字、下划线或连字符，最多 63 个字符）：')).trim()
      if (validNodeName.test(answer)) return answer
      console.log('名称不符合要求，请重新输入。')
    }
  } finally { terminal.close() }
}
const server = new URL(serverInput)
if (server.protocol !== 'https:' || server.username || server.password || server.pathname !== '/' || server.search || server.hash || !/^[a-f0-9]{48}$/.test(code || '')) throw new Error('接入地址或接入码无效。')
const origin = server.origin, root = '/opt/relay/node'
const platform = process.platform, arch = process.arch === 'x64' ? 'amd64' : process.arch
const stateDir = '/var/lib/relay-node'
let stage
// Keep short local queries bounded. Long operations use spawn so the installer
// can show elapsed time, accept cancellation and terminate a stalled subtree.
const output = (command, args = []) => String(execFileSync(command, args, { timeout: 10_000, killSignal:'SIGKILL', stdio:['ignore', 'pipe', 'pipe'] })).trim()
function run(command, args = [], { label = command, timeout = 60_000, capture = false, input, ...options } = {}) {
  return new Promise((resolve, reject) => {
    const started = Date.now()
    const child = spawn(command, args, { detached:true, stdio: capture ? ['pipe', 'pipe', 'inherit'] : ['ignore', 'inherit', 'inherit'], ...options })
    let stdout = '', reason, force
    const kill = signal => { if (child.pid) { try { process.kill(-child.pid, signal) } catch {} } }
    const stop = message => {
      if (reason) return
      reason = new Error(message)
      kill('SIGTERM')
      force = setTimeout(() => kill('SIGKILL'), 2000)
    }
    const interrupted = () => { process.exitCode = 130; stop(`${label}已取消。`) }
    const deadline = setTimeout(() => stop(`${label}超过 ${Math.ceil(timeout/1000)} 秒，已停止；请处理网络或系统提示后重试。`), timeout)
    const progress = setInterval(() => console.log(`${label}：已等待 ${Math.round((Date.now()-started)/1000)} 秒（本步最多 ${Math.ceil(timeout/1000)} 秒）…`), 15_000)
    process.once('SIGINT', interrupted)
    process.once('SIGTERM', interrupted)
    const cleanup = () => {
      clearTimeout(deadline); clearTimeout(force); clearInterval(progress)
      process.removeListener('SIGINT', interrupted); process.removeListener('SIGTERM', interrupted)
    }
    child.stdout?.on('data', data => {
      if (stdout.length + data.length > 2_097_152) stop(`${label}返回内容过大，已停止。`)
      else stdout += data.toString()
    })
    child.stdin?.on('error', () => {})
    child.stdin?.end(input)
    child.once('error', () => { cleanup(); reject(new Error(`${label}无法启动，请确认系统组件已安装。`)) })
    child.once('close', (status, signal) => {
      // Kill remaining installer subprocesses before clearing the forced-stop
      // timer; an installer may leave a package manager alive after SIGTERM.
      if (reason) kill('SIGKILL')
      cleanup()
      if (reason) reject(reason)
      else if (status !== 0) reject(new Error(`${label}失败（${signal || `退出码 ${status}`}），安装已停止。`))
      else resolve(stdout)
    })
  })
}
const find = names => {
  for (const name of names) { try { return output('/bin/sh', ['-c', 'command -v "$1"', 'relay', name]) } catch {} }
}
async function api(path, body = {}, { timeout = 60 } = {}) {
  const bodyPath = join(stage, `request-${randomUUID()}.json`)
  await writeFile(bodyPath, JSON.stringify(body), { mode:0o600 })
  try {
    // curl shares the downloader's proxy behavior. The join credential is fed
    // through stdin, rather than exposed in subprocess arguments or errors.
    const response = await run('curl', ['--config', '-', '--proto', '=https', '--tlsv1.2', '-sS', '--connect-timeout', '10', '--max-time', String(timeout),
      '--header', 'Content-Type: application/json', '--data-binary', `@${bodyPath}`, '--write-out', '\n%{http_code}', origin + path],
    { capture:true, input:`header = "Authorization: NodeJoin ${code}"\n`, timeout:(timeout+2)*1000, label:path.endsWith('/failure') ? '反馈安装失败' : '连接 Relay 接入服务' })
    const split = response.lastIndexOf('\n'), status = Number(response.slice(split+1))
    let value
    try { value = JSON.parse(response.slice(0, split)) } catch { throw new Error(`Relay 返回了无效响应（HTTP ${status}），请确认服务地址与网络代理。`) }
    if (status < 200 || status >= 300) throw new Error(value.error || value.message || `接入失败（HTTP ${status}）。`)
    return value
  } finally { await rm(bodyPath, { force:true }) }
}
async function installFile(url, path, mode = 0o644) {
  await mkdir(dirname(path), { recursive: true, mode: 0o755 })
  const temporary = `${path}.install-${process.pid}`
  const source = new URL(url), label = `下载 ${source.pathname.split('/').at(-1)}（${source.hostname}）`
  console.log(`${label}…`)
  try {
    await run('curl', ['--proto', '=https', '--proto-redir', '=https', '--tlsv1.2', '-fSL', '--connect-timeout', '10', '--max-time', '180', '--speed-time', '20', '--speed-limit', '1024', url, '-o', temporary],
      { label, timeout:182_000 })
    await chmod(temporary, mode)
    await rename(temporary, path)
  } finally { await rm(temporary, { force: true }) }
}

async function tailscaleAddress() {
  let command = find(['tailscale', '/Applications/Tailscale.app/Contents/MacOS/Tailscale'])
  if (!command) {
    console.log('安装 Tailscale…')
    if (platform === 'linux') {
      const installer = join(stage, 'tailscale-install.sh')
      await installFile('https://tailscale.com/install.sh', installer)
      await run('sh', [installer], { label:'安装 Tailscale', timeout:180_000 })
    } else {
      const pkg = join(stage, 'tailscale.pkg')
      await installFile('https://pkgs.tailscale.com/stable/Tailscale-1.104.5-macos.pkg', pkg)
      await run('/usr/sbin/installer', ['-pkg', pkg, '-target', '/'], { label:'安装 Tailscale' })
      if (process.env.SUDO_USER) await run('sudo', ['-u', process.env.SUDO_USER, 'open', '-a', 'Tailscale'])
      else await run('open', ['-a', 'Tailscale'])
      console.log('请完成 macOS 提示的 VPN／系统扩展授权。')
    }
    command = find(['tailscale', '/Applications/Tailscale.app/Contents/MacOS/Tailscale'])
  }
  if (!command) throw new Error('Tailscale 安装未完成，请完成系统提示后重跑原命令。')
  const tailArgs = args => platform === 'darwin' && command.startsWith('/Applications/') && process.env.SUDO_USER
    ? ['sudo', ['-u', process.env.SUDO_USER, command, ...args]] : [command, args]
  const tailOutput = args => { const [exe, argv] = tailArgs(args); return output(exe, argv) }
  let status
  try { status = JSON.parse(tailOutput(['status', '--json'])) } catch {}
  if (status?.BackendState !== 'Running') {
    if (platform === 'linux') {
      try { await run('systemctl', ['enable', '--now', 'tailscaled'], { label:'启动 Tailscale' }) }
      catch { await run('service', ['tailscaled', 'start'], { label:'启动 Tailscale' }) }
    }
    console.log('连接 Tailscale，请按终端或浏览器提示登录到控制主机所在的网络…')
    const [exe, argv] = tailArgs(['up', '--timeout=2m'])
    await run(exe, argv, { label:'等待 Tailscale 登录／系统授权', timeout:125_000 })
    status = JSON.parse(tailOutput(['status', '--json']))
  }
  const address = status?.Self?.TailscaleIPs?.find(ip => /^100\./.test(ip) && !ip.includes(':'))
  if (!address || status.BackendState !== 'Running') throw new Error('Tailscale 尚未连接，请完成登录后重跑原命令。')
  return address
}

async function installLinuxSSH() {
  if (find(['sshd', '/usr/sbin/sshd'])) return
  console.log('安装系统 OpenSSH…')
  if (find(['apt-get'])) await run('apt-get', ['-o', 'Acquire::Retries=0', '-o', 'Acquire::http::Timeout=15', '-o', 'Acquire::https::Timeout=15', 'update'], { label:'更新安装源', timeout:120_000 })
  if (find(['apt-get'])) await run('apt-get', ['-o', 'Acquire::Retries=0', '-o', 'Acquire::http::Timeout=15', '-o', 'Acquire::https::Timeout=15', 'install', '-y', 'openssh-server', 'git'], { label:'安装 OpenSSH', timeout:180_000, env: { ...process.env, DEBIAN_FRONTEND: 'noninteractive' } })
  else if (find(['dnf'])) await run('dnf', ['install', '-y', 'openssh-server', 'git'], { label:'安装 OpenSSH', timeout:180_000 })
  else if (find(['yum'])) await run('yum', ['install', '-y', 'openssh-server', 'git'], { label:'安装 OpenSSH', timeout:180_000 })
  else throw new Error('请先安装系统 openssh-server，再重跑原命令。')
}

async function configureSSH(deployment) {
  if (platform === 'linux') { await installLinuxSSH(); await mkdir('/run/sshd', { recursive: true, mode: 0o755 }) }
  const keygen = find(['ssh-keygen', '/usr/bin/ssh-keygen'])
  if (!keygen) throw new Error('系统缺少 ssh-keygen，请安装 OpenSSH。')
  await run(keygen, ['-A'])
  const rootHome = platform === 'darwin' ? '/var/root' : '/root'
  const sshDir = join(rootHome, '.ssh'), authorized = join(sshDir, 'authorized_keys')
  await mkdir(sshDir, { recursive: true, mode: 0o700 })
  const previous = await readFile(authorized, 'utf8').catch(error => { if (error.code === 'ENOENT') return ''; throw error })
  const marker = `relay:${deployment.id}`
  const lines = previous.split('\n').filter(line => !line.endsWith(` ${marker}`))
  lines.push(`from="${deployment.controlAddress}",no-agent-forwarding,no-X11-forwarding ${deployment.publicKey} ${marker}`)
  await writeFile(authorized, lines.filter(Boolean).join('\n') + '\n', { mode: 0o600 })
  await chmod(authorized, 0o600)
  const sshConfig = '/etc/ssh/sshd_config', include = 'Include /etc/ssh/relay-node.conf'
  const oldConfig = await readFile(sshConfig, 'utf8')
  await writeFile('/etc/ssh/relay-node.conf', 'PermitRootLogin prohibit-password\nPubkeyAuthentication yes\n', { mode: 0o600 })
  if (!oldConfig.split('\n').some(line => line.trim() === include)) await writeFile(sshConfig, `${include}\n${oldConfig}`)
  const sshd = find(['sshd', '/usr/sbin/sshd'])
  try { await run(sshd, ['-t']) }
  catch (error) { await writeFile(sshConfig, oldConfig); throw new Error('SSH 配置未能应用，已恢复原主配置；请处理现有 SSH 配置后重试。', { cause: error }) }
  if (platform === 'darwin') {
    const current = output('/usr/sbin/systemsetup', ['-getremotelogin'])
    if (!current.endsWith('On')) {
      try { await run('/usr/sbin/systemsetup', ['-setremotelogin', 'on'], { label:'启用 macOS 远程登录' }) } catch {}
      if (!output('/usr/sbin/systemsetup', ['-getremotelogin']).endsWith('On')) {
        throw new Error('请在“系统设置 → 通用 → 共享”打开“远程登录”。macOS 可能要求终端的完全磁盘访问权限；完成后重跑原命令。')
      }
    }
    let rootAuthority = ''
    try { rootAuthority = output('/usr/bin/dscl', ['.', '-read', '/Users/root', 'AuthenticationAuthority']) } catch {}
    if (!rootAuthority || rootAuthority.includes('DisabledUser')) {
      const admin = process.env.SUDO_USER && process.env.SUDO_USER !== 'root' ? process.env.SUDO_USER : output('/usr/bin/stat', ['-f', '%Su', '/dev/console'])
      console.log('此 Mac 的 root 账号尚未启用。系统接下来会要求管理员密码及本机 root 密码；密码只交给本机系统工具，不会发送给 Relay。')
      const terminal = openSync('/dev/tty', 'r+')
      try { await run('/usr/sbin/dsenableroot', ['-u', admin], { label:'等待本机 root 授权', timeout:180_000, stdio:[terminal, terminal, terminal] }) }
      finally { closeSync(terminal) }
    }
    let restrictedSSH = false
    try { output('/usr/bin/dscl', ['.', '-read', '/Groups/com.apple.access_ssh']); restrictedSSH = true } catch {}
    if (restrictedSSH) await run('/usr/sbin/dseditgroup', ['-o', 'edit', '-a', 'root', '-t', 'user', 'com.apple.access_ssh'])
  } else {
    let started = false
    for (const service of ['ssh', 'sshd']) {
      try { await run('systemctl', ['enable', '--now', service]); try { await run('systemctl', ['reload', service]) } catch {}; started = true; break } catch {}
    }
    if (!started) { await run('service', ['ssh', 'start']); await run('service', ['ssh', 'reload']) }
  }
  return (await readFile('/etc/ssh/ssh_host_ed25519_key.pub', 'utf8')).trim()
}

async function installRuntime(deployment) {
  console.log('安装 Relay 节点与原生 DSH 执行组件…')
  for (const name of ['dsh-packages.tgz', `native-${platform}-${process.arch}.tgz`]) {
    const archive = join(stage, name)
    await installFile(`${origin}/api/node-artifacts/${name}`, archive)
    await run('tar', ['-xzf', archive, '-C', root], { label:'安装原生 DSH 包及平台依赖' })
  }
  if (platform === 'darwin') await chmod(`${root}/node_modules/node-pty/prebuilds/${platform}-${process.arch}/spawn-helper`, 0o755)
  await installFile(`${origin}/api/node-artifacts/LICENSE-DSH`, `${root}/lib/LICENSE-DSH`)
  await installFile(`${origin}/api/node-artifacts/relay-node-${platform}-${arch}`, `${root}/bin/relay-node-bin`, 0o755)
  const nodeWrapper = `#!/bin/sh\nexport PATH=/opt/relay/node/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin\nfor relay_arg in "$@"; do\n  if [ "$relay_arg" = "/opt/relay/node/node_modules/@deepseek-ai/dsh-ssh/lib/helper.js" ]; then\n    exec /opt/relay/node/bin/node-native "$@" 2>/var/lib/relay-node/helper-error.log\n  fi\ndone\nexec /opt/relay/node/bin/node-native "$@"\n`
  await writeFile(`${root}/bin/node`, nodeWrapper, { mode: 0o755 }); await chmod(`${root}/bin/node`, 0o755)
  await writeFile(`${root}/bin/relay-node`, '#!/bin/sh\nexport PATH=/opt/relay/node/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin\nexec /opt/relay/node/bin/relay-node-bin "$@"\n', { mode: 0o755 })
  await chmod(`${root}/bin/relay-node`, 0o755)
  // rc.3 resolves ripgrep on the controller; install the target architecture's
  // original package binary at that exact path, preserving the native tool.
  const npmArch = arch === 'amd64' ? 'x64' : arch
  const version = deployment.ripgrepVersion
  if (!/^\d+\.\d+\.\d+$/.test(version) || !deployment.searchExecutable.startsWith('/')) throw new Error('节点搜索工具发布配置无效。')
  const archive = join(stage, 'ripgrep.tgz'), unpack = join(stage, 'ripgrep')
  await mkdir(unpack)
  await installFile(`${origin}/api/node-artifacts/ripgrep-${platform}-${npmArch}.tgz`, archive)
  await run('tar', ['-xzf', archive, '-C', unpack], { label:'解包节点搜索工具' })
  await mkdir(dirname(deployment.searchExecutable), { recursive: true, mode: 0o755 })
  await writeFile(deployment.searchExecutable, await readFile(join(unpack, 'package', 'bin', 'rg')), { mode: 0o755 })
  await chmod(deployment.searchExecutable, 0o755)
  await mkdir('/opt/relay/projects', { recursive: true, mode: 0o755 })
}

try {
  if (process.getuid?.() !== 0) throw new Error('安装需要管理员权限。')
  if (!['linux', 'darwin'].includes(platform) || !['amd64', 'arm64'].includes(arch)) throw new Error('目前支持 Linux／WSL、macOS 的 amd64 和 arm64。')
  stage = await mkdtemp(join(tmpdir(), 'relay-node-install-'))
  console.log('[4/6] 获取接入配置并连接 Tailscale…')
  await mkdir(stateDir, { recursive: true, mode: 0o700 })
  const identityPath = join(stateDir, 'identity.json')
  let identity
  try { identity = JSON.parse(await readFile(identityPath, 'utf8')) } catch (error) { if (error.code !== 'ENOENT') throw error }
  if (!identity) { identity = { id: randomUUID() }; await writeFile(identityPath, JSON.stringify(identity), { mode: 0o600 }) }
  const address = await tailscaleAddress()
  if (platform === 'linux') await installLinuxSSH()
  const keygen = find(['ssh-keygen', '/usr/bin/ssh-keygen'])
  if (!keygen) throw new Error('系统缺少 ssh-keygen，请安装 OpenSSH。')
  await run(keygen, ['-A'])
  const device = { device_id: identity.id, hostname: await nodeName(), address, host_key: (await readFile('/etc/ssh/ssh_host_ed25519_key.pub', 'utf8')).trim() }
  const deployment = await api('/api/node-join/prepare', device, { timeout:30 })
  if (!deployment.recheck) {
    console.log('[5/6] 安装节点组件并配置系统 SSH…')
    await installRuntime(deployment)
    device.host_key = await configureSSH(deployment)
  } else {
    console.log('[5/6] 复用原节点组件，继续确认连接…')
  }
  console.log('[6/6] 确认 SSH 与 DSH 执行环境…')
  const result = await api('/api/node-join/complete', device)
  if (result.ready !== true) throw new Error('节点执行环境尚未接通，请重试。')
  await writeFile(join(stateDir, 'connection.json'), JSON.stringify({ server:origin, id:result.id }), { mode:0o600 })
  console.log(`已接入：${result.name}。可以返回 Relay 选择此节点。`)
} catch (error) {
  const message = error instanceof Error ? error.message : String(error)
  console.error(message)
  if (message.includes('DSH') || message.includes('SSH helper')) {
    const detail = await readFile(join(stateDir, 'helper-error.log'), 'utf8').catch(() => '')
    if (detail.trim()) console.error('节点执行组件的实际错误：\n' + detail.trim().split('\n').slice(-12).join('\n'))
  }
  try { if (stage) await api('/api/node-join/failure', { error:message }, { timeout:5 }) } catch {}
  process.exitCode ||= 1
} finally { if (stage) await rm(stage, { recursive: true, force: true }) }
