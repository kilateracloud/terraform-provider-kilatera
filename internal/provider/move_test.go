package provider

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// released is the last version with the old names.
var released = map[string]resource.ExternalProvider{"kilatera": {Source: "kilateracloud/kilatera", VersionConstraint: "0.2.0"}}

var oldNames = strings.NewReplacer("kilatera_owl_stack", "kilatera_compose_stack", "kilatera_owl_runtime", "kilatera_docker_rootless", "kilatera_owl_secret", "kilatera_password", "kilatera_owl_", "kilatera_")

var oldName = regexp.MustCompile(`kilatera_(directory|file|password|certificate|compose_stack|docker_rootless)\b`)

// underOldNames gives a configuration of today the names of version 0.2.0.
func underOldNames(config string) string {
	return oldNames.Replace(config)
}

// own makes Terraform see this build under the address of the released provider, as a user does.
func own(t *testing.T, config string) string {
	t.Setenv("TF_ACC_PROVIDER_NAMESPACE", "kilateracloud")
	return "terraform {\n  required_providers {\n    kilatera = { source = \"kilateracloud/kilatera\" }\n  }\n}\n" + config
}

var resourceLine = regexp.MustCompile(`(?m)^resource "(\w+)" "(\w+)"`)

func movedBlocks(config string) string {
	var blocks strings.Builder
	for _, found := range resourceLine.FindAllStringSubmatch(config, -1) {
		fmt.Fprintf(&blocks, "moved {\n  from = %s.%s\n  to   = %s.%[2]s\n}\n", underOldNames(found[1]), found[2], found[1])
	}
	return blocks.String()
}

// onlyMoves wants a plan that moves this many resources and does nothing else.
type onlyMoves int

func (want onlyMoves) CheckPlan(_ context.Context, req plancheck.CheckPlanRequest, resp *plancheck.CheckPlanResponse) {
	moved := 0
	for _, change := range req.Plan.ResourceChanges {
		if !change.Change.Actions.NoOp() {
			resp.Error = fmt.Errorf("%s: %v", change.Address, change.Change.Actions)
			return
		}
		if change.PreviousAddress != "" {
			moved++
		}
	}
	if moved != int(want) {
		resp.Error = fmt.Errorf("%d resources move, not %d", moved, want)
	}
}

// moveSteps applies with the released provider, and then moves to this one. The server must stay as it is.
func moveSteps(t *testing.T, config, lookAt string, count int) []resource.TestStep {
	var before string
	return []resource.TestStep{
		{ExternalProviders: released, Config: underOldNames(config), Check: func(*terraform.State) error {
			before = on(t, lookAt)
			return nil
		}},
		{
			ProtoV6ProviderFactories: factories, Config: own(t, config+movedBlocks(config)),
			ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{onlyMoves(count)}},
			Check: func(s *terraform.State) error {
				if now := on(t, lookAt); now != before {
					return fmt.Errorf("the server changed from %s to %s", before, now)
				}
				if oldName.MatchString(s.String()) {
					return fmt.Errorf("the state still has the old names")
				}
				return nil
			},
		},
		// The moved blocks can go afterwards.
		{ProtoV6ProviderFactories: factories, Config: own(t, config), PlanOnly: true},
	}
}

func TestAccMove(t *testing.T) {
	config := sshSudo(files("1", "it's $1\n") + stack("sleep 1000") + `
resource "kilatera_owl_directory" "tls" { path = "/srv/tls" }
resource "kilatera_owl_certificate" "c" {
  path  = "${kilatera_owl_directory.tls.path}/web"
  names = ["web"]
}
`)
	resource.Test(t, resource.TestCase{
		CheckDestroy: func(*terraform.State) error {
			if got := on(t, "rmdir /srv/test; ls /srv; docker ps -aq"); got != "" {
				return fmt.Errorf("left after destroy: %q", got)
			}
			return nil
		},
		Steps: moveSteps(t, config, `cd /srv; find . -type f | sort | xargs stat -c '%n %u:%g %a %Y %i'; cat test/deep/p tls/web/server.crt | sha256sum; docker ps -aq --no-trunc`, 7),
	})
}

func TestAccMoveRefusesOthers(t *testing.T) {
	config := sshRoot(`resource "kilatera_owl_file" "f" {
  path    = "/srv/f"
  content = "text"
}
moved {
  from = kilatera_password.f
  to   = kilatera_owl_file.f
}
`)
	resource.Test(t, resource.TestCase{
		Steps: []resource.TestStep{
			{ExternalProviders: released, Config: underOldNames(sshRoot(`resource "kilatera_owl_secret" "f" { path = "/srv/f" }`))},
			{ProtoV6ProviderFactories: factories, Config: own(t, config), ExpectError: regexp.MustCompile(`Unable\s+to\s+Move\s+Resource\s+State`)},
			{ExternalProviders: released, Config: underOldNames(sshRoot(`resource "kilatera_owl_secret" "f" { path = "/srv/f" }`))},
		},
	})
}

// It runs in the part rootless of tests/run.sh, which has Ubuntu.
func TestAccDockerRootlessMove(t *testing.T) {
	config := direct(rootless("moving", `memory_max = "1G"`))
	resource.Test(t, resource.TestCase{
		Steps: moveSteps(t, config, `id moving; cd /etc/systemd/system/user-$(id -u moving).slice.d; stat -c '%n %Y %i' *; cat *; pgrep -u moving -x dockerd`, 1),
	})
}
