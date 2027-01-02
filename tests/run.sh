#!/usr/bin/env bash
# Usage: [UBUNTU=24.04|26.04] run.sh provider|container|container-1|container-2|container-3|rootless|rootless-purge|rootless-stack|rootless-stack-hang. Runs the tests on a server in a container, over a real SSH connection. container-1 to container-3 are the parts of container, which CI runs at the same time. UBUNTU is for the rootless parts.
# shellcheck disable=SC2016
set -euo pipefail
part="${1:-}"
ubuntu="${UBUNTU:-26.04}"
case "${part}" in
  provider | container | container-[123] | rootless | rootless-purge | rootless-stack | rootless-stack-hang) ;;
  *) sed -n 2p "$0" >&2; exit 2 ;;
esac
cd "$(dirname "$0")/.."
name="terraform-provider-kilatera-test-${part}"
[[ "${part}" != rootless* ]] || name="${name}-${ubuntu}"
dir="$(mktemp -d)"
trap 'docker rm -fv "${name}" > /dev/null 2>&1 || true; docker image rm "${name}:local" > /dev/null 2>&1 || true; rm -rf "${dir}"' EXIT

on() { docker exec -i "${name}" sh -euc "$@"; }

image='postgres:17.12-alpine@sha256:84962f84a57fd2e6333de040999ad81cb6497e10bbf428579955fec06c5db325'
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
  docker run -d --name "${name}" --privileged --dns-search ci.invalid -p 127.0.0.1::22 "${name}:local" > /dev/null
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
if [[ "${part}" = rootless* ]]; then
  echo "== ${part}"
  test='TestAccDockerRootless(Refuses|Move)?'
  [ "${part}" != rootless-stack ] || test=TestAccDockerRootlessStack
  [ "${part}" != rootless-stack-hang ] || test=TestAccDockerRootlessStackHang
  [ "${part}" != rootless-purge ] || test='TestAccDockerRootlessPurge(KeepsDocker)?'
  docker image inspect "${image}" > /dev/null 2>&1 || docker pull -q "${image}" > /dev/null
  KILATERA_TEST_IMAGE_FROM="${image}" acceptance -run "^${test}\$"
  exit
fi

for _ in $(seq 30); do on 'docker info > /dev/null 2>&1' && break; sleep 1; done
# Kept on this computer, so only the first run downloads it.
load_image() {
  docker image inspect "$1" > /dev/null 2>&1 || docker pull -q "$1" > /dev/null
  docker save "$1" | on 'loaded="$(docker load -q)"; docker tag "${loaded##* }" "$0"' "${1%@*}"
}

if [ "${part}" = provider ]; then
  echo "== provider"
  load_image "${image}"
  acceptance -skip 'TestAcc(DockerRootless|Container)'
  exit
fi

echo "== ${part}"
tests="${TESTS:-Container}"
if [[ "${part}" = container-* ]]; then
  # The slowest test has a part of its own. The others are divided from the list, so a new test is always in one of them.
  slowest=TestAccContainerMadeAgain
  list="$(go test -list Container ./internal/owl | grep '^Test')"
  grep -qx "${slowest}" <<< "${list}"
  tests="^${slowest}\$"
  [ "${part}" = container-3 ] || tests="^($(grep -vx "${slowest}" <<< "${list}" | awk -v half="${part#container-}" 'NR % 2 == half % 2' | paste -sd '|' -))\$"
fi
image="${nginx}"
load_image "${image}"
acceptance -run "${tests}"
