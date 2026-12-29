#!/bin/sh
set -eu

umask 077
cd /var/lib/postgresql/data || exit 1
PGPASSWORD=$(cat /run/secrets/backup.password)
export PGPASSWORD

while :; do
  while read -r database; do
    # A fresh dump is enough, so a restart or a failure of another database does not dump this one again.
    if find . -maxdepth 1 -name "$database-*.dump" -mmin "-$((INTERVAL_SECONDS / 60))" | grep -q .; then
      continue
    fi
    dump="$database-$(date -u +%Y%m%dT%H%M%SZ).dump"
    if pg_dump --format=custom --file=.partial "$database" && pg_restore --list .partial > /dev/null; then
      mv .partial "$dump"
      echo "Wrote $dump, $(stat -c %s "$dump") bytes"
      # Only after a good dump, so a broken backup never deletes the last good one.
      find . -maxdepth 1 -name "$database-*.dump" -mtime "+$KEEP_DAYS" -delete
    else
      rm -f .partial
      echo "Backup of $database failed, trying again in 5 minutes" >&2
    fi
  done <<LIST
$DATABASES
LIST
  # Dumps of a database that left the list expire too.
  for dump in *.dump; do
    echo "$DATABASES" | grep -qx "${dump%%-*}" || find . -maxdepth 1 -name "$dump" -mtime "+$KEEP_DAYS" -delete
  done
  sleep 300
done
