#!/bin/sh
# The official SSH helper and its subprocesses share the node toolchain.
export PATH=/opt/relay/runtime/git/bin:/opt/relay/runtime/node/bin:/usr/local/bin:/usr/bin:/bin
if [ -d /opt/relay/runtime/git/libexec/git-core ]; then
  export GIT_EXEC_PATH=/opt/relay/runtime/git/libexec/git-core
  export GIT_TEMPLATE_DIR=/opt/relay/runtime/git/share/git-core/templates
fi
exec /opt/relay/runtime/node/bin/node "$@"
