#!/bin/sh
# Arguments: user, true to delete the user, its data and what was installed for it.
set -eu
user=$1 purge=$2
mark=/var/lib/kilatera-docker-rootless
comment=kilatera-docker-rootless
docker_packages="docker-ce docker-ce-cli containerd.io docker-compose-plugin docker-ce-rootless-extras"

refuse() { echo "$1" >&2; exit 1; }
refuse_purge() { refuse "$1, or set purge_on_destroy to false and apply."; }
absent() { case $(dpkg-query -W -f '${db:Status-Status}' "$1" 2> /dev/null || true) in '' | not-installed | config-files) ;; *) return 1 ;; esac; }
others_need_docker() {
  getent passwd | while IFS=: read -r name _ _ _ other dir _; do
    [ "$name" = "$user" ] || { [ "$other" != "$comment" ] && [ ! -e "$dir/.config/systemd/user/docker.service" ]; } || echo "$name"
  done | grep -q .
}
refuse_unsafe_home() {
  [ ! -L "$home" ] || refuse_purge "$home is a link, so it is not deleted. Replace the link with the folder"
  [ -e "$home" ] || return 0
  [ "$(stat -c %u "$home" 2> /dev/null)" = "$uid" ] || refuse_purge "$home does not belong to $user, so it is not deleted. Give the folder back to $user"
  real=$(readlink -f "$home")
  mounted=$(awk -v home="$real" '$5 == home || index($5, home "/") == 1 { print $5; exit }' /proc/self/mountinfo)
  [ -z "$mounted" ] || refuse_purge "$mounted is a mount in the home of $user, so the home is not deleted. Unmount it"
}
refuse_root_data() {
  data=$({ find /var/lib/docker/containers /var/lib/docker/volumes /var/lib/docker/*.*/containers /var/lib/docker/*.*/volumes -mindepth 1 -maxdepth 1 -type d 2> /dev/null; pgrep -u 0 containerd-shim; } || true)
  [ -z "$data" ] || refuse_purge "The root daemon has containers or volumes, so Docker is not removed. Remove them first"
}
refuse_mounts_in_data() {
  for dir in /var/lib/docker /var/lib/containerd; do
    real=$(readlink -f "$dir")
    mounted=$(awk -v dir="$real" 'index($5, dir "/") == 1 { print $5; exit }' /proc/self/mountinfo)
    [ -z "$mounted" ] || refuse_purge "$mounted is a mount in $dir, so Docker is not removed. Unmount it"
  done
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
remove_docker=false packages=
if [ "$purge" = true ]; then
  [ "$(getent passwd "$user" | cut -d: -f5)" = "$comment" ] || refuse "$user has no mark of this resource, so purge_on_destroy cannot delete it. Set it to false, apply, and destroy again."
  refuse_unsafe_home
  [ ! -e "$mark" ] || others_need_docker || remove_docker=true
fi
if [ "$remove_docker" = true ]; then
  for package in docker.io containerd; do
    absent "$package" || refuse_purge "The package $package of Ubuntu is installed, so Docker is not removed. Remove $package"
  done
  for unit in docker.service containerd.service; do
    case $(systemctl is-enabled "$unit" 2> /dev/null || true) in
      enabled*) refuse_purge "$unit is enabled, so somebody may use it and Docker is not removed. Run systemctl disable $unit" ;;
    esac
  done
  for file in /etc/docker/daemon.json /var/lib/nerdctl; do
    [ ! -e "$file" ] && [ ! -L "$file" ] || refuse_purge "$file exists, so somebody may use Docker and it is not removed. Remove $file"
  done
  refuse_root_data
  refuse_mounts_in_data
  held=$(apt-mark showhold)
  for package in $held; do
    case " $docker_packages " in *" ${package%%:*} "*) refuse_purge "$package is on hold, so Docker is not removed. Run apt-mark unhold $package" ;; esac
  done
  for package in $docker_packages; do absent "$package" || packages="$packages $package"; done
  if [ -n "$packages" ]; then
    # shellcheck disable=SC2086
    plan=$(apt-get -s -o APT::Get::AutomaticRemove=false purge $packages)
    for package in $(echo "$plan" | sed -n 's/^\(Purg\|Remv\|Inst\) \([^ :]*\).*/\2/p'); do
      case " $packages " in *" $package "*) ;; *) refuse_purge "Another package needs Docker, so Docker is not removed: apt would remove or install $package. Remove what needs Docker first" ;; esac
    done
  fi
fi

if [ -f "$home/.config/systemd/user/docker.service" ] && { [ "$purge" = false ] || command -v dockerd-rootless-setuptool.sh > /dev/null; }; then
  systemctl start "user@$uid.service"
  runuser -u "$user" -- env -i HOME="$home" XDG_RUNTIME_DIR="/run/user/$uid" DBUS_SESSION_BUS_ADDRESS="unix:path=/run/user/$uid/bus" PATH=/usr/sbin:/usr/bin:/sbin:/bin \
    dockerd-rootless-setuptool.sh uninstall --force > /dev/null 9>&-
fi
loginctl disable-linger "$user"
rm -f "/etc/systemd/system/user-$uid.slice.d/kilatera.conf"
rmdir "/etc/systemd/system/user-$uid.slice.d" 2> /dev/null || true
systemctl daemon-reload
[ "$purge" = true ] || exit 0

systemctl stop "user@$uid.service" "user-$uid.slice" 2> /dev/null || true

if [ "$remove_docker" = true ]; then
  refuse_root_data
  for unit in docker.socket docker.service containerd.service; do
    ! systemctl cat "$unit" > /dev/null 2>&1 || systemctl disable --now --quiet "$unit"
  done
  rm -f /var/run/docker.sock
  # shellcheck disable=SC2086
  [ -z "$packages" ] || DEBIAN_FRONTEND=noninteractive apt-get -q -y -o DPkg::Lock::Timeout=300 -o APT::Get::AutomaticRemove=false purge $packages > /dev/null 9>&-
  refuse_mounts_in_data
  for dir in /var/lib/docker /var/lib/containerd; do
    [ ! -d "$dir" ] || find "$dir" -xdev -mindepth 1 -delete
    rmdir "$dir" 2> /dev/null || true
  done
  rm -f /etc/apt/sources.list.d/docker.sources /etc/apt/keyrings/docker.asc /etc/modules-load.d/docker-rootless.conf /etc/systemd/system/user@.service.d/delegate.conf
  rmdir /etc/systemd/system/user@.service.d 2> /dev/null || true
  systemctl daemon-reload
  rm -f "$mark"
fi

# The user goes last, so that a destroy that stopped halfway can run again.
refuse_unsafe_home
if [ -e "$home" ]; then userdel --remove "$user"; else userdel "$user"; fi
