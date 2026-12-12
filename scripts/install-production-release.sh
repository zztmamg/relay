#!/bin/sh
set -eu
umask 077
release=${1:?absolute prepared release directory required}
case "$release" in /opt/relay/releases/*) ;; *) exit 2 ;; esac
node=/opt/relay/runtime/node/bin/node
test -s "$release/bin/relay"
test -s "$release/bin/relay-node-bin"
test -s "$release/runtime/lib/plugin.js"
test -s "$release/web/dist/index.html"
test ! -e "$release/program-before"
"$node" "$release/release-verify.mjs" before "$release"
mkdir "$release/program-before"
cp -a /opt/relay/control/bin/relay "$release/program-before/relay"
cp -a /opt/relay/bin/relay-node-bin "$release/program-before/relay-node-bin"
installed=0
started=0
recover_on_failure() {
  result=$?
  trap - EXIT
  if [ "$result" -eq 0 ]; then return; fi
  if [ "$started" -eq 0 ]; then
    if [ "$installed" -eq 1 ]; then
      install -m 755 "$release/program-before/relay" /opt/relay/control/bin/relay
      install -m 755 "$release/program-before/relay-node-bin" /opt/relay/bin/relay-node-bin
    fi
    if [ -d "$release/program-before/runtime" ]; then
      if [ -d /opt/relay/dsh-runtime ]; then mv /opt/relay/dsh-runtime "$release/failed-runtime"; fi
      mv "$release/program-before/runtime" /opt/relay/dsh-runtime
    fi
    if [ -d "$release/program-before/dist" ]; then
      if [ -d /opt/relay/control/web/dist ]; then mv /opt/relay/control/web/dist "$release/failed-dist"; fi
      mv "$release/program-before/dist" /opt/relay/control/web/dist
    fi
    systemctl start relay-control.service relay-dsh.service || true
    printf '%s\n' 'Release failed before new services started; previous programs restored, current data retained.'
  else
    # Old Go structs cannot safely rewrite newly initialized product fields.
    # Keep current data/programs for correction, never restore an old database
    # or resume old binaries after new work could have been accepted.
    printf '%s\n' 'Release validation failed after startup; current data and programs retained for correction.'
    systemctl show relay-control.service relay-dsh.service -p ActiveState -p Result -p MainPID
  fi
  exit "$result"
}
trap recover_on_failure EXIT
systemctl stop relay-control.service relay-dsh.service
test "$(systemctl show relay-control -p MainPID --value)" = 0
test "$(systemctl show relay-dsh -p MainPID --value)" = 0
test "$(systemctl show relay-control -p Result --value)" = success
test "$(systemctl show relay-dsh -p Result --value)" = success
"$node" "$release/release-verify.mjs" backup-db "$release"
cp -a /opt/relay/dsh-state "$release/state-before"
cp -a /opt/relay/dsh-home "$release/home-before"
cp -a /opt/relay/control/data "$release/control-data-before"
mv /opt/relay/dsh-runtime "$release/program-before/runtime"
mv "$release/runtime" /opt/relay/dsh-runtime
mv /opt/relay/control/web/dist "$release/program-before/dist"
mv "$release/web/dist" /opt/relay/control/web/dist
installed=1
install -m 755 "$release/bin/relay" /opt/relay/control/bin/relay
install -m 755 "$release/bin/relay-node-bin" /opt/relay/bin/relay-node-bin
started=1
systemctl start relay-control.service relay-dsh.service
"$node" "$release/release-verify.mjs" after "$release"
systemctl is-active --quiet relay-control.service
systemctl is-active --quiet relay-dsh.service
systemctl show relay-control.service relay-dsh.service -p ActiveState -p Result -p User -p NRestarts
printf '%s\n' 'Release installed; original tasks and session history preserved.'
