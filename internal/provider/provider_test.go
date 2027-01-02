package provider

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

var factories = map[string]func() (tfprotov6.ProviderServer, error){
	"kilatera": providerserver.NewProtocol6WithError(New("test")()),
}

func TestQuote(t *testing.T) {
	r := &remote{command: []string{"sh", "-c"}, ssh: true, slots: make(chan struct{}, 1)}
	want := `it's $HOME "x"` + "\n; rm *"
	got, err := r.run(context.Background(), "in", `cat; printf %s "$1"`, want)
	if err != nil || got != "in"+want {
		t.Fatalf("got %q, %v", got, err)
	}
}

// on runs a script in the test server, which tests/run.sh starts.
func on(t *testing.T, script string) string {
	t.Helper()
	out, err := newRemote("", []string{"docker", "exec", "-i", os.Getenv("KILATERA_TEST_CONTAINER")}, false).run(context.Background(), "", script)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(out)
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

func files(rotation, content string) string {
	return fmt.Sprintf(`
resource "kilatera_owl_directory" "d" {
  path  = "/srv/test/deep"
  owner = "70:70"
  mode  = "0750"
}
resource "kilatera_owl_file" "f" {
  path    = "${kilatera_owl_directory.d.path}/f.txt"
  content = %q
  mode    = "0640"
}
resource "kilatera_owl_secret" "p" {
  path     = "${kilatera_owl_directory.d.path}/p"
  rotation = %q
}
data "kilatera_owl_path" "none" { path = "/srv/none" }
output "none" { value = data.kilatera_owl_path.none.exists }
`, content, rotation)
}

func TestAccFiles(t *testing.T) {
	var password string
	secret := func(s *terraform.State) error {
		password = on(t, "cat /srv/test/deep/p")
		if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(password) {
			return fmt.Errorf("the password has another form")
		}
		if strings.Contains(s.String(), password) {
			return fmt.Errorf("the password is in the state")
		}
		return nil
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		CheckDestroy: func(*terraform.State) error {
			if got := on(t, "ls /srv/test/deep"); got != "data" {
				return fmt.Errorf("left after destroy: %q", got)
			}
			on(t, "rm -r /srv/test")
			return nil
		},
		Steps: []resource.TestStep{
			{Config: sshSudo(files("1", "it's $1\n")), Check: resource.ComposeTestCheckFunc(secret,
				resource.TestCheckOutput("none", "false"),
				func(*terraform.State) error {
					if got := on(t, `cat /srv/test/deep/f.txt; stat -c '%u:%g %a' /srv/test/deep /srv/test/deep/f.txt /srv/test/deep/p`); got != "it's $1\n70:70 750\n0:0 640\n0:0 400" {
						return fmt.Errorf("got %q", got)
					}
					return nil
				})},
			{ResourceName: "kilatera_owl_file.f", ImportState: true, ImportStateId: "/srv/test/deep/f.txt", ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "path"},
			{
				PreConfig: func() {
					on(t, "echo changed > /srv/test/deep/f.txt; chmod 777 /srv/test/deep; touch /srv/test/deep/data")
				},
				Config: sshSudo(files("1", "it's $1\n")),
				Check: func(*terraform.State) error {
					if got := on(t, "cat /srv/test/deep/f.txt; stat -c %a /srv/test/deep; cat /srv/test/deep/p"); got != "it's $1\n750\n"+password {
						return fmt.Errorf("drift was not repaired, or the password changed")
					}
					return nil
				},
			},
			{Config: sshSudo(`resource "kilatera_owl_directory" "bad" { path = "/srv/../etc" }`), ExpectError: regexp.MustCompile("absolute path")},
			{Config: sshSudo(files("2", "it's $1\n")), Check: func(s *terraform.State) error {
				old := password
				if err := secret(s); err != nil {
					return err
				}
				if old == password {
					return fmt.Errorf("the password is still the old one")
				}
				return nil
			}},
		},
	})
}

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

