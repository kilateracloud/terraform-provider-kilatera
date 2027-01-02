#!/bin/sh
# Arguments: folder, owner, SHA-256 of the certificate to keep or empty, days, common name, alternative names.
set -eu
folder=$1 owner=$2 keep=$3 days=$4 common=$5 alternatives=$6

refuse() { echo "$1" >&2; exit 1; }
refuse_link() { refuse "$1 goes through a symbolic link. Use the real path."; }
opened() { [ "$(readlink "/proc/self/fd/$1")" = "$folder/$2" ] || refuse_link "$folder/$2"; }
is_pair() {
  key=$(openssl pkey -pubout -passin pass: < /proc/self/fd/3 2> /dev/null) || return 1
  [ -n "$key" ] && [ "$key" = "$(openssl x509 -noout -pubkey < /proc/self/fd/4 2> /dev/null)" ]
}

command -v openssl > /dev/null 2>&1 || refuse "The server has no openssl. Install the package openssl on the server, then apply again."
parent=$(dirname "$folder")
[ -d "$parent" ] || refuse "The folder $parent does not exist. Make it first."
cd "$parent"
[ "$(pwd -P)" = "$parent" ] || refuse_link "$folder"
name=./$(basename "$folder")
[ ! -L "$name" ] || refuse_link "$folder"
[ ! -e "$name" ] || [ -d "$name" ] || refuse "$folder is not a folder. Choose another path."
for file in server.key server.crt; do
  [ ! -L "$name/$file" ] || refuse_link "$folder/$file"
  [ ! -e "$name/$file" ] || [ -f "$name/$file" ] || refuse "$folder/$file is not a file. Remove it first."
done

umask 077
new_key=''
trap '[ -z "$new_key" ] || rm -f "./$new_key" "./$new_certificate"' EXIT
trap 'exit 1' HUP INT TERM
[ -d "$name" ] || mkdir "$name"
cd "$name"
[ "$(pwd -P)" = "$folder" ] || refuse_link "$folder"

kept=''
if [ -n "$keep" ] && [ -f server.key ] && [ -f server.crt ]; then
  exec 3< server.key
  opened 3 server.key
  exec 4< server.crt
  opened 4 server.crt
  found=$(openssl x509 -noout -fingerprint -sha256 < /proc/self/fd/4 2> /dev/null | sed 's/.*=//; s/://g' | tr 'A-F' 'a-f') || found=''
  if [ "$found" = "$keep" ] && is_pair; then kept=1; fi
fi

if [ -z "$kept" ]; then
  new_key=$(mktemp -u ./server.key.XXXXXX)
  new_certificate=$(mktemp -u ./server.crt.XXXXXX)
  new_key=${new_key#./} new_certificate=${new_certificate#./}
  set -C
  exec 3> "$new_key"
  exec 4> "$new_certificate"
  set +C
  opened 3 "$new_key"
  opened 4 "$new_certificate"
  openssl genrsa 2048 >&3 || refuse "openssl could not make a key."
  printf '[req]\ndistinguished_name = name\nx509_extensions = extensions\n[name]\n[extensions]\nbasicConstraints = critical,CA:FALSE\nsubjectAltName = %s\n' "$alternatives" |
    openssl req -new -x509 -sha256 -days "$days" -key /proc/self/fd/3 -subj "/CN=$common" -config /dev/stdin >&4 || refuse "openssl could not make a certificate."
fi

chown "$owner" /proc/self/fd/3 /proc/self/fd/4 .
chmod 0400 /proc/self/fd/3
chmod 0444 /proc/self/fd/4
chmod 0700 .
if [ -z "$kept" ]; then
  mv -fT "$new_key" server.key
  mv -fT "$new_certificate" server.crt
fi
new_key=''
