#!/bin/sh
# Usage: container.sh <action> <name> [values]. Actions: read, recover, prepare, replace, reload, claim, remove.
#
# One apply has up to four containers: <name>, and while it works <name>.kilatera-new, .kilatera-old and .kilatera-check.
# $state/saved holds the old files until the new ones are proven. While it exists, the old container and files are right.
# Without it, the container with the real name is right, and .kilatera-old is waste.
set -eu
action=$1 name=$2
shift 2
new=$name.kilatera-new old=$name.kilatera-old trial=$name.kilatera-check
state=/var/lib/kilatera/containers/${name:?}
line_end='
'

refuse() { echo "$1" >&2; exit 1; }
# Without the lock (number 9), so a docker that hangs does not keep it when this script is gone.
d() { timeout -k 5 120 docker "$@" 9>&-; }
quiet() { d "$@" > /dev/null; }
look() { names=$(d ps --all --format '{{.Names}}'); }
has() { printf '%s\n' "$names" | grep -qxF -- "$1"; }

lock() {
  # A connection that drops must not stop the work in the middle.
  trap '' HUP INT TERM PIPE
  exec 9> "/run/kilatera-container-$name.lock"
  tries=0
  until flock -n 9; do
    tries=$((tries + 1))
    [ "$tries" -le 60 ] || refuse "Another apply still works on the container $name. Try again in a few minutes."
    sleep 1
  done
}

# each_file <function> <folder>: calls the function with the name of each entry that is not a folder.
each_file() {
  for path in "$2"/* "$2"/.[!.]* "$2"/..?*; do
    [ -e "$path" ] || [ -h "$path" ] || continue
    if [ -d "$path" ] && [ ! -h "$path" ]; then continue; fi
    "$1" "${path##*/}"
  done
}

# Only root can write in the folder and those above it, so nobody can put a link in its place.
safe_folder() (
  there=$1
  while [ ! -d "$there" ]; do
    if [ -e "$there" ] || [ -h "$there" ]; then return 1; fi
    there=$(dirname "$there")
  done
  cd "$there"
  [ "$(pwd -P)" = "$there" ] || return 1
  while [ -z "$(find "$there" -maxdepth 0 \( ! -user 0 -o -perm /022 \))" ]; do
    [ "$there" != / ] || return 0
    there=$(dirname "$there")
  done
  return 1
)
require_safe() {
  safe_folder "$1" || refuse "$1 and the folders above it must belong to root, without write access for others or a symbolic link in the path."
}

encoded() { base64 | tr -d '\n'; }

show() {
  known=
  case $1 in *"$line_end"*) ;; *) ! printf '%s\n' "$wanted" | grep -qxF -- "file $i $1" || known=1 ;; esac
  if [ -h "$dir/$1" ]; then kind='link'
  elif [ -n "$known" ] && [ -f "$dir/$1" ]; then kind=text
  else kind=unknown; fi
  printf '%s %s %s ' "$kind" "$i" "$(printf %s "$1" | encoded)"
  [ "$kind" != text ] || encoded < "$dir/$1"
  echo
}

# stdin: "folder <number> <path>" and "file <number> <name>" for each file whose text may be read.
read_server() {
  wanted=$(cat)
  look
  from=$name
  if ! has "$name"; then
    has "$old" || exit 44
    from=$old
  fi
  printf 'container %s\n' "$(d container inspect "$from" | encoded)"
  image=$(d container inspect --format '{{.Image}}' "$from")
  if d image inspect "$image" > /dev/null 2>&1; then printf 'image %s\n' "$(d image inspect "$image" | encoded)"; fi
  if has "$new" || has "$old" || [ -d "$state/saved" ]; then echo unfinished; fi
  [ ! -e "$state/unclaimed" ] || echo unclaimed
  while read -r kind i dir; do
    if [ "$kind" = folder ] && [ -d "$dir" ] && safe_folder "$dir"; then each_file show "$dir"; fi
  done <<L
$wanted
L
}

put() {
  rm -f "${2:?}/.kilatera-new"
  cp -RpP "$1" "$2/.kilatera-new"
  mv -fT "$2/.kilatera-new" "$2/$3"
}

keep_old() {
  if [ -e "$dir/$1" ] || [ -h "$dir/$1" ]; then cp -RpP "$dir/$1" "$state/saved.part/$i/$1"; fi
}
save_files() {
  rm -rf "${state:?}/saved.part"
  mkdir "$state/saved.part"
  cp "$state/folders" "$state/saved.part/folders"
  while read -r i dir; do
    mkdir "$state/saved.part/$i"
    if [ ! -d "$dir" ]; then
      : > "$state/saved.part/$i.made"
      continue
    fi
    each_file keep_old "$state/staged/$i"
    each_file keep_old "$state/removed/$i"
  done < "$state/folders"
  mv "$state/saved.part" "$state/saved"
}

