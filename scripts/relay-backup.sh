#!/bin/sh
# Daily backup of Relay to Cloudflare R2 with restic, while services keep running.
#
# What is saved: a consistent PostgreSQL dump, a consistent copy of every
# SQLite store (task and session state), and the configuration directory.
# restic encrypts everything before upload and keeps history, so a deleted or
# damaged file can be restored from an earlier day.
#
# Settings come from /etc/relay/backup.env (mode 600):
#   RESTIC_REPOSITORY=s3:https://<account-id>.r2.cloudflarestorage.com/<bucket>/relay
#   RESTIC_PASSWORD=<long random string; losing it makes the backup unreadable>
#   AWS_ACCESS_KEY_ID=<R2 access key>   AWS_SECRET_ACCESS_KEY=<R2 secret key>
# First use: run `restic init` once with the same environment.
set -eu
umask 077
: "${RESTIC_REPOSITORY:?set RESTIC_REPOSITORY in /etc/relay/backup.env}"
: "${RESTIC_PASSWORD:?set RESTIC_PASSWORD in /etc/relay/backup.env}"
root=${RELAY_ROOT:-/opt/relay}
database=${RELAY_BACKUP_DATABASE_CONTAINER:-relay-postgres}
# systemd gives the service no HOME; restic needs somewhere for its cache.
export XDG_CACHE_HOME=${XDG_CACHE_HOME:-/var/cache/relay-restic}
# sqlite3 must be at least as new as the runtime's SQLite, or it cannot read
# the stores' schema (Ubuntu 20.04 ships 3.31; /usr/local/bin has 3.54).
PATH=/usr/local/bin:$PATH
for tool in restic sqlite3 docker; do
  command -v "$tool" >/dev/null || { echo "relay-backup: $tool is not installed" >&2; exit 1; }
done
stage=$(mktemp -d "$root/backup-stage.XXXXXXXX")
trap 'rm -rf "$stage"' EXIT

# pg_dump reads one consistent snapshot without blocking writers.
docker exec "$database" sh -c 'pg_dump -Fc -U "$POSTGRES_USER" "$POSTGRES_DB"' > "$stage/relay.pgdump"
test -s "$stage/relay.pgdump"

# SQLite files cannot be copied safely while in use; .backup takes a
# consistent copy, and each copy is checked before it is kept. Any failure
# fails the whole backup instead of silently leaving a store out.
find "$root/dsh-state" "$root/dsh-home" -type f \( -name '*.sqlite' -o -name '*.sqlite3' -o -name '*.db' \) 2>/dev/null > "$stage/stores.list"
count=0
while read -r file; do
  target="$stage/${file#"$root/"}"
  mkdir -p "$(dirname "$target")"
  sqlite3 -readonly "$file" ".backup '$target'"
  [ "$(sqlite3 -readonly "$target" 'PRAGMA integrity_check;')" = ok ] || { echo "relay-backup: integrity check failed for $file" >&2; exit 1; }
  count=$((count + 1))
done < "$stage/stores.list"
rm -f "$stage/stores.list"
echo "relay-backup: copied $count SQLite stores"

# Session files other than the databases, and the private configuration.
# The live database files are left out (they may be mid-write); the checked
# copies in the staging directory are what is saved. The exclusions are
# anchored to the live directories so they do not also drop those copies.
restic backup --tag relay --host relay \
  --exclude "$root/dsh-state/**/*.sqlite*" --exclude "$root/dsh-state/**/*.db*" \
  --exclude "$root/dsh-home/**/*.sqlite*" --exclude "$root/dsh-home/**/*.db*" \
  --exclude "$root/dsh-state/*.sqlite*" --exclude "$root/dsh-home/*.sqlite*" \
  "$stage" "$root/dsh-state" "$root/dsh-home" "$root/control/data/mvp/config"

# Keep 7 daily, 4 weekly and 6 monthly snapshots.
restic forget --tag relay --keep-daily 7 --keep-weekly 4 --keep-monthly 6 --prune
echo "relay-backup: finished $(date -u +%Y-%m-%dT%H:%M:%SZ)"
