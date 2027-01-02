package owl

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// server runs a shell script, and gives args to it as $1, $2 and so on.
type server interface {
	Run(ctx context.Context, stdin, script string, args ...string) (string, error)
}

// errMissing is what run gives when a script exits with 44, because the thing it looks for is not there.
var errMissing = errors.New("missing")

func (c *client) run(ctx context.Context, stdin, script string, args ...string) (string, error) {
	out, err := c.remote.Run(ctx, stdin, script, args...)
	var exit interface{ ExitCode() int }
	if errors.As(err, &exit) && exit.ExitCode() == 44 {
		return "", errMissing
	}
	return out, err
}

// printVersion prints what stat gives as the version of a path.
const printVersion = "stat -L -c %Y.%i"

type info struct {
	Kind, Owner, Mode, Version string
}

// stat reads what is at a path. The version changes with every write.
func (c *client) stat(ctx context.Context, path string) (info, error) {
	out, err := c.run(ctx, "", `[ -e "$1" ] || exit 44
if [ -d "$1" ]; then echo directory; elif [ -f "$1" ]; then echo file; else echo other; fi
stat -L -c '%u:%g
%a' "$1"
`+printVersion+` "$1"`, path)
	if err != nil {
		return info{}, err
	}
	f := strings.Fields(out)
	if len(f) != 4 {
		return info{}, fmt.Errorf("unexpected answer about %s: %q", path, out)
	}
	return info{f[0], f[1], strings.Repeat("0", max(0, 4-len(f[2]))) + f[2], f[3]}, nil
}

const inParent = `refuse_link() { echo "$1 goes through a symbolic link. Use the real path." >&2; exit 1; }
enter_parent() {
  cd "$(dirname "$1")"
  [ "$(pwd -P)" = "$(dirname "$1")" ] || refuse_link "$1"
  name=./$(basename "$1")
}
`

const removeFile = inParent + `[ -d "$(dirname "$1")" ] || exit 0
enter_parent "$1"
rm -f "$name"`

// receive writes what sized made to the open file number 3.
const receive = `receive() {
  read -r size || size=-1
  cat >&3
  [ "$(wc -c < /proc/self/fd/3)" -eq "$size" ] || { echo "the connection ended before everything arrived" >&2; exit 1; }
}
`

// isOpened tells whether the open file with this number is the file at this path, and not one behind a link.
const isOpened = `is_opened() { [ -f "/proc/self/fd/$1" ] && [ "$(readlink "/proc/self/fd/$1")" = "$2" ]; }
`

// The owner of a folder can swap a file in it for a link, so only the opened file (number 3) is safe to change.
const openNew = inParent + receive + isOpened + `check_opened() { is_opened 3 "$1" || refuse_link "$1"; }
open_new() {
  enter_parent "$1"
  umask 077
  new=$(mktemp -u "$name.XXXXXX")
  trap 'rm -f "$new"' EXIT
  set -C
  exec 3> "$new"
  set +C
  [ -f /proc/self/fd/3 ] || refuse_link "$1"
}
`

// sized gives receive the number of bytes first, so it does not take a part for the whole.
func sized(content string) string { return fmt.Sprintf("%d\n%s", len(content), content) }

// writeFile replaces a file in one step, so a reader never sees half of it.
func (c *client) writeFile(ctx context.Context, path, content, owner, mode string) error {
	_, err := c.run(ctx, sized(content), openNew+`[ ! -d "$1" ] || { echo "$1 is a folder" >&2; exit 1; }
open_new "$1"
receive
chown "$2" /proc/self/fd/3
chmod "$3" /proc/self/fd/3
mv -fT "$new" "$name"`, path, owner, mode)
	return err
}
