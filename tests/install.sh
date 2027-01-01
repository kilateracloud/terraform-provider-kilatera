#!/usr/bin/env bash
# Usage: install.sh. Installs the packages in dist/ with terraform init, without dev_overrides.
set -euo pipefail
cd "$(dirname "$0")/.."

# Terraform reads the version in a package name in lowercase.
version="$(sed -E 's/.*"version":"([^"]+)".*/\1/' dist/metadata.json | tr '[:upper:]' '[:lower:]')"
work="$(mktemp -d)"
trap 'rm -rf "${work}"' EXIT
packages="${work}/registry.terraform.io/kilateracloud/kilatera"
mkdir -p "${packages}"
cp dist/terraform-provider-kilatera_linux_*.zip "${packages}/"

cat > "${work}/terraformrc" <<EOF
provider_installation {
  filesystem_mirror {
    path = "${work}"
  }
}
EOF
cat > "${work}/main.tf" <<EOF
terraform {
  required_providers {
    kilatera = {
      source  = "kilateracloud/kilatera"
      version = "${version}"
    }
  }
}
EOF

export TF_CLI_CONFIG_FILE="${work}/terraformrc"
terraform -chdir="${work}" init
schema="$(terraform -chdir="${work}" providers schema -json)"
grep -q '"kilatera_linux_docker_rootless"' <<< "${schema}"
echo "Terraform installed and started version ${version}"
