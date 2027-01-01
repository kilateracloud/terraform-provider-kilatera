#!/usr/bin/env bash
# Usage: [UBUNTU=24.04|26.04] run.sh provider|container|postgres|rootless|rootless-purge|rootless-stack|rootless-stack-hang|rootless-postgres. Runs the tests on a server in a container, over a real SSH connection. UBUNTU is for the rootless parts.
# shellcheck disable=SC2016
set -euo pipefail
part="${1:-}"
ubuntu="${UBUNTU:-26.04}"
case "${part}" in
  provider | container | postgres | rootless | rootless-purge | rootless-stack | rootless-stack-hang | rootless-postgres) ;;
  *) sed -n 2p "$0" >&2; exit 2 ;;
esac
cd "$(dirname "$0")/.."
name="terraform-provider-kilatera-test-${part}"
[[ "${part}" != rootless* ]] || name="${name}-${ubuntu}"
dir="$(mktemp -d)"
trap 'docker rm -fv "${name}" > /dev/null 2>&1 || true; docker image rm "${name}:local" > /dev/null 2>&1 || true; rm -rf "${dir}"' EXIT

docker_host=
on() { docker exec -i -e DOCKER_HOST="${docker_host}" "${name}" sh -euc "$@"; }
check() {
  echo "check: $1"
  shift
  "$@" || { echo "FAILED" >&2; on 'docker ps -a; docker logs db-postgres 2>&1 | tail -20' >&2 || true; exit 1; }
}

image="$(grep -oE 'postgres:17[^"]+@sha256:[a-f0-9]+' modules/postgres/variables.tf)"
old='postgres:17.11-alpine@sha256:e5d2edd28b1f8d40a0a6c0c9cdc545b19b56a0d5d88f94bc11a97d970d4700d0'
rclone="$(grep -oE 'rclone/rclone:[^"]+@sha256:[a-f0-9]+' modules/postgres/variables.tf)"
nginx='nginx:1.30.8-alpine@sha256:8eb04fe3b385090e9aa02961f77398ad09b6bf33ab07f6669a5bb7acce22c0d3'

ssh-keygen -q -t ed25519 -N '' -f "${dir}/key"
if [[ "${part}" = rootless* ]]; then
  packages=true volumes=(-v /var/lib/docker -v /var/lib/containerd)
  [ "${part}" != rootless ] || packages=false
  # The folders of Docker must be absent before an apply, and gone after a purge.
  [ "${part}" != rootless-purge ] || { packages=false; volumes=(-v /var/lib); }
  docker build -q -t "${name}:local" --build-arg "ubuntu=${ubuntu}" --build-arg "packages=${packages}" - > /dev/null <<'D'
ARG ubuntu
FROM ubuntu:${ubuntu}
RUN apt-get update -q && apt-get install -y -q --no-install-recommends systemd systemd-sysv dbus kmod openssh-server sudo > /dev/null; \
  rm -f /usr/sbin/policy-rc.d; useradd -m ops; useradd -m -G sudo boss; useradd -m helper; mkdir -p -m 0700 /root/.ssh /home/ops/.ssh; chown ops /home/ops/.ssh; \
  echo 'ops ALL=(ALL) NOPASSWD: ALL' > /etc/sudoers.d/ops; echo 'helper ALL=(ALL) NOPASSWD: /bin/ls' > /etc/sudoers.d/helper
ARG packages
RUN ! "${packages}" || { set -e; apt-get install -y -q --no-install-recommends ca-certificates curl > /dev/null; \
  curl -fsSL --create-dirs -o /etc/apt/keyrings/docker.asc https://download.docker.com/linux/ubuntu/gpg; . /etc/os-release; \
  printf 'Types: deb\nURIs: https://download.docker.com/linux/ubuntu\nSuites: %s\nComponents: stable\nSigned-By: /etc/apt/keyrings/docker.asc\n' "${VERSION_CODENAME}" > /etc/apt/sources.list.d/docker.sources; \
  apt-get update -q; apt-get install -y -q --no-install-recommends docker-ce docker-ce-cli containerd.io docker-compose-plugin docker-ce-rootless-extras uidmap dbus-user-session slirp4netns iproute2 iptables > /dev/null; \
  systemctl disable docker.service docker.socket containerd.service; }
