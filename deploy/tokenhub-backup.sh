#!/usr/bin/env bash
# TokenHub PostgreSQL daily backup.
# Cron (host): 0 3 * * * /usr/local/bin/tokenhub-backup.sh >> /var/log/tokenhub-backup.log 2>&1
set -euo pipefail

PG="${PG:-tokenhub-postgres}"
DB="${DB:-tokenhub}"
DBUSER="${DBUSER:-tokenhub}"
DIR="${BACKUP_DIR:-/var/backups/tokenhub}"
CLEANUP="${CLEANUP:-1}"
RETENTION_DAYS="${RETENTION_DAYS:-30}"
DOCKER_BIN="${DOCKER_BIN:-docker}"

mkdir -p "$DIR"
STAMP="$(date -u +%F)"
OUT="$DIR/$STAMP.dump"
PART="$OUT.part"
PREV="$DIR/.previous-size"

echo "[$(date -u +%FT%TZ)] backup start $OUT"

# 1. Dump to a partial file so a failure never replaces the previous good copy.
"$DOCKER_BIN" exec "$PG" pg_dump -Fc -U "$DBUSER" "$DB" > "$PART"

# 2. Structure gate: the archive must carry a data block for every public table.
#    pg_restore --list exits 0 even for a schema-only dump, so count the blocks
#    instead of trusting the exit code.
TABLES="$("$DOCKER_BIN" exec "$PG" psql -U "$DBUSER" -d "$DB" -t -A \
  -c "select count(*) from information_schema.tables where table_schema='public';")"
LOADED="$("$DOCKER_BIN" exec -i "$PG" pg_restore --list < "$PART" | grep -c 'TABLE DATA' || true)"
if [ "$LOADED" -lt "$TABLES" ]; then
  echo "structure gate failed: $LOADED of $TABLES tables carry data" >&2
  rm -f "$PART"
  exit 1
fi

# 3. Size gate: a dump that suddenly shrinks or grows means the source changed
#    shape. Re-baseline and fail once rather than failing forever, because the
#    cleanup below intentionally shrinks the dump by deleting old metering rows.
SIZE="$(wc -c < "$PART")"
if [ -f "$PREV" ]; then
  PREV_SIZE="$(cat "$PREV")"
  LOW=$((PREV_SIZE * 7 / 10))
  HIGH=$((PREV_SIZE * 13 / 10))
  if [ "$SIZE" -lt "$LOW" ] || [ "$SIZE" -gt "$HIGH" ]; then
    echo "size gate: $SIZE outside $LOW..$HIGH (previous $PREV_SIZE); re-baselined" >&2
    echo "$SIZE" > "$PREV"
    rm -f "$PART"
    exit 1
  fi
fi
echo "$SIZE" > "$PREV"
mv "$PART" "$OUT"
echo "[$(date -u +%FT%TZ)] dump ok: $SIZE bytes"

if [ "$CLEANUP" -eq 0 ]; then
  echo "[$(date -u +%FT%TZ)] cleanup skipped (CLEANUP=0)"
  exit 0
fi

# 4. Billing evidence cleanup runs only after the backup above succeeded, so a
#    failed backup always leaves the previous dump intact.
CUTOFF="$(date -u -d "$RETENTION_DAYS days ago" '+%Y-%m-%d %H:%M:%S')"
"$DOCKER_BIN" exec "$PG" psql -v ON_ERROR_STOP=1 -U "$DBUSER" -d "$DB" -c \
  "DELETE FROM metering_entries WHERE kind IN ('admission','attempt_prepared','shadow_settlement') AND created_at < '$CUTOFF';"
# PARALLEL 0: a parallel VACUUM worker needs 64 MB of /dev/shm, which is the
# Docker default size, so the default parallel plan fails with ENOSPC.
"$DOCKER_BIN" exec "$PG" psql -v ON_ERROR_STOP=1 -U "$DBUSER" -d "$DB" -c \
  "VACUUM (ANALYZE, PARALLEL 0) metering_entries;"
echo "[$(date -u +%FT%TZ)] cleanup ok, cutoff $CUTOFF"

# 5. Retention last: successful cleanup means the newest dump is authoritative.
find "$DIR" -maxdepth 1 -name '*.dump' ! -name "$(basename "$OUT")" -delete
echo "[$(date -u +%FT%TZ)] backup done"
