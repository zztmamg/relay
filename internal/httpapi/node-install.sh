#!/bin/bash
set -euo pipefail
umask 077
relay_server="${1:?Relay server URL required}"
relay_code="${2:?One-time join code required}"
case "$relay_server" in https://*) ;; *) echo 'Relay 地址必须使用 HTTPS。' >&2; exit 1 ;; esac
if ! [[ "$relay_code" =~ ^[a-f0-9]{48}$ ]]; then echo '接入码无效，请从网页重新复制。' >&2; exit 1; fi
relay_stage=$(mktemp -d)
relay_step='准备安装'
relay_delegated=0
relay_node_started=0
relay_error=''
relay_cleanup() {
  relay_result=$?
  trap - EXIT INT TERM
  if [ "$relay_result" -ne 0 ] && [ "$relay_delegated" -eq 0 ] && [ "$relay_node_started" -eq 0 ]; then
    relay_message=${relay_error:-"$relay_step 失败，安装已停止。可修复网络或系统授权后重跑命令。"}
    printf '\n%s\n' "$relay_message" >&2
    printf '{"error":"%s"}\n' "$relay_message" > "$relay_stage/error.json"
    printf 'header = "Authorization: NodeJoin %s"\n' "$relay_code" |
      curl --config - --proto '=https' --tlsv1.2 -fsS --connect-timeout 3 --max-time 5 \
        -H 'Content-Type: application/json' --data-binary "@$relay_stage/error.json" \
        "$relay_server/api/node-join/failure" -o /dev/null 2>/dev/null || true
  fi
  rm -rf "$relay_stage"
  exit "$relay_result"
}
trap relay_cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

relay_download() {
  relay_step=$1
  printf '\n%s\n' "$relay_step"
  if ! curl --proto '=https' --proto-redir '=https' --tlsv1.2 -fSL \
      --connect-timeout 10 --max-time "$4" --speed-time 20 --speed-limit 1024 \
      "$2" -o "$3"; then
    relay_error="$relay_step 失败或下载停滞。已停止，不会一直等待；请确认网络／代理后重跑命令。"
    return 1
  fi
}
relay_usable_node() {
  case "$1" in /*) ;; *) return 1 ;; esac
  "$1" -e 'const [major,minor]=process.versions.node.split(".").map(Number); if(major<24 || major===24&&minor<9) process.exit(1)' >/dev/null 2>&1
}
if [ "$(id -u)" -ne 0 ]; then
  relay_step='等待本机管理员授权'
  printf '%s\n' '[1/6] 等待本机管理员授权（密码不会发送到 Relay）…'
  sudo -v </dev/tty
  relay_existing_node=$(command -v node || true)
  if ! relay_usable_node "$relay_existing_node"; then relay_existing_node=''; fi
  # Keep explicit network settings across sudo without preserving all env.
  relay_environment=("RELAY_NODE_EXISTING=$relay_existing_node")
  for relay_proxy in http_proxy https_proxy all_proxy no_proxy HTTP_PROXY HTTPS_PROXY ALL_PROXY NO_PROXY RELAY_NODE_NAME; do
    relay_value=$(printenv "$relay_proxy" || true)
    if [ -n "$relay_value" ]; then relay_environment+=("$relay_proxy=$relay_value"); fi
  done
  relay_download '下载管理员安装入口（最多 45 秒）…' "$relay_server/api/node-install.sh" "$relay_stage/install.sh" 45
  relay_delegated=1
  sudo env "${relay_environment[@]}" /bin/bash "$relay_stage/install.sh" "$relay_server" "$relay_code"
  exit
fi
case "$(uname -s)" in Linux) relay_platform=linux ;; Darwin) relay_platform=darwin ;; *) echo '请在 Linux、WSL 或 macOS 终端运行。' >&2; exit 1 ;; esac
case "$(uname -m)" in x86_64|amd64) relay_arch=x64 ;; aarch64|arm64) relay_arch=arm64 ;; *) echo '目前支持 amd64 和 arm64。' >&2; exit 1 ;; esac
relay_root=/opt/relay/node
relay_node_version=v24.22.2
mkdir -p "$relay_root/bin" "$relay_root/lib"
relay_step='准备 Node.js 运行环境'
if relay_usable_node "$relay_root/bin/node-native"; then
  printf '\n%s\n' "[2/6] 使用已安装的节点运行环境（$("$relay_root/bin/node-native" --version)）。"
else
  relay_existing_node=${RELAY_NODE_EXISTING:-$(command -v node || true)}
  case "$relay_existing_node" in "$relay_root"/*) relay_existing_node='' ;; esac
  if relay_usable_node "$relay_existing_node"; then
    relay_existing_node=$("$relay_existing_node" -p 'process.execPath')
    rm -f "$relay_root/bin/node-native"
    ln -s "$relay_existing_node" "$relay_root/bin/node-native"
    printf '\n%s\n' "[2/6] 复用本机 Node.js（$("$relay_root/bin/node-native" --version)），跳过运行环境下载。"
  else
    relay_download "[2/6] 下载 Node.js $relay_node_version（通过 Relay，最多 180 秒）…" \
      "$relay_server/api/node-artifacts/node-$relay_platform-$relay_arch.tar.gz" "$relay_stage/node.tar.gz" 180
    relay_step='解包 Node.js 运行环境'
    tar -xzf "$relay_stage/node.tar.gz" -C "$relay_stage"
    rm -f "$relay_root/bin/node-native"
    install -m 755 "$relay_stage/node-$relay_node_version-$relay_platform-$relay_arch/bin/node" "$relay_root/bin/node-native"
  fi
fi
relay_download '[3/6] 下载节点接入程序（最多 45 秒）…' "$relay_server/api/node-artifacts/setup.mjs" "$relay_stage/setup.mjs" 45
install -m 600 "$relay_stage/setup.mjs" "$relay_root/lib/setup.mjs"
relay_node_started=1
"$relay_root/bin/node-native" "$relay_root/lib/setup.mjs" "$relay_server" "$relay_code"
