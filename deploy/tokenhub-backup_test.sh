#!/usr/bin/env bash
# Exercises the gates in tokenhub-backup.sh without a PostgreSQL or Docker.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
BACKUP_SCRIPT="$SCRIPT_DIR/tokenhub-backup.sh"
TEST_DIR="$(mktemp -d)"
FAKE_DOCKER="$TEST_DIR/docker"
BACKUP_DIR="$TEST_DIR/backups"
TABLE_COUNT=64

cleanup() {
  rm -rf "$TEST_DIR"
}
trap cleanup EXIT

# The shim answers the two docker calls the script makes. pg_dump writes a file of
# FAKE_DUMP_BYTES; pg_restore --list reports FAKE_DATA_BLOCKS data blocks.
cat >"$FAKE_DOCKER" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
case "$*" in
  *pg_dump*)
    head -c "${FAKE_DUMP_BYTES:-1024}" /dev/zero
    ;;
  *pg_restore*--list*)
    blocks="${FAKE_DATA_BLOCKS:-64}"
    i=1
    while [ "$i" -le "$blocks" ]; do
      printf '1234; 0 0 TABLE DATA public t%s postgres\n' "$i"
      i=$((i + 1))
    done
    ;;
  *information_schema.tables*)
    printf '%s\n' "${FAKE_TABLE_COUNT:-64}"
    ;;
  *VACUUM*)
    if [ "${FAKE_VACUUM_STATUS:-0}" -ne 0 ]; then
      printf 'could not resize shared memory segment\n' >&2
      exit "$FAKE_VACUUM_STATUS"
    fi
    printf 'VACUUM\n'
    ;;
  *DELETE*)
    if [ "${FAKE_DELETE_STATUS:-0}" -ne 0 ]; then
      printf 'delete failed\n' >&2
      exit "$FAKE_DELETE_STATUS"
    fi
    printf 'DELETE %s\n' "${FAKE_DELETE_ROWS:-1}"
    ;;
  *)
    printf 'shim: unsupported docker call: %s\n' "$*" >&2
    exit 99
    ;;
esac
EOF
chmod +x "$FAKE_DOCKER"

run() {
  DOCKER_BIN="$FAKE_DOCKER" BACKUP_DIR="$BACKUP_DIR" "$@" "$BACKUP_SCRIPT"
}

fail() {
  printf 'FAIL: %s\n' "$1" >&2
  exit 1
}

# 1. A dump without data blocks is rejected and no dump is kept.
FAKE_DATA_BLOCKS=0 run env CLEANUP=0 && fail "schema-only dump should be rejected"
[ -e "$BACKUP_DIR/$(date -u +%F).dump" ] && fail "rejected dump must not be published"
printf 'ok: structure gate rejected a data-less dump\n'

# 2. The first good run establishes the size baseline.
FAKE_DUMP_BYTES=1024 run env CLEANUP=0
[ "$(cat "$BACKUP_DIR/.previous-size")" = 1024 ] || fail "baseline not recorded"
printf 'ok: first run established the baseline\n'

# 3. A dump far outside the baseline re-baselines and fails once.
printf '999999\n' >"$BACKUP_DIR/.previous-size"
FAKE_DUMP_BYTES=1024 run env CLEANUP=0 && fail "size gate should reject an outlier"
[ "$(cat "$BACKUP_DIR/.previous-size")" = 1024 ] || fail "size gate must re-baseline"
printf 'ok: size gate rejected an outlier and re-baselined\n'

# 4. The next run passes on the new baseline and replaces the previous dump.
FAKE_DUMP_BYTES=1024 run env CLEANUP=0
printf 'ok: next run passed on the new baseline\n'

# 5. A failed dump gate leaves the previously published dump untouched.
FAKE_DUMP_BYTES=1024 FAKE_DATA_BLOCKS=0 run env CLEANUP=0 &&
  fail "structure gate should reject a data-less dump"
[ -e "$BACKUP_DIR/$(date -u +%F).dump" ] || fail "previous good dump was removed"
printf 'ok: a rejected dump keeps the previous published file\n'

# 6. A failed VACUUM aborts the script, keeps the newest dump, and skips retention.
touch "$BACKUP_DIR/2026-01-01.dump"
FAKE_DUMP_BYTES=1024 FAKE_VACUUM_STATUS=1 run env CLEANUP=1 &&
  fail "a failed vacuum must abort the script"
[ -e "$BACKUP_DIR/$(date -u +%F).dump" ] || fail "dump must survive a cleanup failure"
[ -e "$BACKUP_DIR/2026-01-01.dump" ] || fail "retention must not run after a failure"
printf 'ok: a failed cleanup kept the dump and skipped retention\n'

# 7. A successful full run removes every older dump.
FAKE_DUMP_BYTES=1024 run env CLEANUP=1
[ -e "$BACKUP_DIR/$(date -u +%F).dump" ] || fail "newest dump missing after cleanup"
[ -e "$BACKUP_DIR/2026-01-01.dump" ] && fail "retention kept an older dump"
printf 'ok: retention kept only the newest dump\n'

printf 'tokenhub-backup tests passed\n'
