#!/bin/sh
set -eu

if ! rclone config show "${REMOTE%%:*}" | grep -qx 'type = crypt'; then
  echo "Remote ${REMOTE%%:*} is not a crypt remote; dumps leave the host encrypted or not at all." >&2
  exit 1
fi

while :; do
  # copy, not sync: a dump that is gone from the host stays in the remote.
  if rclone copy /backups "$REMOTE" --include '/*.dump' --immutable --log-level NOTICE; then
    touch /tmp/copied
  else
    echo "Offsite copy failed, trying again in $((INTERVAL_SECONDS / 60)) minutes" >&2
  fi
  sleep "$INTERVAL_SECONDS"
done
