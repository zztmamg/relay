#!/bin/sh
# Install alongside relay-node-bin under /opt/relay/bin. The runtime lives in
# its own prefix; it does not replace the host's Node or package installation.
export PATH=/opt/relay/runtime/git/bin:/opt/relay/runtime/node/bin:/opt/relay/runtime/pi/node_modules/.bin:/opt/relay/runtime/codex/node_modules/.bin:/usr/local/bin:/usr/bin:/bin
if [ -d /opt/relay/runtime/git/libexec/git-core ]; then
  export GIT_EXEC_PATH=/opt/relay/runtime/git/libexec/git-core
  export GIT_TEMPLATE_DIR=/opt/relay/runtime/git/share/git-core/templates
fi
export RELAY_TOOLCHAIN_ROOTS=/opt/relay/runtime/node
exec /opt/relay/bin/relay-node-bin "$@"
