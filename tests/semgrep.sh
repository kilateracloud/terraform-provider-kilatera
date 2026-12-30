#!/usr/bin/env bash
# Usage: semgrep.sh. Looks for insecure code in Go, Terraform and the workflows, with rules of a fixed commit. Needs Docker.
set -euo pipefail
cd "$(dirname "$0")/.."
image="semgrep/semgrep:1.190.0@sha256:7addb2e70ff1a67e571b3b5ace219c6148b3cb0ba533008a6e1cf5d6ef164402"
rules_commit="bcee624f7732fd29d7fea9a3256a4aa9d3a9bbe3"

work="$(mktemp -d)"
trap 'rm -rf "${work}"' EXIT
rules="${work}/rules"
mkdir "${work}/src"
git ls-files -z --cached --others --exclude-standard | tar --null -T - -cf - | tar -xf - -C "${work}/src"
if grep -rni nosem "${work}/src" --include='*.go' --include='*.tf' --include='*.yml' --include='*.yaml' |
  awk '!/nosemgrep: [a-z0-9.-]+ -- ./ || tolower($0) ~ /nosem.*nosem/ { print; bad = 1 } END { exit !bad }'; then
  echo "Write it as: nosemgrep: <rule> -- <reason>" >&2
  exit 1
fi
# Without a file of its own, Semgrep skips folders such as build/ and test/, which Go does compile.
touch "${work}/src/.semgrepignore"
git init -q "${rules}"
git -C "${rules}" fetch -q --depth 1 https://github.com/semgrep/semgrep-rules "${rules_commit}"
git -C "${rules}" checkout -q FETCH_HEAD

docker run --rm --network none -v "${work}/src:/src:ro" -v "${rules}:/rules:ro" -w /src "${image}" \
  semgrep scan --metrics=off --disable-version-check --error \
  --config /rules/go --config /rules/terraform/lang --config /rules/yaml/github-actions --config /rules/generic/unicode