make_folders() {
  while read -r i dir; do mkdir -p "$dir"; done < "$state/folders"
}
put_new() { put "$state/staged/$i/$1" "$dir" "$1"; }
remove_old() { rm -f "${dir:?}/${1:?}"; }
write_files() {
  while read -r i dir; do
    each_file put_new "$state/staged/$i"
    each_file remove_old "$state/removed/$i"
  done < "$state/folders"
}

forget_staged() {
  rm -rf "${state:?}/staged" "${state:?}/removed" "${state:?}/shown" "${state:?}/folders" "${state:?}/token"
  rmdir "$state" 2> /dev/null || true
}
settle_files() {
  rm -rf "${state:?}/settled"
  [ ! -d "$state/saved" ] || mv "$state/saved" "$state/settled"
  rm -rf "${state:?}/settled"
  forget_staged
}

remove_added() { [ -e "$state/saved/$i/$1" ] || [ -h "$state/saved/$i/$1" ] || rm -f "${dir:?}/${1:?}"; }
put_back() { put "$state/saved/$i/$1" "$dir" "$1"; }
saved_folders_are_safe() {
  while read -r i dir; do safe_folder "$dir" || return 1; done < "$state/saved/folders"
}
restore_files() {
  while read -r i dir; do
    if [ ! -d "$dir" ]; then
      [ ! -e "$state/saved/$i.made" ] || continue
      mkdir -p "$dir"
    fi
    each_file remove_added "$state/staged/$i"
    each_file put_back "$state/saved/$i"
    rm -f "${dir:?}/.kilatera-new"
    [ ! -e "$state/saved/$i.made" ] || rmdir "$dir" 2> /dev/null || true
  done < "$state/saved/folders"
  settle_files
}

# undo [reload command]: brings back the container and files that are right.
undo() {
  look
  moved='' restored='' blocked=''
  if has "$new"; then
    quiet rm --force "$new"
    moved=1
  fi
  if has "$old"; then
    if has "$name" && [ ! -d "$state/saved" ]; then
      quiet stop "$old"
      quiet rm "$old"
    else
      ! has "$name" || quiet rm --force "$name"
      quiet rename "$old" "$name"
      moved=1
    fi
    look
  fi
  if [ ! -d "$state/saved" ]; then
    forget_staged
  elif saved_folders_are_safe; then
    restore_files
    restored=1
  else
    echo "A folder of the config, or one above it, does not belong to root any more, or is a symbolic link. The old files stay in $state/saved."
    blocked=1
  fi
  if ! has "$name"; then
    [ -z "$blocked" ]
    return
  fi
  if [ -n "$moved" ]; then
    quiet start "$name"
  elif [ -n "$restored" ] && [ $# != 0 ]; then
    d exec "$name" "$@" || echo "The reload of the old files failed."
  fi
  [ -z "$blocked" ]
}

# attempt <function> [values]: nothing goes to the connection before the end, because it can be gone.
attempt() {
  set +e
  log=$(set -e; "$@" 2>&1 < /dev/null)
  code=$?
  set -e
}
# back_on_failure [reload command]
back_on_failure() {
  [ "$code" != 0 ] || return 0
  failure=$log
  attempt undo "$@"
  if [ "$code" = 0 ]; then
    refuse "$failure${line_end}What was there before is back."
  fi
  refuse "$failure${line_end}Could not put back what was there before, and the next apply tries again: $log"
}

find_unknown() {
  if [ -e "$state/staged/$i/$1" ]; then return; fi
  if [ "$1" = .kilatera-new ] || shown "$1"; then
    : > "$state/removed/$i/$1"
  else
    unknown="$unknown $1"
  fi
}
shown() {
  [ -e "$state/shown/$i/$1" ] || grep -qxF -- "$dir/$1" "$state/unclaimed" 2> /dev/null
}
find_other_text() {
  if [ ! -e "$dir/$1" ] && [ ! -h "$dir/$1" ] || shown "$1"; then return; fi
  if [ -h "$dir/$1" ] || ! cmp -s "$dir/$1" "$state/staged/$i/$1"; then other="$other $dir/$1"; fi
}
refuse_folder() {
  if [ -d "$dir/$1" ] && [ ! -h "$dir/$1" ]; then refuse "$dir/$1 is a folder. Nothing changed."; fi
}

# prepare <name> <token> <image> [values of docker run for the check]. stdin: "network <name>", "source <path>", "folder <number> <path>",
# "file <number> <name> <text>" and "shown <number> <name>" for each file that the plan showed. Text and the last name are in base64.
prepare() {
  token=$1 image=$2
  shift 2
  lock
  trap forget_staged EXIT
  forget_staged
  (umask 077; mkdir -p "$state")
  umask 022
  mkdir "$state/staged" "$state/removed" "$state/shown"
  : > "$state/folders"
  printf %s "$token" > "$state/token"
  while read -r kind i value text; do
    case $kind in
      network) d network inspect "$i" > /dev/null < /dev/null ;;
      source) [ -e "$i" ] || refuse "There is no $i to mount. Nothing changed." ;;
      folder)
        require_safe "$value"
        printf '%s %s\n' "$i" "$value" >> "$state/folders"
        mkdir "$state/staged/$i" "$state/removed/$i" "$state/shown/$i"
        ;;
      file) printf %s "$text" | base64 -d > "$state/staged/$i/$value" ;;
      shown) : > "$state/shown/$i/$(printf %s "$value" | base64 -d)" ;;
    esac
  done
  while read -r i dir; do
    unknown='' other=''
    each_file refuse_folder "$state/staged/$i"
    each_file find_other_text "$state/staged/$i"
    [ -z "$other" ] || refuse "These files have other text than in files, and no plan showed them:$other. Nothing changed. Copy what you need into files. Then give the file on the server the same text, or move it out of the folder, and apply again."
    each_file find_unknown "$dir"
    [ -z "$unknown" ] || refuse "$dir has files that no plan showed:$unknown. Nothing changed. Add them to files, or remove them. A file that is in files once can go in the next apply."
  done < "$state/folders"

  if ! d image inspect "$image" > /dev/null 2>&1; then
    timeout -k 5 1200 docker pull --quiet "$image" > /dev/null < /dev/null 9>&-
  fi
  if [ $# != 0 ]; then
    d rm --force "$trial" > /dev/null 2>&1 || true
    passed=1
    log=$(timeout -k 5 60 docker run --rm --name "$trial" "$@" 2>&1 < /dev/null 9>&-) || passed=
    if [ -z "$passed" ]; then
      d rm --force "$trial" > /dev/null 2>&1 || true
      refuse "The check failed. Nothing changed.$line_end$log"
    fi
  fi
  trap - EXIT
}

