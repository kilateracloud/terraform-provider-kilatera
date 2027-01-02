// Package ssh runs scripts on a server.
package ssh

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"

	"github.com/kilateracloud/terraform-provider-kilatera/internal/utils"
)

// Server is the connection to one server.
type Server struct {
	command []string
	ssh     bool
	sudo    bool
	slots   chan struct{}
}

// An SSH server drops connections when too many sign in at once.
const maxConnections = 4

func New(host string, command []string, sudo bool) *Server {
	slots := make(chan struct{}, maxConnections)
	if len(command) > 0 {
		return &Server{command: command, sudo: sudo, slots: slots}
	}
	return &Server{command: []string{"ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=15", "--", host}, ssh: true, sudo: sudo, slots: slots}
}

// Run gives args to the script as $1, $2 and so on, so no value is ever part of the script.
func (r *Server) Run(ctx context.Context, stdin, script string, args ...string) (string, error) {
	argv := append([]string{"sh", "-euc", script, "sh"}, args...)
	if r.sudo {
		argv = append([]string{"sudo", "-n"}, argv...)
	}
	if r.ssh {
		for i := range argv {
			argv[i] = utils.Quote(argv[i])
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
	if err != nil {
		return "", fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}