STOPSIGNAL SIGRTMIN+3
CMD ["/sbin/init"]
D
  docker run -d --name "${name}" --privileged --cgroupns=private --tmpfs /run --tmpfs /tmp "${volumes[@]}" -v /home -p 127.0.0.1::22 "${name}:local" > /dev/null
  for _ in $(seq 30); do on 'systemctl is-system-running 2> /dev/null | grep -qE "running|degraded"' && break; sleep 1; done
  # The kernel of the container host has nf_tables, but the container lacks the file that says so.
  on 'd="/lib/modules/$(uname -r)"; mkdir -p "$d"; echo kernel/net/netfilter/nf_tables.ko > "$d/modules.builtin"; touch "$d/modules.order"; depmod 2> /dev/null'
  on 'cat > /home/ops/.ssh/authorized_keys; cp /home/ops/.ssh/authorized_keys /root/.ssh/; chown ops /home/ops/.ssh/authorized_keys; systemctl start ssh.service' < "${dir}/key.pub"
else
  docker build -q -t "${name}:local" - > /dev/null <<'D'
FROM docker:29-dind
RUN apk add -q --no-cache openssh-server sudo && ssh-keygen -A && adduser -D ops && passwd -u ops > /dev/null 2>&1; \
  echo 'ops ALL=(ALL) NOPASSWD: ALL' > /etc/sudoers.d/ops; mkdir -p -m 0700 /root/.ssh /home/ops/.ssh; chown ops /home/ops/.ssh
D
  docker run -d --name "${name}" --privileged -p 127.0.0.1::22 "${name}:local" > /dev/null
  on 'cat > /root/.ssh/authorized_keys; cp /root/.ssh/authorized_keys /home/ops/.ssh/; chown ops /home/ops/.ssh/authorized_keys; /usr/sbin/sshd' < "${dir}/key.pub"
fi
port="$(docker port "${name}" 22 | head -1 | sed 's/.*://')"
cat > "${dir}/ssh_config" <<C
Host test-server test-sudo
  HostName 127.0.0.1
  Port ${port}
  User root
  IdentityFile ${dir}/key
  IdentitiesOnly yes
  StrictHostKeyChecking accept-new
  UserKnownHostsFile ${dir}/known_hosts
  LogLevel ERROR
C
sed -i.bak '1,/User root/s/^Host .*/Host test-server/' "${dir}/ssh_config"
sed 's/test-server/test-sudo/; s/User root/User ops/' "${dir}/ssh_config" > "${dir}/sudo"
cat "${dir}/sudo" >> "${dir}/ssh_config"
mkdir "${dir}/bin"
printf '#!/bin/sh\nexec %s -F %s "$@"\n' "$(command -v ssh)" "${dir}/ssh_config" > "${dir}/bin/ssh"
chmod +x "${dir}/bin/ssh"
export PATH="${dir}/bin:${PATH}"

acceptance() {
  TF_ACC=1 TF_ACC_TERRAFORM_PATH="$(command -v terraform)" KILATERA_TEST_CONTAINER="${name}" KILATERA_TEST_IMAGE="${image%@*}" go test ./... -count=1 -timeout 20m "$@"
}
if [[ "${part}" = rootless* && "${part}" != rootless-postgres ]]; then
  echo "== ${part}"
  test='TestAccDockerRootless(Refuses)?'
  [ "${part}" != rootless-stack ] || test=TestAccDockerRootlessStack
  [ "${part}" != rootless-stack-hang ] || test=TestAccDockerRootlessStackHang
  [ "${part}" != rootless-purge ] || test='TestAccDockerRootlessPurge(KeepsDocker)?'
  docker image inspect "${image}" > /dev/null 2>&1 || docker pull -q "${image}" > /dev/null
  KILATERA_TEST_IMAGE_FROM="${image}" acceptance -run "^${test}\$"
  exit
fi

# Kept on this computer, so only the first run downloads them.
load_images() {
  for i in "$@"; do
    docker image inspect "${i}" > /dev/null 2>&1 || docker pull -q "${i}" > /dev/null
    docker save "${i}" | on 'loaded="$(docker load -q)"; docker tag "${loaded##* }" "$0"' "${i%@*}"
  done
}
if [ "${part}" != rootless-postgres ]; then
  for _ in $(seq 30); do on 'docker info > /dev/null 2>&1' && break; sleep 1; done
fi
case "${part}" in
  container) load_images "${nginx}" ;;
  provider | postgres) load_images "${old}" "${image}" "${rclone}" ;;
esac

if [ "${part}" = provider ]; then
  echo "== provider"
  acceptance -skip 'TestAcc(DockerRootless|Container)'
  exit
fi

if [ "${part}" = container ]; then
  echo "== container"
  image="${nginx}"
  acceptance -run "${TESTS:-Container}"
  exit
