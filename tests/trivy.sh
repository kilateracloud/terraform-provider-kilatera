#!/usr/bin/env bash
# Usage: trivy.sh. Looks for known security holes that have a fix, in the default images of the Postgres module. Needs Docker.
set -euo pipefail
cd "$(dirname "$0")/.."
trivy="aquasec/trivy:0.76.2@sha256:8f6bb947dbc528902e11f2f5be52f7b519f6a39d5d148f41166f2040499768fb"
cache="${TRIVY_CACHE:-${HOME}/.cache/trivy}"
images="$(grep -oE '(postgres|rclone/rclone):[^"]+@sha256:[a-f0-9]{64}' modules/postgres/variables.tf || true)"
[ "$(wc -l <<< "${images}")" -eq 2 ] || { echo "variables.tf must name two images with a digest" >&2; exit 1; }

mkdir -p "${cache}"
status=0
for image in ${images}; do
  # gosu only drops the root rights at the start and opens no connection, so the holes in its Go library do not count.
  docker run --rm -v "${cache}:/root/.cache/trivy" -v "${PWD}/.trivyignore:/.trivyignore:ro" "${trivy}" image --scanners vuln \
    --severity CRITICAL,HIGH --ignore-unfixed --ignorefile /.trivyignore --skip-files usr/local/bin/gosu \
    --exit-code 1 --no-progress --skip-version-check "${image}" || status=1
done
exit "${status}"
