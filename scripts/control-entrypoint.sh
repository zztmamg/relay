#!/bin/sh
# Linux control plane; private installations are shared with the local node.
export PATH=/opt/relay/runtime/git/bin:/opt/relay/runtime/node/bin:/opt/relay/runtime/dws/node_modules/.bin:/usr/local/bin:/usr/bin:/bin
if [ -d /opt/relay/runtime/git/libexec/git-core ]; then
  export GIT_EXEC_PATH=/opt/relay/runtime/git/libexec/git-core
  export GIT_TEMPLATE_DIR=/opt/relay/runtime/git/share/git-core/templates
fi
export RELAY_TOOLCHAIN_ROOTS=/opt/relay/runtime/node
exec /opt/relay/control/bin/relay "$@"
