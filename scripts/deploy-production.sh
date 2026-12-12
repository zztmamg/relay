#!/bin/sh
# Build and deploy Relay's control plane, runtime program and web UI without
# separate tests. The new version must become healthy or the previous one is
# restored. RELAY_DEPLOY_SSH can select an SSH client.
set -eu

project_root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
# Keep deployment targets in the operator's environment or local Git config.
deploy_host=${RELAY_DEPLOY_HOST:-$(git -C "$project_root" config --local --get relay.deployHost 2>/dev/null || :)}
deploy_ssh=${RELAY_DEPLOY_SSH:-$(git -C "$project_root" config --local --get relay.deploySSH 2>/dev/null || :)}
deploy_ssh=${deploy_ssh:-ssh}
case "$deploy_host" in
  ""|-*) echo 'Set RELAY_DEPLOY_HOST or configure relay.deployHost locally before deploying.' >&2; exit 2 ;;
esac
stage=$(mktemp -d "${TMPDIR:-/tmp}/relay-deploy.XXXXXXXX")
trap 'rm -rf "$stage"' EXIT HUP INT TERM

printf '%s\n' 'Building Relay control plane...'
(cd "$project_root" && GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o "$stage/relay" ./cmd/relay)
printf '%s\n' 'Building DSH runtime bundle...'
(cd "$project_root/runtime" && npm run build)
# Ship the whole runtime program, not only the bundle: the launcher, readiness
# probe and the upstream prompts/skills the bundle reads at run time must match
# it. Dependencies stay on the host and are compared before services stop.
mkdir -p "$stage/runtime/lib" "$stage/runtime/vendor/superagent"
cp "$project_root/runtime/lib/plugin.js" "$project_root/runtime/lib/plugin.js.map" "$project_root/runtime/lib/presets.patch.yml" "$stage/runtime/lib/"
cp "$project_root/runtime/start.mjs" "$project_root/runtime/lifecycle.mjs" "$project_root/runtime/ready.mjs" "$project_root/runtime/maintenance.mjs" \
  "$project_root/runtime/profile.patch.yml" "$project_root/runtime/package.json" "$project_root/runtime/package-lock.json" "$stage/runtime/"