fi

echo "== modules/postgres"
platform="$(go env GOOS)_$(go env GOARCH)"
go build -ldflags '-X main.version=0.2.0' -o "${dir}/mirror/registry.terraform.io/kilateracloud/kilatera/0.2.0/${platform}/terraform-provider-kilatera_v0.2.0" .
printf 'provider_installation {\n  filesystem_mirror {\n    path = "%s/mirror"\n  }\n}\n' "${dir}" > "${dir}/terraformrc"
export TF_CLI_CONFIG_FILE="${dir}/terraformrc" TF_DATA_DIR="${dir}/data" TF_IN_AUTOMATION=1
# A copy, because two parts at once would share the lock file.
mkdir "${dir}/tests"
cp -R modules "${dir}/"
cp -R tests/postgres "${dir}/tests/"
rm -f "${dir}/tests/postgres/.terraform.lock.hcl"
tf() { local c="$1"; shift; terraform -chdir="${dir}/tests/postgres" "$c" -no-color -input=false "$@"; }
tf init > "${dir}/out" 2>&1 || { cat "${dir}/out" >&2; exit 1; }

state=(-state="${dir}/terraform.tfstate")
apply() { tf apply -auto-approve "${state[@]}" "$@" > "${dir}/out" 2>&1; }
ok() { apply "$@" || { tail -40 "${dir}/out" >&2; echo "FAILED: the apply stopped" >&2; exit 1; }; cat "${dir}/out" >> "${dir}/all"; }
unchanged() { tf plan -detailed-exitcode "${state[@]}" "$@" > "${dir}/out" 2>&1 || { cat "${dir}/out" >&2; return 1; }; }
refuses() {
  echo "check: refuses $1"
  if tf plan "${state[@]}" "${@:3}" > "${dir}/out" 2>&1; then echo "FAILED: it was accepted" >&2; exit 1; fi
  tr -s ' \n│' ' ' < "${dir}/out" | grep -qF "$2" || { cat "${dir}/out" >&2; echo "FAILED: wrong reason" >&2; exit 1; }
}
# sql <database> <user> <statement>: over the network, as an application does.
sql() {
  on "docker run --rm --network db-postgres-${1//_/-} -e PGPASSWORD=\"\$(cat /mnt/postgres/secrets/databases/$1)\" ${image%@*} psql -h db-postgres -U $2 -d ${4:-$1} -tAc \"$3\"" 2>&1
}
sql_refused() { local out; if out="$(sql "$@")"; then echo "it was accepted" >&2; return 1; fi; grep -qE "$5" <<< "${out}" || { echo "${out}" >&2; return 1; }; }
# tls <options>: t when a connection of an application uses TLS. stdin is the certificate to trust.
tls() {
  on 'docker run --rm -i --network db-postgres-a-db -e PGPASSWORD="$(cat /mnt/postgres/secrets/databases/a_db)" -e CONN="host=db-postgres user=a_usdb dbname=a_db $1" "$0" sh -c "cat > /tmp/ca.crt; exec psql \"\$CONN\" -tAc \"select ssl from pg_stat_ssl where pid = pg_backend_pid()\""' "${image%@*}" "$1" 2>&1
}
served() { tls 'sslmode=verify-full sslrootcert=/tmp/ca.crt' < "$1"; }
not_served() { local out; if out="$(served "$1")"; then echo "it was accepted" >&2; return 1; fi; grep -q 'certificate verify failed' <<< "${out}" || { echo "${out}" >&2; return 1; }; }
label() { on 'docker inspect -f "{{index .Config.Labels \"certificate\"}}" db-postgres'; }
# Keeps lines of the key in a file, so that no process gets them as an argument.
remember_key() { on 'sed -n "8,12p" /mnt/postgres/secrets/tls/server.key' >> "${dir}/keys"; }

owner=70:70
if [ "${part}" = rootless-postgres ]; then
  export TF_VAR_rootless=true
  ok -target=kilatera_docker_rootless.apps
  docker_host="$(on 'echo "unix:///run/user/$(id -u apps)/docker.sock"')"
  owner="$(on 'echo "$(($(sed -n "s/^apps:\([0-9]*\):.*/\1/p" /etc/subuid) + 69)):$(($(sed -n "s/^apps:\([0-9]*\):.*/\1/p" /etc/subgid) + 69))"')"
  load_images "${old}" "${image}" "${rclone}"
fi

