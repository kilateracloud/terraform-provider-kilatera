#!/bin/sh
# Arguments: user, memory limit, swap limit, true to stop the root daemon, true if a destroy deletes the user.
set -eu
user=$1 memory=$2 swap=$3 disable_rootful=$4 purge=$5
root_socket=unix:///var/run/docker.sock
unfinished_install=/var/lib/kilatera-docker-rootless.installing
# Exists when this script found the server without Docker, so that a purge deletes nothing else.
mark=/var/lib/kilatera-docker-rootless
comment=kilatera-docker-rootless
docker_packages="docker-ce docker-ce-cli containerd.io docker-compose-plugin docker-ce-rootless-extras"

refuse() { echo "$1" >&2; exit 1; }
status() { dpkg-query -W -f '${db:Status-Status}' "$1" 2> /dev/null || true; }
has() { [ "$(status "$1")" = installed ]; }
absent() { case $(status "$1") in '' | not-installed | config-files) ;; *) return 1 ;; esac; }
apt() { DEBIAN_FRONTEND=noninteractive apt-get -q -y -o DPkg::Lock::Timeout=300 "$@" > /dev/null; }
# put <file>: writes a system file only when it differs.
put() {
  text=$(cat)
  [ "$(cat "$1" 2> /dev/null)" = "$text" ] || { mkdir -p "$(dirname "$1")"; printf '%s\n' "$text" > "$1"; chmod 0644 "$1"; }
}
root_docker() { systemctl is-active -q docker.service docker.socket; }
root_containers() {
  ! root_docker || timeout 60 docker -H "$root_socket" ps -aq || refuse "The root daemon does not answer. See: journalctl -u docker.service"
}
refuse_used() {
  containers=$(root_containers)
  [ -z "$containers" ] || refuse "The root daemon still has containers, so it is not stopped. Remove them, or leave disable_rootful out."
}
stop_root_docker() {
  systemctl disable --now --quiet docker.socket docker.service
  pgrep -u 0 containerd-shim > /dev/null || systemctl disable --now --quiet containerd.service
  rm -f /var/run/docker.sock
}
without_docker() {
  for package in $docker_packages; do absent "$package" || return 1; done
  for file in /var/lib/docker /var/lib/containerd /etc/docker/daemon.json /etc/apt/sources.list.d/docker.sources /etc/apt/keyrings/docker.asc \
    /etc/systemd/system/user@.service.d/delegate.conf /etc/modules-load.d/docker-rootless.conf; do
    [ ! -e "$file" ] && [ ! -L "$file" ] || return 1
  done
}
undo_first_install() {
  ! absent docker-ce || rm -f "$unfinished_install" /etc/apt/sources.list.d/docker.sources /etc/apt/keyrings/docker.asc "$mark"
}

# Everything that can be refused comes before the first change.
[ "$(id -u)" = 0 ] || refuse "This needs root: log in as root, or set sudo = true in the provider."
# shellcheck source=/dev/null
. /etc/os-release
[ "$ID" = ubuntu ] || refuse "Only Ubuntu is supported, and this server runs $ID."
[ -d /run/systemd/system ] || refuse "The server does not run systemd."
for package in docker.io podman-docker containerd runc; do
  ! has "$package" || refuse "The package $package is in the way of docker-ce. Remove it first."
done
if absent docker-ce; then
  if command -v dockerd > /dev/null || root_docker || [ -S /var/run/docker.sock ]; then
    refuse "This server has a Docker that is not from the package docker-ce. Remove it first."
  fi
fi
if id "$user" > /dev/null 2>&1; then
  [ "$(id -u "$user")" -ge 1000 ] || refuse "$user is a system account."
  for file in /etc/subuid /etc/subgid; do
    grep -q "^$user:" "$file" || refuse "$user has no range in $file, which rootless Docker needs."
  done
  for group in $(id -nG "$user"); do
    case $group in root | sudo | admin | docker | lxd | incus-admin | libvirt | disk) refuse "$user must not have root rights, and it is in the group $group." ;; esac
  done
  if command -v sudo > /dev/null && LC_ALL=C sudo -n -l -U "$user" | grep -q 'may run the following'; then
    refuse "$user must not have root rights, and sudo gives it some."
  fi
  if [ "$purge" = true ] && [ "$(getent passwd "$user" | cut -d: -f5)" != "$comment" ]; then
    refuse "$user has no mark of this resource, so purge_on_destroy cannot delete it. Leave purge_on_destroy out, or use another user."
  fi
else
  home=$(useradd -D | sed -n 's/^HOME=//p')/$user
  if [ -e "$home" ] || [ -L "$home" ]; then
    [ "$purge" = false ] || refuse "$home exists without the user $user, so purge_on_destroy cannot own it. Remove that folder, leave purge_on_destroy out, or use another user."
    comment=
  fi