# healthy <container> <seconds> <command of the health check, or empty>
healthy() {
  end=$(($(date +%s) + $2))
  calm=0
  while :; do
    now=$(d inspect --format '{{.State.Status}}/{{.RestartCount}}/{{if .State.Health}}{{.State.Health.Status}}{{end}}' "$1")
    case $now in
      running/0/healthy) return 0 ;;
      running/0/starting) if [ -n "$3" ] && timeout -k 5 30 docker exec "$1" sh -c "$3" > /dev/null 2>&1 9>&-; then return 0; fi ;;
      running/0/)
        calm=$((calm + 1))
        [ "$calm" -lt 4 ] || return 0
        ;;
      *) break ;;
    esac
    [ "$(date +%s)" -lt "$end" ] || break
    sleep 1
  done
  echo "The new container is not healthy ($now). Its last lines:"
  d logs --tail 15 "$1"
  return 1
}

# connect <container> <lines of: network [alias...]>
connect() {
  container=$1
  printf '%s\n' "$2" | while read -r network aliases; do
    [ -n "$network" ] || continue
    set --
    for alias in $aliases; do set -- "$@" --alias "$alias"; done
    quiet network connect "$@" "$network" "$container"
  done
}
disconnect() {
  printf '%s\n' "$2" | while read -r network _; do
    [ -z "$network" ] || quiet network disconnect "$network" "$1"
  done
}

require_same() {
  look
  found=
  if has "$new" || has "$old" || [ -d "$state/saved" ]; then found=unfinished; fi
  if [ -z "$found" ] && has "$name"; then found=$(d container inspect --format '{{.Id}}' "$name"); fi
  [ "$found" = "$1" ] || { echo "The container $name changed while this apply was at work. Plan again."; return 1; }
}

# require_mine <token>: what prepare left belongs to this apply.
require_mine() {
  [ "$(cat "$state/token" 2> /dev/null)" = "$1" ] || refuse "Another apply works on the container $name too. This one changed nothing. Plan again."
}