func TestAccLinks(t *testing.T) {
	const folder = "resource \"kilatera_owl_directory\" \"d\" {\n  path  = \"/srv/theirs\"\n  owner = \"1000:1000\"\n}\n"
	const victims = `cat /root/victim/f; stat -c '%u %a' /root/victim /root/victim/f`
	for _, c := range []struct {
		name, config, attack string
		refused              bool
	}{
		{"folder", `resource "kilatera_owl_directory" "x" {
  path  = "${kilatera_owl_directory.d.path}/x"
  owner = "1000:1000"
}`, "rmdir /srv/theirs/x; ln -s /root/victim /srv/theirs/x", true},
		{"generated secret", `resource "kilatera_owl_secret" "x" { path = "${kilatera_owl_directory.d.path}/x" }`, "ln -sf /root/victim/f /srv/theirs/x", true},
		{"file", `resource "kilatera_owl_file" "x" {
  path    = "${kilatera_owl_directory.d.path}/x"
  content = "text"
}`, "ln -sf /root/victim/f /srv/theirs/x", false},
		{"given secret", `resource "kilatera_owl_secret" "x" {
  path  = "${kilatera_owl_directory.d.path}/x"
  value = "text"
}`, "ln -sf /root/victim/f /srv/theirs/x", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			on(t, "mkdir -m 700 /root/victim; echo not-yours > /root/victim/f; chmod 600 /root/victim/f")
			t.Cleanup(func() { on(t, "rm -rf /root/victim /srv/theirs") })
			steps := []resource.TestStep{
				{Config: sshRoot(folder + c.config)},
				{
					PreConfig:    func() { on(t, c.attack) },
					RefreshState: true, ExpectNonEmptyPlan: true,
					Check: func(s *terraform.State) error {
						if strings.Contains(s.String(), "not-yours") {
							return fmt.Errorf("the file behind the link is in the state")
						}
						return nil
					},
				},
				{Config: sshRoot(folder + c.config)},
			}
			if c.refused {
				steps[2].ExpectError = regexp.MustCompile(`symbolic\s+link`)
			}
			resource.Test(t, resource.TestCase{ProtoV6ProviderFactories: factories, Steps: steps, CheckDestroy: func(*terraform.State) error {
				if got := on(t, victims); got != "not-yours\n0 700\n0 600" {
					return fmt.Errorf("something behind the link changed: %q", got)
				}
				return nil
			}})
		})
	}
}

func TestAccLinkedParent(t *testing.T) {
	const folders = `resource "kilatera_owl_directory" "d" {
  path  = "/srv/theirs"
  owner = "1000:1000"
}
resource "kilatera_owl_directory" "sub" { path = "${kilatera_owl_directory.d.path}/sub" }
`
	for name, config := range map[string]string{
		"folder":           `resource "kilatera_owl_directory" "x" { path = "${kilatera_owl_directory.sub.path}/folder" }`,
		"generated secret": `resource "kilatera_owl_secret" "x" { path = "${kilatera_owl_directory.sub.path}/file" }`,
		"file": `resource "kilatera_owl_file" "x" {
  path    = "${kilatera_owl_directory.sub.path}/file"
  content = "text"
}`,
		"given secret": `resource "kilatera_owl_secret" "x" {
  path  = "${kilatera_owl_directory.sub.path}/file"
  value = "text"
}`,
	} {
		t.Run(name, func(t *testing.T) {
			on(t, "mkdir -p /root/victim/folder; echo secret > /root/victim/file")
			t.Cleanup(func() { on(t, "rm -rf /root/victim /srv/theirs") })
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories,
				CheckDestroy: func(*terraform.State) error {
					if got := on(t, "ls /root/victim; cat /root/victim/file"); got != "file\nfolder\nsecret" {
						return fmt.Errorf("something behind the link is gone: %q", got)
					}
					return nil
				},
				Steps: []resource.TestStep{
					{Config: sshRoot(folders + config)},
					{
						PreConfig: func() { on(t, "mv /srv/theirs/sub /srv/theirs/away; ln -s /root/victim /srv/theirs/sub") },
						Config:    sshRoot(folders + config), Destroy: true, ExpectError: regexp.MustCompile(`symbolic\s+link`),
					},
					{
						PreConfig: func() { on(t, "rm /srv/theirs/sub; mv /srv/theirs/away /srv/theirs/sub") },
						Config:    sshRoot(folders + config),
					},
				},
			})
		})
	}
}

func TestAccComposeStack(t *testing.T) {
	running := func(*terraform.State) error {
		if got := on(t, "docker ps -q --filter label=com.docker.compose.project=stack | wc -l"); got != "1" {
			return fmt.Errorf("%s containers run", got)
		}
		return nil
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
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

func TestAccRootlessNeedsUbuntu(t *testing.T) {
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps:                    []resource.TestStep{{Config: sshSudo(rootless("apps", "")), ExpectError: regexp.MustCompile("Only Ubuntu is supported")}},
	})
}

func TestServerIsOnlyNeededByItsResources(t *testing.T) {
	s := newCertificateServer(t)
	resp, err := s.server.ReadResource(context.Background(), &tfprotov6.ReadResourceRequest{TypeName: "kilatera_owl_certificate", CurrentState: s.config("web")})
	if err != nil {
		t.Fatal(err)
	}
	if got := errorText(resp.Diagnostics); !strings.Contains(got, "host") || !strings.Contains(got, "resource on a server") {
		t.Fatalf("got %q, want an error that names host", got)
	}
}