refuses "another major version" "17.x-alpine tag" -var "image=${image/17./18.}"
refuses "one owner for two databases" "Every database needs its own owner" -var 'databases={a_db={owner="x"},b_db={owner="x"}}'
refuses "to start without the offsite settings" "Put rclone.conf in /mnt/postgres/secrets"
check "nothing was made" on '! test -e /mnt/postgres'

# A crypt remote over a folder of the offsite container stands in for R2.
on 'mkdir -p /mnt/postgres/secrets; p="$(docker run --rm "$0" obscure testpassword)"; printf "[backup]\ntype = crypt\nremote = /tmp/remote\npassword = %s\n" "$p" > /mnt/postgres/secrets/rclone.conf; chown "$1" /mnt/postgres/secrets/rclone.conf; chmod 0400 /mnt/postgres/secrets/rclone.conf' "${rclone%@*}" "${owner}"

# The checkout of these tests has no Git history, so this takes TLS out of a copy of the module.
module="${dir}/modules/postgres"
mv "${module}" "${dir}/with-tls"
cp -R "${dir}/with-tls" "${module}"
sed '/^resource "kilatera_certificate"/,/^}/d' "${dir}/with-tls/main.tf" > "${module}/main.tf"
sed -E '/^ *(ssl[a-z_]*|PGSSLMODE) /d; /secrets\/tls/d; s/, certificate = kilatera_certificate\.this\.version//' "${dir}/with-tls/compose.tf" > "${module}/compose.tf"
check "the copy of the module before TLS has none" bash -c '! grep -E "kilatera_certificate|ssl|PGSSLMODE" "$1"/*.tf' _ "${module}"
ok -var "image=${old}"
check "before TLS, a connection is plain" test "$(tls sslmode=prefer < /dev/null)" = f
check "before TLS, an owner stores data" sql a_db a_usdb "create table before_tls as select generate_series(1, 100) n"
rm -rf "${module}"
mv "${dir}/with-tls" "${module}"

ok -var "image=${old}"
check "all three containers are healthy" on 'test "$(docker ps --filter health=healthy -q | wc -l)" = 3'
check "no port is published" on '! docker ps --format "{{.Ports}}" | grep -q -- "->"'
check "an owner makes tables" sql a_db a_usdb "create table t as select generate_series(1, 1000) n"
check "a database refuses another owner" sql_refused a_db a_usdb "select 1" b_db "permission denied for database"
check "the superuser is refused over the network" sql_refused a_db postgres "select 1" a_db "rejects connection"
check "the connection limit is set" on 'docker exec db-postgres psql -U postgres -tAc "select rolconnlimit from pg_roles where rolname = '"'b_usdb'"'" | grep -qx 7'
check "a second plan changes nothing" unchanged -var "image=${old}"
check "an update from the version without TLS keeps the data" test "$(sql a_db a_usdb 'select count(*) from before_tls')" = 100
check "sslmode=require works" test "$(tls sslmode=require < /dev/null)" = t
check "a plain connection still works" test "$(tls sslmode=disable < /dev/null)" = f
check "TLS 1.2 is the oldest" on 'docker exec db-postgres psql -U postgres -tAc "show ssl_min_protocol_version" | grep -qx TLSv1.2'
check "the backup container requires TLS" on '[ "$(docker exec db-postgres-backup printenv PGSSLMODE)" = require ]'
check "the key belongs to Postgres, mode 0400" test "$(on 'stat -c "%u:%g %a" /mnt/postgres/secrets/tls/server.key')" = "${owner} 400"
check "the certificate is mounted read only" on 'docker inspect -f "{{range .Mounts}}{{if eq .Destination \"/run/secrets/tls\"}}{{.RW}}{{end}}{{end}}" db-postgres | grep -qx false'
on 'cat /mnt/postgres/secrets/tls/server.crt' > "${dir}/first.crt"
remember_key
check "Postgres serves this certificate, for its name" test "$(served "${dir}/first.crt")" = t
first_label="$(label)"
check "the version of the certificate is in the state and the label" bash -c '[ -n "$1" ] && grep -qF "$1" "$2"' _ "${first_label}" "${dir}/terraform.tfstate"

tf plan "${state[@]}" > "${dir}/out"
check "the plan of a patch shows the image and touches only the stack" bash -c 'grep -q "17.11-alpine" "$1" && grep -q "17.12-alpine" "$1" && grep -q "0 to add, 1 to change, 0 to destroy" "$1"' _ "${dir}/out"
ok
check "a patch updates Postgres" on 'docker exec db-postgres psql -U postgres -tAc "show server_version" | grep -q "^17.12"'
check "and keeps the data" test "$(sql a_db a_usdb 'select count(*) from t')" = 1000