fi
[ "$disable_rootful" = false ] || refuse_used

# Two of these at once would both run apt.
lock=/run/kilatera-docker-rootless.lock
(umask 077 && : >> "$lock")
exec 9> "$lock"
flock 9
if [ ! -e "$mark" ] && without_docker; then
  : > "$mark"
  trap undo_first_install EXIT
fi

missing=
for package in $docker_packages uidmap dbus-user-session slirp4netns iproute2 iptables; do
  has "$package" || missing="$missing $package"
done
if [ -n "$missing" ]; then
  apt update
  if ! apt-cache policy docker-ce | grep -q 'Candidate: [0-9]'; then
    apt install --no-install-recommends ca-certificates curl
    mkdir -p /etc/apt/keyrings
    curl -fsSL --proto '=https' --retry 3 https://download.docker.com/linux/ubuntu/gpg -o /etc/apt/keyrings/docker.asc
    chmod 0644 /etc/apt/keyrings/docker.asc
    put /etc/apt/sources.list.d/docker.sources << S
Types: deb
URIs: https://download.docker.com/linux/ubuntu
Suites: ${UBUNTU_CODENAME:-$VERSION_CODENAME}
Components: stable
Architectures: $(dpkg --print-architecture)
Signed-By: /etc/apt/keyrings/docker.asc
S
    apt update
  fi
  has docker-ce || : > "$unfinished_install"
  # shellcheck disable=SC2086
  apt install --no-install-recommends --no-upgrade --no-remove $missing || {
    ! absent docker-ce || rm -f "$unfinished_install"
    exit 1
  }
fi
trap - EXIT
# Nobody asked for the root daemon that the package starts, so it goes off unless it is already in use.
if [ -e "$unfinished_install" ]; then
  containers=$(root_containers)
  [ -n "$containers" ] || stop_root_docker
  rm "$unfinished_install"
fi

# The root daemon loads this module; a rootless one is not allowed to.
echo nf_tables | put /etc/modules-load.d/docker-rootless.conf
modprobe nf_tables

if ! id "$user" > /dev/null 2>&1; then
  useradd --create-home --shell /usr/sbin/nologin --comment "$comment" "$user"
fi
uid=$(id -u "$user")
home=$(getent passwd "$user" | cut -d: -f6)

# Without this, the CPU limit of a container is ignored.
put /etc/systemd/system/user@.service.d/delegate.conf << 'S'
[Service]
Delegate=cpu cpuset io memory pids
S
put "/etc/systemd/system/user-$uid.slice.d/kilatera.conf" << S
[Slice]
MemoryMax=$memory
MemorySwapMax=$swap
S
systemctl daemon-reload
loginctl enable-linger "$user"
# Failed once on systemd 249, probably because an earlier stop was not done.
tries=1
until systemctl start "user@$uid.service"; do
  if [ "$tries" -ge 3 ]; then
    journalctl --no-pager -n 20 -u "user@$uid.service" >&2 || true
    refuse "user@$uid.service does not start."
  fi
  tries=$((tries + 1))
  sleep 2
done

as_user() {
  (cd / && runuser -u "$user" -- env -i HOME="$home" XDG_RUNTIME_DIR="/run/user/$uid" DBUS_SESSION_BUS_ADDRESS="unix:path=/run/user/$uid/bus" PATH=/usr/sbin:/usr/bin:/sbin:/bin "$@") 9>&-
}
# shellcheck disable=SC2016
as_user sh -euc 'mkdir -p "$HOME/.config/docker"
f=$HOME/.config/docker/daemon.json
[ -e "$f" ] || echo "{\"log-driver\": \"json-file\", \"log-opts\": {\"max-size\": \"10m\", \"max-file\": \"3\"}}" > "$f"'
[ -f "$home/.config/systemd/user/docker.service" ] || as_user dockerd-rootless-setuptool.sh install --force > /dev/null
answers() { timeout -k 5 "$1" runuser -u "$user" -- env -i HOME="$home" PATH=/usr/bin:/bin docker -H "unix:///run/user/$uid/docker.sock" info > /dev/null 2>&1 9>&-; }
if as_user systemctl --user is-active -q docker.service && ! answers 20 && ! answers 20 && ! answers 20; then
  as_user systemctl --user restart docker.service
fi
as_user systemctl --user enable --now --quiet docker.service

deadline=$(($(date +%s) + 300))
until answers 20; do
  if [ "$(date +%s)" -ge "$deadline" ]; then
    journalctl --no-pager -n 20 "_SYSTEMD_USER_UNIT=docker.service" "_UID=$uid" >&2
    refuse "The rootless daemon does not answer."
  fi
  sleep 1
done

if [ "$disable_rootful" = true ]; then
  refuse_used
  stop_root_docker
fi
