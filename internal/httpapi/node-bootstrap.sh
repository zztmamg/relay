#!/bin/bash
# Keep the complete bootstrap inside a function so an interrupted download
# cannot run an incomplete installer body through the shell pipe.
relay_bootstrap() (
  set -euo pipefail
  umask 077
  relay_server=__RELAY_SERVER__
  relay_code="${1:?请从 Relay 网页复制完整的接入命令}"
  if ! [[ "$relay_code" =~ ^[a-f0-9]{48}$ ]]; then
    printf '%s\n' '接入码无效，请从网页重新复制。' >&2
    exit 1
  fi
  relay_stage=$(mktemp -d)
  trap 'rm -rf "$relay_stage"' EXIT
  trap 'exit 130' INT
  trap 'exit 143' TERM
  printf '%s\n' '下载安装入口…'
  if ! curl --proto '=https' --proto-redir '=https' --tlsv1.2 -fsS \
      --connect-timeout 10 --max-time 45 --speed-time 20 --speed-limit 1024 \
      "$relay_server/api/node-install.sh" -o "$relay_stage/install.sh"; then
    printf '%s\n' '安装入口下载失败或超时，已停止，请确认网络后重跑命令。' >&2
    exit 1
  fi
  bash "$relay_stage/install.sh" "$relay_server" "$relay_code"
)
relay_bootstrap "$@"
