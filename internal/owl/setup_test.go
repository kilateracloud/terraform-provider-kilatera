package owl

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/kilateracloud/terraform-provider-kilatera/internal/adapter/ssh"
)

// Factories comes from factories_test.go, because the provider imports this package.
var Factories map[string]func() (tfprotov6.ProviderServer, error)

// on runs a script in the test server, which tests/run.sh starts.
func on(t *testing.T, script string) string {
	t.Helper()
	out, err := ssh.New("", []string{"docker", "exec", "-i", os.Getenv("KILATERA_TEST_CONTAINER")}, false).Run(context.Background(), "", script)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(out)
}

func needsServer(t *testing.T) {
	t.Helper()
	if os.Getenv("TF_ACC") == "" {
		t.Skip("needs the server of tests/run.sh")
	}
}

func expectOn(t *testing.T, script, want string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := on(t, script); got != want {
			return fmt.Errorf("%s: got %q, want %q", script, got, want)
		}
		return nil
	}
}

func sshRoot(config string) string {
	return `provider "kilatera" { host = "test-server" }` + "\n" + config
}

func sshSudo(config string) string {
	return `provider "kilatera" {
  host = "test-sudo"
  sudo = true
}
` + config
}