cp -R "$project_root/runtime/vendor/superagent/prompts" "$project_root/runtime/vendor/superagent/skills" "$stage/runtime/vendor/superagent/"
cp "$project_root/runtime/vendor/superagent/package.json" "$project_root/runtime/vendor/superagent/cordis.patch.yml" "$project_root/runtime/vendor/superagent/LICENSE" "$stage/runtime/vendor/superagent/"
revision=$(cd "$project_root" && git rev-parse --short HEAD 2>/dev/null || echo unknown)
if [ -n "$(cd "$project_root" && git status --porcelain 2>/dev/null)" ]; then revision="$revision-dirty"; fi
printf '%s\n' "$revision" > "$stage/revision"
printf '%s\n' 'Building node installation packages...'
(cd "$project_root/runtime" && node build-node-artifacts.mjs "$stage/node-artifacts")
for node_target in linux-amd64 linux-arm64 darwin-amd64 darwin-arm64; do
  node_os=${node_target%-*}
  node_arch=${node_target#*-}
  (cd "$project_root" && GOOS="$node_os" GOARCH="$node_arch" CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o "$stage/node-artifacts/relay-node-$node_target" ./cmd/relay-node)
  # Nodes download this compressed copy when they update themselves.
  gzip -9 -n -c "$stage/node-artifacts/relay-node-$node_target" > "$stage/node-artifacts/relay-node-$node_target.gz"
done
printf '%s\n' 'Building web UI...'
(cd "$project_root/web" && npm exec -- vite build --logLevel warn --outDir "$stage/dist")
mv "$stage/node-artifacts" "$stage/dist/node-artifacts"
tar -czf "$stage/release.tgz" -C "$stage" relay runtime dist revision

printf '%s\n' 'Uploading and deploying...'
"$deploy_ssh" "$deploy_host" 'set -eu
umask 077
release=$(mktemp -d /opt/relay/releases/relay-deploy-XXXXXXXX)
tar -xzmf - -C "$release"
cp -a /opt/relay/control/bin/relay "$release/relay-before"
cp -a /opt/relay/dsh-runtime/lib "$release/runtime-lib-before"
cp -an /opt/relay/control/web/dist/assets/. "$release/dist/assets/"
# Prepare fixed upstream installation packages before stopping the services.
# Client machines then download through the same Relay origin, and releases
# reuse this cache without downloading Node on every deployment or retry.
node_packages=/opt/relay/node-packages
node_version=v24.22.2
rg_version=$(/opt/relay/runtime/node/bin/node -p "JSON.parse(require(\"fs\").readFileSync(process.argv[1], \"utf8\")).ripgrepVersion" "$release/dist/node-artifacts/manifest.json")
native_system_version=$(/opt/relay/runtime/node/bin/node -p "JSON.parse(require(\"fs\").readFileSync(process.argv[1], \"utf8\")).nativeVersions.system" "$release/dist/node-artifacts/manifest.json")
native_koffi_version=$(/opt/relay/runtime/node/bin/node -p "JSON.parse(require(\"fs\").readFileSync(process.argv[1], \"utf8\")).nativeVersions.koffi" "$release/dist/node-artifacts/manifest.json")
mkdir -p "$node_packages"
chmod 755 "$node_packages"
node_partial=""
native_stage=""
trap '\''if [ -n "$node_partial" ]; then rm -f "$node_partial"; fi; if [ -n "$native_stage" ]; then rm -rf "$native_stage"; fi'\'' EXIT
for node_platform in linux darwin; do
  for node_architecture in x64 arm64; do
    node_file="node-$node_version-$node_platform-$node_architecture.tar.gz"
    if [ ! -s "$node_packages/$node_file" ]; then
      printf "Preparing node package: %s\n" "$node_file"
      node_partial="$node_packages/$node_file.partial-$$"
      curl --proto "=https" --proto-redir "=https" --tlsv1.2 -fSL --connect-timeout 10 --max-time 90 --speed-time 20 --speed-limit 1024 \
        "https://nodejs.org/dist/$node_version/$node_file" -o "$node_partial"
      mv "$node_partial" "$node_packages/$node_file"
      chmod 644 "$node_packages/$node_file"
    fi
    ln -s "$node_packages/$node_file" "$release/dist/node-artifacts/node-$node_platform-$node_architecture.tar.gz"
    rg_file="ripgrep-$node_platform-$node_architecture-$rg_version.tgz"
    if [ ! -s "$node_packages/$rg_file" ]; then
      printf "Preparing search package: %s\n" "$rg_file"
      node_partial="$node_packages/$rg_file.partial-$$"
      curl --proto "=https" --proto-redir "=https" --tlsv1.2 -fSL --connect-timeout 10 --max-time 60 --speed-time 20 --speed-limit 1024 \
        "https://registry.npmjs.org/@vscode/ripgrep-$node_platform-$node_architecture/-/ripgrep-$node_platform-$node_architecture-$rg_version.tgz" -o "$node_partial"
      mv "$node_partial" "$node_packages/$rg_file"
      chmod 644 "$node_packages/$rg_file"
    fi
    ln -s "$node_packages/$rg_file" "$release/dist/node-artifacts/ripgrep-$node_platform-$node_architecture.tgz"
    native_file="native-$node_platform-$node_architecture-system$native_system_version-koffi$native_koffi_version.tgz"
    if [ ! -s "$node_packages/$native_file" ]; then
      native_stage=$(mktemp -d "$node_packages/.native.XXXXXXXX")
      for native_kind in system koffi; do
        if [ "$native_kind" = system ]; then
          native_name="@deepseek-ai/node-addon-system-$node_platform-$node_architecture"
          native_leaf="node-addon-system-$node_platform-$node_architecture"
          native_version="$native_system_version"
        else
          native_name="@koromix/koffi-$node_platform-$node_architecture"
          native_leaf="koffi-$node_platform-$node_architecture"
          native_version="$native_koffi_version"
        fi
        native_package="$node_packages/$native_leaf-$native_version.tgz"
        if [ ! -s "$native_package" ]; then
          printf "Preparing DSH native package: %s\n" "$native_name"
          node_partial="$native_package.partial-$$"
          curl --proto "=https" --proto-redir "=https" --tlsv1.2 -fSL --connect-timeout 10 --max-time 60 --speed-time 20 --speed-limit 1024 \
            "https://registry.npmjs.org/$native_name/-/$native_leaf-$native_version.tgz" -o "$node_partial"
          mv "$node_partial" "$native_package"
        fi
        mkdir -p "$native_stage/node_modules/$native_name"
        tar -xzf "$native_package" -C "$native_stage/node_modules/$native_name" --strip-components=1
      done
      node_partial="$node_packages/$native_file.partial-$$"
      tar -czf "$node_partial" -C "$native_stage" node_modules
      mv "$node_partial" "$node_packages/$native_file"
      chmod 644 "$node_packages/$native_file"
      rm -rf "$native_stage"
      native_stage=""
    fi
    ln -s "$node_packages/$native_file" "$release/dist/node-artifacts/native-$node_platform-$node_architecture.tgz"
  done
done
chmod -R a+rX "$release/dist"
# Changed dependencies need the full release installer; this script only
# replaces program files and would otherwise start a runtime against old
# packages. Checked before anything is stopped. What counts is what npm would
# install, which is every resolved package in the lock file, not the project
# entry at its top: declaring a direct dependency on a package that another
# one already brought in changes the file without changing a single package.
if [ -f /opt/relay/dsh-runtime/package-lock.json ]; then
  if ! cmp -s "$release/runtime/package-lock.json" /opt/relay/dsh-runtime/package-lock.json; then
    if ! /opt/relay/runtime/node/bin/node -e "
      const fs = require(\"fs\"), { isDeepStrictEqual } = require(\"util\")
      const resolved = file => { const { packages } = JSON.parse(fs.readFileSync(file, \"utf8\")); if (!packages) throw new Error(\"lock file has no packages section\"); delete packages[\"\"]; return packages }
      const next = resolved(process.argv[1]), installed = resolved(process.argv[2]), names = Object.keys(next)
      process.exit(names.length === Object.keys(installed).length && names.every(name => isDeepStrictEqual(next[name], installed[name])) ? 0 : 1)
    " "$release/runtime/package-lock.json" /opt/relay/dsh-runtime/package-lock.json; then
      echo "Runtime dependencies changed. Use scripts/install-production-release.sh for this release; nothing was stopped." >&2
      exit 1
    fi
    echo "Note: package-lock.json differs only in the project entry; every package to install is unchanged."
  fi
else
  echo "Note: the host has no runtime package-lock.json yet, so dependencies could not be compared this time."
fi
mkdir "$release/runtime-before"
for runtime_file in start.mjs lifecycle.mjs ready.mjs maintenance.mjs profile.patch.yml package.json package-lock.json; do
  if [ -e "/opt/relay/dsh-runtime/$runtime_file" ]; then cp -a "/opt/relay/dsh-runtime/$runtime_file" "$release/runtime-before/"; fi
done
if [ -d /opt/relay/dsh-runtime/vendor ]; then cp -a /opt/relay/dsh-runtime/vendor "$release/runtime-before/vendor"; fi
cp -a /opt/relay/bin/relay-node-bin "$release/relay-node-before"
stopped=0
restore_previous() {
  result=$?
  trap - EXIT
  if [ -n "$node_partial" ]; then rm -f "$node_partial"; fi
  if [ -n "$native_stage" ]; then rm -rf "$native_stage"; fi
  if [ "$result" -eq 0 ] || [ "$stopped" -eq 0 ]; then exit "$result"; fi
  echo "Deployment failed; restoring the previous program and web files..." >&2
  systemctl stop relay-control.service relay-dsh.service || true
  install -m 755 "$release/relay-before" /opt/relay/control/bin/relay
  install -m 755 "$release/relay-node-before" /opt/relay/bin/relay-node-bin
  rm -rf /opt/relay/dsh-runtime/lib
  cp -a "$release/runtime-lib-before" /opt/relay/dsh-runtime/lib
  rm -rf /opt/relay/dsh-runtime/vendor
  cp -a "$release/runtime-before/." /opt/relay/dsh-runtime/
  if [ -d "$release/dist-before" ]; then
    rm -rf /opt/relay/control/web/dist
    mv "$release/dist-before" /opt/relay/control/web/dist
  fi
  if systemctl start relay-control.service relay-dsh.service; then
    echo "Previous version restored and running. Failed release kept at: $release" >&2
  else
    echo "Previous version restored but did not start. Check: journalctl -u relay-control -u relay-dsh" >&2
  fi
  exit "$result"
}
trap restore_previous EXIT
stopped=1
systemctl stop relay-control.service relay-dsh.service
install -m 755 "$release/relay" /opt/relay/control/bin/relay
install -m 755 "$release/dist/node-artifacts/relay-node-linux-amd64" /opt/relay/bin/relay-node-bin
cp -a "$release/runtime/." /opt/relay/dsh-runtime/
cp "$release/revision" /opt/relay/control/revision
mv /opt/relay/control/web/dist "$release/dist-before"
mv "$release/dist" /opt/relay/control/web/dist
# relay-dsh waits for product bootstrap through its own readiness probe, so a
# successful start already means the runtime is ready.
systemctl start relay-control.service relay-dsh.service
# relay-control is Type=simple: a binary that exits right after launch still
# counts as started. Require it to stay up and answer its health endpoint.
service_env=/opt/relay/control/data/mvp/config/service.env
listen=$(sed -n "s/^RELAY_ADDR=//p; s/^RELAY_LISTEN=//p" "$service_env" | head -n 1 | tr -d "\"")
case "$listen" in "") listen=127.0.0.1:7700 ;; :*) listen="127.0.0.1$listen" ;; 0.0.0.0:*) listen="127.0.0.1:${listen#0.0.0.0:}" ;; esac
healthy=0
for attempt in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15; do
  sleep 2
  systemctl is-active --quiet relay-control.service || continue
  systemctl is-active --quiet relay-dsh.service || continue
  if curl -fsS --max-time 5 "http://$listen/api/health" >/dev/null 2>&1; then healthy=1; break; fi
done
if [ "$healthy" -ne 1 ]; then
  echo "New version did not become healthy within 30 seconds." >&2
  systemctl show relay-control.service relay-dsh.service -p ActiveState -p Result -p NRestarts >&2
  exit 1
fi
# Keep the five most recent quick-deploy backups.
ls -1dt /opt/relay/releases/relay-deploy-* 2>/dev/null | tail -n +6 | while read -r old_release; do rm -rf "$old_release"; done
printf "Deployment finished and healthy (revision %s). Previous program and web files: %s\n" "$(cat "$release/revision")" "$release"
' < "$stage/release.tgz"
