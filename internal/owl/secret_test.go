package owl

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// planWithout wants a plan without the text. The plan repeats the configuration, where this test has the text itself.
type planWithout string

func (secret planWithout) CheckPlan(_ context.Context, req plancheck.CheckPlanRequest, resp *plancheck.CheckPlanResponse) {
	made := *req.Plan
	made.Config = nil
	plan, err := json.Marshal(made)
	if err != nil {
		resp.Error = err
	} else if strings.Contains(string(plan), string(secret)) {
		resp.Error = fmt.Errorf("the secret is in the plan")
	}
}

func TestAccSecret(t *testing.T) {
	const address = "kilatera_owl_secret.s"
	config := func(settings string) string {
		return sshSudo("resource \"kilatera_owl_secret\" \"s\" {\n  path = \"/srv/secret\"\n" + settings + "}\n")
	}
	content := func(want string) resource.TestCheckFunc {
		return func(s *terraform.State) error {
			if got := on(t, "cat /srv/secret; echo; stat -c '%u:%g %a' /srv/secret; ls -A /srv"); got != want+"\n0:0 400\nsecret" {
				return fmt.Errorf("the file has another content, owner or mode, or something is left next to it")
			}
			if strings.Contains(s.String(), "my-token") {
				return fmt.Errorf("the secret is in the state")
			}
			return nil
		}
	}
	action := func(want plancheck.ResourceActionType) resource.ConfigPlanChecks {
		return resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(address, want), planWithout("my-token")}}
	}
	var inode string
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: Factories,
		CheckDestroy:             expectOn(t, "ls -A /srv", ""),
		Steps: []resource.TestStep{
			{Config: config(`  value = ""` + "\n"), ExpectError: regexp.MustCompile("must not be empty")},
			{
				PreConfig: func() { inode = on(t, "printf %s \"my-token it's \\$1\" > /srv/secret; stat -c %i /srv/secret") },
				Config:    config(`  value = "my-token it's $1"` + "\n"), ConfigPlanChecks: action(plancheck.ResourceActionCreate),
				Check: resource.ComposeTestCheckFunc(content("my-token it's $1"), func(*terraform.State) error {
					if inode != on(t, "stat -c %i /srv/secret") {
						return fmt.Errorf("a file that had the value already was written again")
					}
					return nil
				}),
			},
			{ResourceName: address, ImportState: true, ImportStateId: "/srv/secret", ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "path"},
			{
				Config: config("  value = \"my-token it's $1\"\n  rotation = \"another\"\n  mode = \"0440\"\n"), ConfigPlanChecks: action(plancheck.ResourceActionUpdate),
				Check: func(*terraform.State) error {
					if got := on(t, "cat /srv/secret; stat -c ' %a %i' /srv/secret"); got != "my-token it's $1 440 "+inode {
						return fmt.Errorf("another mode or rotation wrote the secret again")
					}
					return nil
				},
			},
			{Config: config(`  value = "my-token-2"` + "\n"), ConfigPlanChecks: action(plancheck.ResourceActionUpdate), Check: content("my-token-2")},
			{
				PreConfig: func() { on(t, "echo by-hand > /srv/secret") },
				Config:    config(`  value = "my-token-2"` + "\n"), ConfigPlanChecks: action(plancheck.ResourceActionUpdate), Check: content("my-token-2"),
			},
			{Config: config(""), ConfigPlanChecks: action(plancheck.ResourceActionNoop), Check: content("my-token-2")},
			{Config: config("  rotation = \"1\"\n"), ConfigPlanChecks: action(plancheck.ResourceActionUpdate), Check: func(*terraform.State) error {
				if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(on(t, "cat /srv/secret")) {
					return fmt.Errorf("the generated secret has another form")
				}
				return nil
			}},
			{Config: config("  rotation = \"1\"\n  value = \"my-token-3\"\n"), ConfigPlanChecks: action(plancheck.ResourceActionUpdate), Check: content("my-token-3")},
			{
				Config:           config("  rotation = \"1\"\n  value = terraform_data.later.output\n") + "resource \"terraform_data\" \"later\" { input = \"my-token-4\" }\n",
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(address, plancheck.ResourceActionUpdate)}},
				Check:            expectOn(t, "cat /srv/secret", "my-token-4"),
			},
		},
	})
}

func TestAccSecretEmptyAtApply(t *testing.T) {
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: Factories,
		Steps: []resource.TestStep{{
			Config: sshSudo(`resource "terraform_data" "t" {
  input = ""
}
resource "kilatera_owl_secret" "s" {
  path  = "/srv/secret"
  value = terraform_data.t.output
}`),
			ExpectError: regexp.MustCompile("must not be empty"),
		}},
	})
}

func TestAccSecretLinkedParent(t *testing.T) {
	needsServer(t)
	on(t, "mkdir /root/victim; ln -s /root/victim /srv/link")
	t.Cleanup(func() { on(t, "rm -r /root/victim /srv/link") })
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: Factories,
		Steps: []resource.TestStep{{
			Config: sshRoot(`resource "kilatera_owl_secret" "s" {
  path  = "/srv/link/secret"
  value = "my-token"
}`),
			ExpectError: regexp.MustCompile(`symbolic\s+link`),
		}},
	})
	if got := on(t, "ls -A /root/victim"); got != "" {
		t.Errorf("written behind the link: %q", got)
	}
}
