package owl

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func stack(command string) string {
	return fmt.Sprintf(`
resource "kilatera_owl_directory" "s" { path = "/srv/stack" }
resource "kilatera_owl_stack" "s" {
  directory    = kilatera_owl_directory.s.path
  wait_seconds = 20
  content      = <<-Y
    name: stack
    services:
      one:
        image: %s
        init: true
        entrypoint: [sh, -c]
        command: ["%s"]
  Y
}
`, os.Getenv("KILATERA_TEST_IMAGE"), command)
}

func TestAccStack(t *testing.T) {
	running := expectOn(t, "docker ps -q --filter label=com.docker.compose.project=stack | wc -l", "1")
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: Factories,
		CheckDestroy: func(*terraform.State) error {
			if got := on(t, "docker ps -aq --filter label=com.docker.compose.project=stack; ls /srv"); strings.Contains(got, "stack") || strings.Contains(got, "\n") {
				return fmt.Errorf("left after destroy: %q", got)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{Config: sshRoot(stack("sleep 1000")), Check: running},
			{PreConfig: func() { on(t, "cd /srv/stack && docker compose stop -t 1 2> /dev/null") }, Config: sshRoot(stack("sleep 1000")), Check: running},
			{PreConfig: func() { on(t, "cd /srv/stack && docker compose down -t 1 2> /dev/null") }, Config: sshRoot(stack("sleep 1000")), Check: running},
			{Config: sshRoot(stack("echo broken-on-purpose; exit 3")), ExpectError: regexp.MustCompile("broken-on-purpose")},
			{Config: sshRoot(stack("sleep 1001")), Check: running},
			{Config: sshRoot(strings.Replace(stack("sleep 1001"), "services:", "servicez:", 1)), ExpectError: regexp.MustCompile("servicez")},
			{Config: sshRoot(stack("sleep 1001")), PlanOnly: true},
		},
	})
}
