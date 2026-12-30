#!/bin/sh
set -eu

# Runs on every start: a new entry in DATABASES or a changed password file takes effect here.
if [ ! -d "$PGDATA" ]; then
  # Made aside and renamed when complete, so an interrupted initdb starts over.
  rm -rf "$PGDATA.new"
  # The builtin locale keeps the sort order when an image update brings another C library.
  initdb --pgdata="$PGDATA.new" --username=postgres --auth-local=peer --auth-host=scram-sha-256 --data-checksums \
    --encoding=UTF8 --locale=C --locale-provider=builtin --builtin-locale=C.UTF-8
  mv "$PGDATA.new" "$PGDATA"
fi
# The first match counts: the superuser stays off the network, even if it gets a password.
# host takes connections with and without TLS, so that applications from before TLS still work.
cat > "$PGDATA/pg_hba.conf" <<HBA
local all all peer
host all postgres all reject
host all all all scram-sha-256
HBA

# provision <database> <role> <password file> <connection limit> <sql file>
provision() {
  # Without the option, a failed ALTER ROLE writes the password to the log.
  cat /scripts/role.sql "$5" | PASSWORD_FILE="$3" PGOPTIONS='-c log_min_error_statement=panic' psql --quiet --no-psqlrc --username=postgres --dbname=postgres \
    --set=ON_ERROR_STOP=1 --set=database="$1" --set=role="$2" --set=connection_limit="$4" \
    --set=backup_user="$BACKUP_USER"
}

usable() { [ -r "$1" ] && [ -s "$1" ]; }

if ! usable /run/secrets/backup.password; then
  echo "backup.password is missing, empty or not readable by uid 70." >&2
  exit 1
fi

pg_ctl start --wait --timeout=600 --silent --options="-c listen_addresses=''"
provision postgres "$BACKUP_USER" /run/secrets/backup.password 3 /scripts/backup.sql
echo "$DATABASES" | while read -r database owner connection_limit; do
  if ! usable "/run/secrets/databases/$database"; then
    echo "Skipped $database: its password file is missing, empty or not readable by uid 70." >&2
    continue
  fi
  provision "$database" "$owner" "/run/secrets/databases/$database" "$connection_limit" /scripts/database.sql
done
pg_ctl stop --wait --timeout=600 --silent --mode=fast

exec "$@"
