package provider

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// remote runs shell scripts on the server.
type remote struct {
	command []string
	ssh     bool
	sudo    bool
	slots   chan struct{}
}

// An SSH server drops connections when too many sign in at once.
const maxConnections = 4

var errMissing = errors.New("missing")

// exitMissing is what a script exits with when the thing it looks for is not there.
const exitMissing = 44

func newRemote(host string, command []string, sudo bool) *remote {
	slots := make(chan struct{}, maxConnections)
	if len(command) > 0 {
		return &remote{command: command, sudo: sudo, slots: slots}
	}
	return &remote{command: []string{"ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=15", "--", host}, ssh: true, sudo: sudo, slots: slots}
}

func quote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// run gives args to the script as $1, $2 and so on, so no value is ever part of the script.
func (r *remote) run(ctx context.Context, stdin, script string, args ...string) (string, error) {
	argv := append([]string{"sh", "-euc", script, "sh"}, args...)
	if r.sudo {
		argv = append([]string{"sudo", "-n"}, argv...)
	}
	if r.ssh {
		for i := range argv {
			argv[i] = quote(argv[i])
		}
		argv = []string{strings.Join(argv, " ")}
	}
	argv = append(append([]string{}, r.command...), argv...)

	r.slots <- struct{}{}
	defer func() { <-r.slots }()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...) // nosemgrep: dangerous-exec-command -- the user of the provider sets this command, no server does
	cmd.Stdin = strings.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == exitMissing {
		return "", errMissing
	}
	if err != nil {
		return "", fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

type pathInfo struct {
	kind, owner, mode, version string
}

// stat reads what is at a path. The version changes with every write.
func (r *remote) stat(ctx context.Context, path string) (pathInfo, error) {
	out, err := r.run(ctx, "", `[ -e "$1" ] || exit 44
if [ -d "$1" ]; then echo directory; elif [ -f "$1" ]; then echo file; else echo other; fi
stat -L -c '%u:%g
%a
%Y.%i' "$1"`, path)
	if err != nil {
		return pathInfo{}, err
	}
	f := strings.Fields(out)
	if len(f) != 4 {
		return pathInfo{}, fmt.Errorf("unexpected answer about %s: %q", path, out)
	}
	return pathInfo{f[0], f[1], strings.Repeat("0", max(0, 4-len(f[2]))) + f[2], f[3]}, nil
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

const receive = `receive() {
  read -r size || size=-1
  cat >&3
  [ "$(wc -c < /proc/self/fd/3)" -eq "$size" ] || { echo "the connection ended before everything arrived" >&2; exit 1; }
}
`

// The owner of a folder can swap a file in it for a link, so only the opened file (number 3) is safe to change.
const openNew = inParent + receive + `check_opened() { [ -f /proc/self/fd/3 ] && [ "$(readlink /proc/self/fd/3)" = "$1" ] || refuse_link "$1"; }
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
func (r *remote) writeFile(ctx context.Context, path, content, owner, mode string) error {
	_, err := r.run(ctx, sized(content), openNew+`[ ! -d "$1" ] || { echo "$1 is a folder" >&2; exit 1; }
open_new "$1"
receive
chown "$2" /proc/self/fd/3
chmod "$3" /proc/self/fd/3
mv -fT "$new" "$name"`, path, owner, mode)
	return err
}