three=(-var 'databases={a_db={owner="a_usdb"},b_db={owner="b_usdb"},c_db={owner="c_usdb"}}')
ok "${three[@]}"
check "a new database needs one line" test "$(sql c_db c_usdb 'select 1')" = 1
check "the others keep their data" test "$(sql a_db a_usdb 'select count(*) from t')" = 1000

on 'rm /mnt/postgres/backups/a_db-*.dump; docker restart db-postgres-backup > /dev/null; for i in $(seq 60); do ls /mnt/postgres/backups/a_db-*.dump > /dev/null 2>&1 && break; sleep 1; done; docker restart db-postgres-offsite > /dev/null'
check "the copies are encrypted" on 'for i in $(seq 30); do docker exec db-postgres-offsite rclone lsf backup: 2>/dev/null | grep -q "^a_db" && break; sleep 1; done; docker exec db-postgres-offsite ls /tmp/remote | grep -q . && ! docker exec db-postgres-offsite ls /tmp/remote | grep -q dump'
on 'f="$(docker exec db-postgres-offsite rclone lsf backup: | grep "^a_db" | tail -1)"; docker exec db-postgres-offsite rclone cat "backup:$f" | docker exec -i db-postgres pg_restore -U postgres -d c_db --exit-on-error --single-transaction --no-owner --role=c_usdb'
check "a copy restores into another database" test "$(sql c_db c_usdb 'select count(*) from t')" = 1000

on 'rm /mnt/postgres/secrets/databases/b_db'
ok "${three[@]}"
check "a password made again works at once" test "$(sql b_db b_usdb 'select 1')" = 1
on 'head -c 32 /dev/urandom | od -An -v -tx1 | tr -d " \n" > /tmp/new; cat /tmp/new > /mnt/postgres/secrets/databases/a_db'
ok "${three[@]}"
check "a password changed by hand too" test "$(sql a_db a_usdb 'select 1')" = 1
before="$(on 'cat /mnt/postgres/secrets/databases/a_db')"
ok "${three[@]}" -var certificate_rotation=2
on 'cat /mnt/postgres/secrets/tls/server.crt' > "${dir}/second.crt"
remember_key
check "a rotation gives another certificate" bash -c '! cmp -s "$1" "$2"' _ "${dir}/first.crt" "${dir}/second.crt"
check "which works" test "$(tls sslmode=require < /dev/null)" = t -a "$(served "${dir}/second.crt")" = t
check "in place of the old one" not_served "${dir}/first.crt"
check "with another version in the label" test "$(label)" != "${first_label}"
check "and the same passwords" test "$(on 'cat /mnt/postgres/secrets/databases/a_db')" = "${before}"
export TF_VAR_certificate_rotation=2
ok "${three[@]}" -var rotation=2
check "a rotation makes another password, which works" test "$(sql a_db a_usdb 'select 1')" = 1 -a "$(on 'cat /mnt/postgres/secrets/databases/a_db')" != "${before}"
on 'docker stop db-postgres > /dev/null'
ok "${three[@]}" -var rotation=2
check "a stopped database comes back" test "$(sql a_db a_usdb 'select count(*) from t')" = 1000
check "and then nothing changes" unchanged "${three[@]}" -var rotation=2
check "no password is in the output or the state" bash -c 'for f in backup.password databases/a_db databases/c_db; do ! grep -qF "$(docker exec "$1" cat "/mnt/postgres/secrets/$f")" "$2" "$3" || exit 1; done' _ "${name}" "${dir}/all" "${dir}/terraform.tfstate"
check "no key is in the output or the state" bash -c '[ "$(wc -l < "$1")" -eq 10 ] && ! grep -qF -f "$1" "$2" "$3" && ! grep -q "PRIVATE KEY" "$2" "$3"' _ "${dir}/keys" "${dir}/all" "${dir}/terraform.tfstate"
check "it stops within 30 seconds, without being killed" on 'cd /mnt/postgres && timeout 30 docker compose stop 2> /dev/null && ! docker ps -a --format "{{.Status}}" | grep -q "(137)"'
tf destroy -auto-approve "${state[@]}" "${three[@]}" > "${dir}/out" 2>&1 || { cat "${dir}/out" >&2; exit 1; }
check "a destroy keeps the data and the dumps" on 'test -f /mnt/postgres/data/pgdata/PG_VERSION && ls /mnt/postgres/backups/a_db-*.dump > /dev/null && test -z "$(docker ps -aq 2> /dev/null)"'
echo "all checks passed"
