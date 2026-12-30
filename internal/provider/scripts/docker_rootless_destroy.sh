#!/bin/sh
# Arguments: user, true to delete the user, its data and what was installed for it.
set -eu
user=$1 purge=$2
marks=/var/lib/kilatera-docker-rootless

refuse() { echo "$1" >&2; exit 1; }
absent() { case $(dpkg-query -W -f '${db:Status-Status}' "$1" 2> /dev/null || true) in '' | not-installed | config-files) ;; *) return 1 ;; esac; }
others_need_docker() {
  for mark in "$marks"/user-*; do
    other=${mark##*/user-}
    [ "$other" = "$user" ] || ! id "$other" > /dev/null 2>&1 || return 0
  done
  getent passwd | while IFS=: read -r name _ _ _ _ dir _; do
    [ "$name" = "$user" ] || [ ! -e "$dir/.config/systemd/user/docker.service" ] || echo "$name"
  done | grep -q .
}
root_data() {
  find /var/lib/docker/containers /var/lib/docker/volumes -mindepth 1 -maxdepth 1 -type d 2> /dev/null || true
  pgrep -u 0 containerd-shim || true
}

[ "$(id -u)" = 0 ] || refuse "This needs root: log in as root, or set sudo = true in the provider."
uid=$(id -u "$user" 2> /dev/null) || exit 0
home=$(getent passwd "$user" | cut -d: -f6)
cd /

lock=/run/kilatera-docker-rootless.lock
(umask 077 && : >> "$lock")
exec 9> "$lock"
flock 9

# Everything that can be refused comes before the first change.
last=false packages=
if [ "$purge" = true ]; then
  [ "$(cat "$marks/user-$user" 2> /dev/null)" = "$uid:$home" ] || refuse "$user was on the server before, so purge_on_destroy cannot delete it. Set it to false, apply, and destroy again."
  others_need_docker || last=true
fi
if [ "$last" = true ] && [ -e "$marks/packages" ]; then
  while read -r package; do
    absent "$package" || packages="$packages $package"
  done < "$marks/packages"
fi
if [ -n "$packages" ]; then
  [ -z "$(root_data)" ] || refuse "The root daemon has containers or volumes, so Docker is not removed. Remove them first, or set purge_on_destroy to false and apply."
  # shellcheck disable=SC2086
  plan=$(apt-get -s -o APT::Get::AutomaticRemove=false purge $packages)
  for package in $(echo "$plan" | sed -n 's/^\(Purg\|Remv\) \([^ :]*\).*/\2/p'); do
    case " $packages " in *" $package "*) ;; *) refuse "Another package needs Docker, so Docker is not removed: $package. Remove it first, or set purge_on_destroy to false and apply." ;; esac
  done
fi

if [ -f "$home/.config/systemd/user/docker.service" ]; then
  systemctl start "user@$uid.service"
  runuser -u "$user" -- env HOME="$home" XDG_RUNTIME_DIR="/run/user/$uid" DBUS_SESSION_BUS_ADDRESS="unix:path=/run/user/$uid/bus" \
    dockerd-rootless-setuptool.sh uninstall --force > /dev/null 9>&-
fi
loginctl disable-linger "$user"
rm -f "/etc/systemd/system/user-$uid.slice.d/kilatera.conf"
rmdir "/etc/systemd/system/user-$uid.slice.d" 2> /dev/null || true
systemctl daemon-reload
[ "$purge" = true ] || exit 0

systemctl stop "user@$uid.service" "user-$uid.slice" 2> /dev/null || true

if [ -n "$packages" ]; then
  systemctl disable --now --quiet docker.socket docker.service containerd.service
  # shellcheck disable=SC2086
  DEBIAN_FRONTEND=noninteractive apt-get -q -y -o DPkg::Lock::Timeout=300 -o APT::Get::AutomaticRemove=false purge $packages > /dev/null 9>&-
  for dir in /var/lib/docker /var/lib/containerd; do
    [ ! -d "$dir" ] || find "$dir" -xdev -mindepth 1 -delete
    rmdir "$dir" 2> /dev/null || true
  done
fi
if [ "$last" = true ]; then
  [ ! -e "$marks/repository" ] || rm -f /etc/apt/sources.list.d/docker.sources /etc/apt/keyrings/docker.asc
  rm -f "$marks/packages" "$marks/repository" /etc/modules-load.d/docker-rootless.conf /etc/systemd/system/user@.service.d/delegate.conf
  rmdir /etc/systemd/system/user@.service.d 2> /dev/null || true
  systemctl daemon-reload
fi

# The user goes last, so that a destroy that stopped halfway can run again.
userdel --remove "$user"
rm -f "$marks/user-$user"
rmdir "$marks" 2> /dev/null || true