# turn_away <container>: refuses new connections in the network of the container alone. Without this, a connection that
# the program has not accepted yet breaks when it stops. The open ones go on, and a refused client tries the next address.
turn_away() {
  pid=$(d container inspect --format '{{.State.Pid}}' "$1")
  [ "$pid" -gt 0 ] || return 0
  # The open file stays the same network when the container stops and another program gets its number.
  command exec 8< "/proc/$pid/ns/net" || return 0
  [ "$(d container inspect --format '{{.State.Pid}}' "$1")" = "$pid" ] || return 0
  # The network of the server or of another container is not ours: a rule there would cut off the server itself.
  case $(d container inspect --format '{{.HostConfig.NetworkMode}}' "$1") in host | container:*) return 0 ;; esac
  [ "$(readlink /proc/self/fd/8)" != "$(readlink /proc/self/ns/net)" ] || return 0
  for firewall in iptables ip6tables; do
    nsenter --net=/proc/self/fd/8 "$firewall" -I INPUT ! -i lo -p tcp --syn -j REJECT --reject-with tcp-reset || echo "$firewall cannot turn new connections away."
  done
  sleep 1
}

list_staged() { printf '%s\n' "$dir/$1" >> "$state/unclaimed"; }

# replace <name> <token> <id of the old one> <first|after|beside> <seconds> <health command> <networks to join> <networks to join again> <values of docker create>
# beside: the new one gets its aliases when it is healthy, so no request reaches it before that.
replace() {
  id=$1 way=$2 seconds=$3 health=$4 join=$5 join_again=$6
  shift 6
  require_same "$id"
  save_files
  make_folders
  quiet create --name "$new" "$@"
  connect "$new" "$join"
  write_files
  if [ "$way" = after ]; then
    quiet stop "$name"
    quiet rename "$name" "$old"
    quiet rename "$new" "$name"
    quiet start "$name"
    healthy "$name" "$seconds" "$health"
    settle_files
    quiet rm "$old"
    return
  fi
  quiet start "$new"
  healthy "$new" "$seconds" "$health"
  if [ "$way" = first ]; then
    : > "$state/unclaimed"
    while read -r i dir; do each_file list_staged "$state/staged/$i"; done < "$state/folders"
    settle_files
    quiet rename "$new" "$name"
    return
  fi
  if [ -n "$join_again" ]; then
    disconnect "$new" "$join_again"
    connect "$new" "$join_again"
    healthy "$new" "$seconds" "$health"
  fi
  quiet rename "$name" "$old"
  quiet rename "$new" "$name"
  settle_files
  turn_away "$old"
  quiet stop "$old"
  quiet rm "$old"
}

# run_first <count> <words>: runs the first words in the container.
run_first() {
  count=$1
  shift
  left=$#
  while [ "$left" -gt 0 ]; do
    [ "$count" -le 0 ] || set -- "$@" "$1"
    shift
    count=$((count - 1)) left=$((left - 1))
  done
  [ $# = 0 ] || d exec "$name" "$@"
}

# reload <name> <token> <id> <number of words of the check> <check> <reload>
reload() {
  require_same "$1"
  shift
  save_files
  make_folders
  write_files
  run_first "$@"
  shift "$(($1 + 1))"
  d exec "$name" "$@"
  sleep 1
  [ "$(d container inspect --format '{{.State.Status}}' "$name")" = running ] || { d logs --tail 15 "$name"; return 1; }
  settle_files
}

# remove <name> <all|folders>. stdin as for read.
remove() {
  wanted=$(cat)
  printf '%s\n' "$wanted" | while read -r kind _ dir; do
    [ "$kind" != folder ] || require_safe "$dir"
  done
  if [ "$1" = all ]; then
    look
    for container in "$trial" "$new" "$name" "$old"; do
      if has "$container"; then
        quiet stop "$container"
        quiet rm "$container"
      fi
    done
    if [ -d "$state/saved" ] && saved_folders_are_safe; then restore_files; fi
    rm -rf "${state:?}"
  fi
  printf '%s\n' "$wanted" | while read -r kind number dir; do
    if [ "$kind" != folder ] || [ ! -d "$dir" ]; then continue; fi
    # Another container may have taken the folder over.
    [ -z "$(d ps --all --quiet --filter "volume=$dir" < /dev/null)" ] || continue
    printf '%s\n' "$wanted" | while read -r kind i file; do
      if [ "$kind" = file ] && [ "$i" = "$number" ]; then rm -f "${dir:?}/${file:?}"; fi
    done
    rmdir "$dir" 2> /dev/null || true
  done
}

case $action in
  read) read_server ;;
  recover)
    lock
    attempt undo "$@"
    [ "$code" = 0 ] || refuse "Could not repair what an earlier apply left: $log"
    ;;
  prepare) prepare "$@" ;;
  replace)
    lock
    require_mine "$1"
    shift
    attempt replace "$@"
    back_on_failure
    ;;
  reload)
    lock
    require_mine "$1"
    shift
    attempt reload "$@"
    shift "$(($2 + 2))"
    back_on_failure "$@"
    ;;
  claim)
    rm -f "${state:?}/unclaimed"
    rmdir "$state" 2> /dev/null || true
    ;;
  remove)
    lock
    remove "$@"
    ;;
esac
