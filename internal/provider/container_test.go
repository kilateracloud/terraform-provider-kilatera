package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

const containerReload = `  check  = ["nginx", "-t"]
  reload = ["nginx", "-s", "reload"]
`

// web is a container of nginx that answers with the text, on the networks front and back.
func web(text, extra string) string {
	return webWith(map[string]string{"site.conf": site(text)}, extra)
}

func site(text string) string {
	return fmt.Sprintf("server { listen 80; location / { return 200 %q; } }\n", text)
}

func webWith(files map[string]string, extra string) string {
	encoded, _ := json.Marshal(files)
	return fmt.Sprintf(`
resource "kilatera_linux_container" "web" {
  name     = "web"
  image    = %q
  networks = {
    front = { aliases = ["www"] }
    back  = {}
  }
  config = {
    "/etc/nginx/conf.d" = { directory = "/srv/web/conf.d", files = %s }
  }
  healthcheck = {
    command          = ["wget", "-q", "-O", "/dev/null", "http://127.0.0.1/"]
    interval_seconds = 2
  }
  wait_seconds = 15
%s}
`, os.Getenv("KILATERA_TEST_IMAGE"), strings.ReplaceAll(string(encoded), "$", "$$"), extra)
}

// containerServer makes the networks and a client, and removes everything afterwards.
func containerServer(t *testing.T) {
	t.Helper()
	if os.Getenv("TF_ACC") == "" {
		t.Skip("needs the server of tests/run.sh")
	}
	on(t, `docker network create --subnet 10.99.0.0/24 front > /dev/null; docker network create back > /dev/null
docker run -d --name client --network front --entrypoint sleep `+os.Getenv("KILATERA_TEST_IMAGE")+` 100000 > /dev/null`)
	t.Cleanup(func() {
		on(t, `docker ps -aq | xargs -r docker rm -f -v > /dev/null; docker network rm front back > /dev/null
rm -rf /srv/web /srv/source /var/lib/kilatera; docker volume prune -af > /dev/null`)
	})
}

func containerID(t *testing.T, name string) string {
	t.Helper()
	return on(t, "docker inspect -f '{{.Id}}' "+name)
}

func served(t *testing.T, want string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := on(t, "docker exec client curl -sS -m 5 http://www/ 2>&1; docker ps -a --format '{{.Names}}' | sort | tr '\n' ' '; ls -A /var/lib/kilatera/containers"); got != want+"client web" {
			return fmt.Errorf("served and left: %q", got)
		}
		return nil
	}
}

func containerSteps(t *testing.T, steps ...resource.TestStep) {
	t.Helper()
	resource.Test(t, resource.TestCase{ProtoV6ProviderFactories: factories, Steps: steps})
}

func sameContainer(t *testing.T, id *string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := containerID(t, "web"); got != *id {
			return fmt.Errorf("the container was replaced")
		}
		return nil
	}
}

func anotherContainer(t *testing.T, id *string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		got := containerID(t, "web")
		if got == *id {
			return fmt.Errorf("the container was not replaced")
		}
		*id = got
		return nil
	}
}

const allSettings = `
resource "kilatera_linux_container" "all" {
  name     = "all"
  image    = %q
  command  = ["nginx", "-g", "daemon off; master_process on;"]
  networks = {
    front = { aliases = ["one", "two"] }
    back  = { aliases = ["three"] }
  }
  mounts = {
    "/source"  = { source = "/srv/source" }
    "/written" = { source = "/srv/source", read_only = false }
  }
  config = {
    "/etc/nginx/conf.d" = { directory = "/srv/web/conf.d", files = { "a.conf" = "# it's $1 \"x\"\n\n", "empty.conf" = "" } }
    "/etc/more"         = { directory = "/srv/web/more", files = {} }
  }
  healthcheck = {
    command          = ["sh", "-c", "echo \"it's\" $HOSTNAME; test -d /etc/more"]
    interval_seconds = 2
    timeout_seconds  = 3
    retries          = 4
    start_seconds    = 5
  }
  restart     = "on-failure:3"
  cap_drop    = ["NET_RAW", "MKNOD"]
  memory_mb   = 64
  cpus        = 0.5
  pids_limit  = 50
}
`

func TestAccContainerSettings(t *testing.T) {
	containerServer(t)
	on(t, "mkdir -p /srv/source")
	config := sshSudo(fmt.Sprintf(allSettings, os.Getenv("KILATERA_TEST_IMAGE")))
	check := func(*terraform.State) error {
		got := on(t, `docker inspect -f '{{.HostConfig.SecurityOpt}} {{json .HostConfig.LogConfig.Config}} {{.HostConfig.RestartPolicy.Name}}:{{.HostConfig.RestartPolicy.MaximumRetryCount}} {{.HostConfig.Memory}} {{.HostConfig.NanoCpus}} {{.HostConfig.PidsLimit}} {{len .Mounts}} {{json .Config.Cmd}}' all; cat /srv/web/conf.d/a.conf; stat -c '%u:%g %a' /srv/web/conf.d /srv/web/conf.d/a.conf; docker exec client nslookup two. | grep -c Name`)
		want := `[no-new-privileges] {"max-file":"3","max-size":"10m"} on-failure:3 67108864 500000000 50 4 ["nginx","-g","daemon off; master_process on;"]
# it's $1 "x"

0:0 755
0:0 644
1`
		if got != want {
			return fmt.Errorf("got %s", got)
		}
		return nil
	}
	steps := []resource.TestStep{{Config: config, Check: check}}
	// Each change by hand keeps what the others need, so the plan sees only this one.
	for _, change := range []string{
		"docker stop all",
		"docker rm -f all",
		"docker update --memory 32m --memory-swap 64m all",
		"docker update --restart always all",
		"docker network disconnect back all",
		"docker network disconnect front all; docker network connect --alias one front all",
		"echo changed > /srv/web/conf.d/a.conf",
		"rm /srv/web/conf.d/a.conf",
		"echo changed > /srv/web/more/b.conf",
		"rm -r /srv/web/conf.d",
	} {
		steps = append(steps,
			resource.TestStep{PreConfig: func() { on(t, "("+change+") > /dev/null") }, RefreshState: true, ExpectNonEmptyPlan: true},
			resource.TestStep{Config: config, Check: check})
	}
	containerSteps(t, steps...)
}

// byUs are the values of docker run that this resource gives to each container.
const byUs = "--restart unless-stopped --security-opt no-new-privileges --log-driver json-file --log-opt max-size=10m --log-opt max-file=3 "

// A person made the container again with other settings.
func TestAccContainerMadeAgain(t *testing.T) {
	containerServer(t)
	image := os.Getenv("KILATERA_TEST_IMAGE")
	config := sshRoot(fmt.Sprintf("resource \"kilatera_linux_container\" \"web\" {\n  name = \"web\"\n  image = %q\n  networks = { front = {} }\n}\n", image))
	steps := []resource.TestStep{{Config: config}}
	for name, command := range map[string]string{
		"nothing changed":        byUs + "--network front " + image,
		"image":                  byUs + "--network front web:other",
		"command":                byUs + "--network front " + image + " nginx -g 'daemon off;error_log stderr;'",
		"network":                byUs + "--network back " + image,
		"mount":                  byUs + "--network front -v /srv:/srv:ro " + image,
		"volume":                 byUs + "--network front -v precious:/srv " + image,
		"read_only":              byUs + "--network front --read-only --tmpfs /run --tmpfs /var/cache/nginx " + image,
		"cap_drop":               byUs + "--network front --cap-drop MKNOD " + image,
		"cpus":                   byUs + "--network front --cpus 1 " + image,
		"pids_limit":             byUs + "--network front --pids-limit 99 " + image,
		"healthcheck":            byUs + "--network front --health-cmd true " + image,
		"environment":            byUs + "--network front -e TOKEN=hidden-value " + image,
		"port":                   byUs + "--network front -p 127.0.0.1:8080:80 " + image,
		"privileged":             byUs + "--network front --privileged " + image,
		"user namespace":         byUs + "--network front --userns host " + image,
		"cgroup namespace":       byUs + "--network front --cgroupns host " + image,
		"device cgroup rules":    byUs + "--network front --device-cgroup-rule 'c 1:3 r' " + image,
		"processor set":          byUs + "--network front --cpuset-cpus 0 " + image,
		"anonymous volume":       byUs + "--network front -v /data " + image,
		"label":                  byUs + "--network front --label traefik.rule=hidden-value " + image,
		"shared memory":          byUs + "--network front --shm-size 1g " + image,
		"ulimits":                byUs + "--network front --ulimit nofile=1024 " + image,
		"memory reservation":     byUs + "--network front --memory-reservation 32m " + image,
		"stop timeout":           byUs + "--network front --stop-timeout 60 " + image,
		"address":                byUs + "--network front --ip 10.99.0.9 " + image,
		"terminal":               byUs + "--network front -t " + image,
		"cpu quota":              byUs + "--network front --cpu-quota 50000 " + image,
		"cpu shares":             byUs + "--network front --cpu-shares 512 " + image,
		"swap":                   byUs + "--network front --memory 64m --memory-swap 128m " + image,
		"oom score":              byUs + "--network front --oom-score-adj 500 " + image,
		"dns options":            byUs + "--network front --dns-search example.com " + image,
		"domain name":            byUs + "--network front --domainname example.com " + image,
		"cgroup parent":          byUs + "--network front --cgroup-parent /other " + image,
		"without our safeguards": "--restart unless-stopped --network front " + image,
	} {
		shown := map[string][2]string{
			"read_only":          {"read_only", "true"},
			"label":              {"unmanaged.0", "label traefik.rule"},
			"shared memory":      {"unmanaged.0", "size of the shared memory"},
			"memory reservation": {"unmanaged.0", "memory reservation"},
			"stop timeout":       {"unmanaged.0", "stop timeout"},
			"address":            {"unmanaged.0", "fixed address"},
			"terminal":           {"unmanaged.0", "terminal or open input"},
			"cpu quota":          {"unmanaged.0", "processor quota or shares"},
			"cpu shares":         {"unmanaged.0", "processor quota or shares"},
			"swap":               {"unmanaged.0", "swap"},
			"oom score":          {"unmanaged.0", "out-of-memory settings"},
			"dns options":        {"unmanaged.0", "DNS search or options"},
			"domain name":        {"unmanaged.0", "domain name"},
			"cgroup parent":      {"unmanaged.0", "parent cgroup"},
		}[name]
		steps = append(steps, resource.TestStep{
			PreConfig: func() {
				on(t, "docker tag "+image+" web:other; docker rm -f web > /dev/null; docker run -d --name web "+command+" > /dev/null")
			},
			RefreshState: true, ExpectNonEmptyPlan: name != "nothing changed" && name != "ulimits",
			Check: func(s *terraform.State) error {
				if strings.Contains(s.String(), "hidden-value") {
					return fmt.Errorf("a value of the environment or a label is in the state")
				}
				if shown[0] == "" {
					return nil
				}
				return resource.TestCheckResourceAttr("kilatera_linux_container.web", shown[0], shown[1])(s)
			},
		}, resource.TestStep{Config: config, Check: func(*terraform.State) error {
			if got := on(t, "docker inspect -f '{{.HostConfig.Privileged}} {{.HostConfig.PortBindings}} {{.HostConfig.SecurityOpt}} {{len .Mounts}} {{.HostConfig.UsernsMode}} {{.HostConfig.CgroupnsMode}} {{.HostConfig.DeviceCgroupRules}} {{.HostConfig.CpusetCpus}}' web"); got != "false map[] [no-new-privileges] 0  private []" {
				return fmt.Errorf("after the change of %s: %s", name, got)
			}
			return nil
		}})
	}
	containerSteps(t, steps...)
}

func TestAccContainerCheck(t *testing.T) {
	containerServer(t)
	var id string
	broken := map[string]string{"site.conf": "servr {}"}
	nothing := func() {
		if got := on(t, "docker ps -a --format '{{.Names}}'; ls /srv /var/lib/kilatera/containers"); got != "client\n/srv:\n\n/var/lib/kilatera/containers:" {
			t.Errorf("a refused config left something: %q", got)
		}
	}
	containerSteps(t,
		resource.TestStep{Config: sshRoot(webWith(broken, containerReload)), ExpectError: regexp.MustCompile(`(?s)unknown\s+directive\s+"servr"`)},
		resource.TestStep{PreConfig: nothing, Config: sshRoot(web("one", containerReload)), Check: resource.ComposeTestCheckFunc(served(t, "one"), anotherContainer(t, &id))},
		resource.TestStep{Config: sshRoot(webWith(broken, containerReload)), ExpectError: regexp.MustCompile(`Nothing\s+changed`)},
		resource.TestStep{Config: sshRoot(webWith(broken, containerReload+"  memory_mb = 64\n  start_first = true\n")), ExpectError: regexp.MustCompile(`Nothing\s+changed`)},
		resource.TestStep{Config: sshRoot(web("one", containerReload)), PlanOnly: true},
		resource.TestStep{Config: sshRoot(web("one", containerReload)), Check: resource.ComposeTestCheckFunc(served(t, "one"), sameContainer(t, &id))},
	)
}

func TestAccContainerReload(t *testing.T) {
	containerServer(t)
	var id string
	two := map[string]string{"site.conf": site("two"), "more.conf": "# more\n"}
	files := func(want string) resource.TestCheckFunc {
		return func(*terraform.State) error {
			if got := on(t, "ls -A /srv/web/conf.d | tr '\n' ' '; cat /srv/web/conf.d/site.conf"); got != strings.TrimSpace(want) {
				return fmt.Errorf("files: %q", got)
			}
			return nil
		}
	}
	failing := "  check  = [\"nginx\", \"-t\"]\n  reload = [\"sh\", \"-c\", \"echo broken-on-purpose; exit 3\"]\n"
	late := "  check  = [\"sh\", \"-c\", \"test ! -e /var/run/nginx.pid\"]\n  reload = [\"true\"]\n"
	containerSteps(t,
		resource.TestStep{Config: sshRoot(web("one", containerReload)), Check: anotherContainer(t, &id)},
		resource.TestStep{Config: sshRoot(webWith(two, containerReload)), Check: resource.ComposeTestCheckFunc(served(t, "two"), sameContainer(t, &id), files("more.conf site.conf "+site("two")))},
		resource.TestStep{Config: sshRoot(web("one", containerReload)), Check: resource.ComposeTestCheckFunc(served(t, "one"), sameContainer(t, &id), files("site.conf "+site("one")))},
		resource.TestStep{Config: sshRoot(webWith(two, failing)), ExpectError: regexp.MustCompile("broken-on-purpose")},
		resource.TestStep{PreConfig: func() {
			if err := files("site.conf " + site("one"))(nil); err != nil {
				t.Error("after a failed reload:", err)
			}
		}, Config: sshRoot(webWith(two, late)), ExpectError: regexp.MustCompile(`What\s+was\s+there\s+before\s+is\s+back`)},
		resource.TestStep{Config: sshRoot(web("one", containerReload)), Check: resource.ComposeTestCheckFunc(served(t, "one"), sameContainer(t, &id), files("site.conf "+site("one")))},
		resource.TestStep{Config: sshRoot(webWith(two, "")), Check: resource.ComposeTestCheckFunc(served(t, "two"), anotherContainer(t, &id))},
	)
}

func TestAccContainerUnknownFile(t *testing.T) {
	containerServer(t)
	on(t, "mkdir -p /srv/web/conf.d; echo theirs > /srv/web/conf.d/theirs.conf; echo victim > /srv/source")
	config := sshRoot(web("one", containerReload))
	containerSteps(t,
		resource.TestStep{Config: config, ExpectError: regexp.MustCompile(`no\s+plan\s+showed:\s+theirs.conf`)},
		resource.TestStep{
			PreConfig: func() {
				if got := on(t, "docker ps -a --format '{{.Names}}'; ls /srv/web/conf.d"); got != "client\ntheirs.conf" {
					t.Errorf("the refusal changed something: %q", got)
				}
				on(t, "rm /srv/web/conf.d/theirs.conf")
			},
			Config: config,
		},
		resource.TestStep{
			PreConfig: func() {
				on(t, `cd /srv/web/conf.d; echo unknown-text > extra.conf; echo x > .hidden; echo y > "with space"; ln -s /srv/source link.conf; mkdir folder; echo z > folder/z; rm site.conf; ln -s /srv/source site.conf`)
			},
			RefreshState: true, ExpectNonEmptyPlan: true,
			Check: func(s *terraform.State) error {
				state := fmt.Sprint(s.RootModule().Resources["kilatera_linux_container.web"].Primary.Attributes)
				for _, name := range []string{"extra.conf", ".hidden", "with space", "link.conf"} {
					if !strings.Contains(state, name) {
						return fmt.Errorf("%s is not in the plan", name)
					}
				}
				if strings.Contains(state, "unknown-text") || strings.Contains(state, "victim") {
					return fmt.Errorf("the text of an unknown file is in the state")
				}
				return nil
			},
		},
		resource.TestStep{Config: config, Check: resource.ComposeTestCheckFunc(served(t, "one"), func(*terraform.State) error {
			if got := on(t, "ls -A /srv/web/conf.d; cat /srv/source /srv/web/conf.d/folder/z"); got != "folder\nsite.conf\nvictim\nz" {
				return fmt.Errorf("left: %q", got)
			}
			return nil
		})},
	)
}

func TestAccContainerLinkedFolder(t *testing.T) {
	containerServer(t)
	on(t, "mkdir -p /srv/source; echo victim > /srv/source/site.conf; mkdir /srv/web; ln -s /srv/source /srv/web/conf.d")
	victim := func() {
		if got := on(t, "ls /srv/source; cat /srv/source/site.conf"); got != "site.conf\nvictim" {
			t.Errorf("something behind the link changed: %q", got)
		}
	}
	config := sshRoot(web("one", containerReload))
	containerSteps(t,
		resource.TestStep{Config: config, ExpectError: regexp.MustCompile(`symbolic\s+link`)},
		resource.TestStep{PreConfig: func() { victim(); on(t, "rm /srv/web/conf.d") }, Config: config},
		resource.TestStep{PreConfig: func() { on(t, "mv /srv/web/conf.d /srv/web/away; ln -s /srv/source /srv/web/conf.d") }, Config: config, Destroy: true, ExpectError: regexp.MustCompile(`symbolic\s+link`)},
		resource.TestStep{PreConfig: func() { victim(); on(t, "rm /srv/web/conf.d; mv /srv/web/away /srv/web/conf.d; chmod 777 /srv/web") }, Config: config, ExpectError: regexp.MustCompile(`write\s+access\s+for\s+others`)},
		resource.TestStep{PreConfig: func() { on(t, "chmod 755 /srv/web") }, Config: config},
	)
}

func TestAccContainerStopFirst(t *testing.T) {
	containerServer(t)
	var id string
	bad := "  command = [\"sh\", \"-c\", \"echo broken-on-purpose; exit 3\"]\n"
	hangs := "  command = [\"sleep\", \"1000\"]\n"
	containerSteps(t,
		resource.TestStep{Config: sshRoot(web("one", containerReload)), Check: anotherContainer(t, &id)},
		resource.TestStep{Config: sshRoot(web("two", containerReload+bad)), ExpectError: regexp.MustCompile("broken-on-purpose")},
		resource.TestStep{Config: sshRoot(web("one", containerReload)), Check: resource.ComposeTestCheckFunc(served(t, "one"), sameContainer(t, &id))},
		resource.TestStep{Config: sshRoot(web("two", containerReload+hangs)), ExpectError: regexp.MustCompile(`not\s+healthy`)},
		resource.TestStep{Config: sshRoot(web("one", containerReload)), Check: resource.ComposeTestCheckFunc(served(t, "one"), sameContainer(t, &id))},
		resource.TestStep{Config: sshRoot(web("two", containerReload+"  memory_mb = 64\n")), Check: resource.ComposeTestCheckFunc(served(t, "two"), anotherContainer(t, &id))},
		resource.TestStep{Config: sshRoot(strings.Replace(web("two", containerReload), "back  = {}", "missing = {}", 1)), ExpectError: regexp.MustCompile(`network\s+missing\s+not\s+found`)},
		resource.TestStep{Config: sshRoot(web("two", containerReload+"  mounts = { \"/x\" = { source = \"/srv/none\" } }\n")), ExpectError: regexp.MustCompile(`no\s+/srv/none\s+to\s+mount`)},
		resource.TestStep{Config: sshRoot(web("two", containerReload+"  memory_mb = 64\n")), Check: resource.ComposeTestCheckFunc(served(t, "two"), sameContainer(t, &id))},
	)
}

// startRequests sends requests to the name and the alias from several clients without a pause, until the returned function
// stops them and gives the failures.
func startRequests(t *testing.T) func() {
	t.Helper()
	const clients = 8
	on(t, fmt.Sprintf(`docker exec -d client sh -c 'rm -f /tmp/stop /tmp/sent; : > /tmp/failed
for client in $(seq %d); do (
  n=0
  while [ ! -e /tmp/stop ]; do
    for host in web www; do curl -sS -f -m 10 -o /dev/null "http://$host/" 2>> /tmp/failed || echo "$host" >> /tmp/failed; n=$((n + 1)); done
  done
  echo $n >> /tmp/sent
) & done'`, clients))
	return func() {
		t.Helper()
		if got := on(t, fmt.Sprintf(`docker exec client sh -c 'touch /tmp/stop; while [ "$(cat /tmp/sent 2> /dev/null | wc -l)" -lt %d ]; do sleep 0.1; done
sent=$(awk "{ n += \$1 } END { print n }" /tmp/sent); [ "$sent" -gt 200 ] || echo "only $sent requests"; cat /tmp/failed'`, clients)); got != "" {
			t.Errorf("requests failed: %s", got)
		}
	}
}

func TestAccContainerStartFirst(t *testing.T) {
	containerServer(t)
	var id string
	var stop func()
	beside := containerReload + "  start_first = true\n"
	hangs := "  command = [\"sleep\", \"1000\"]\n"
	var addresses <-chan string
	containerSteps(t,
		resource.TestStep{Config: sshRoot(web("one", beside)), Check: anotherContainer(t, &id)},
		resource.TestStep{
			PreConfig: func() {
				stop = startRequests(t)
				addresses = inBackground(t, `for _ in $(seq 100); do docker ps --format '{{.Names}}' | grep -qx web.kilatera-new && break; sleep 0.2; done; sleep 2
docker ps --format '{{.Names}}' | grep -cx web.kilatera-new; docker exec client nslookup www. | grep -c '^Address: '`)
			},
			Config: sshRoot(web("two", beside+hangs)), ExpectError: regexp.MustCompile(`not\s+healthy`),
		},
		resource.TestStep{
			PreConfig: func() {
				if got := <-addresses; got != "1\n1" {
					t.Errorf("containers that start, and addresses of the alias: %q", got)
				}
			},
			Config: sshRoot(web("one", beside)), Check: resource.ComposeTestCheckFunc(served(t, "one"), sameContainer(t, &id)),
		},
		resource.TestStep{Config: sshRoot(web("two", beside+"  memory_mb = 64\n")), Check: resource.ComposeTestCheckFunc(anotherContainer(t, &id), served(t, "two"))},
		resource.TestStep{Config: sshRoot(web("three", beside+"  memory_mb = 65\n")), Check: resource.ComposeTestCheckFunc(anotherContainer(t, &id), served(t, "three"))},
		resource.TestStep{Config: sshRoot(web("four", beside+"  memory_mb = 65\n")), Check: resource.ComposeTestCheckFunc(sameContainer(t, &id), served(t, "four"), func(*terraform.State) error {
			stop()
			return nil
		})},
	)
}

// inBackground runs a script in the test server while Terraform works.
func inBackground(t *testing.T, script string) <-chan string {
	answer, done := make(chan string, 1), make(chan struct{})
	t.Cleanup(func() { <-done })
	go func() {
		defer close(done)
		out, err := newRemote("", []string{"docker", "exec", "-i", os.Getenv("KILATERA_TEST_CONTAINER")}, false).run(context.Background(), "", script)
		if err != nil {
			t.Error(err)
		}
		answer <- strings.TrimSpace(out)
	}()
	return answer
}

// killWhen kills the script of the apply, as a server that loses its power does, when the condition is true.
func killWhen(t *testing.T, condition string) {
	inBackground(t, `for _ in $(seq 300); do if `+condition+`; then pkill -9 -f 'kilatera-chec[k]'; exit; fi; sleep 0.1; done`)
}

func TestAccContainerInterrupted(t *testing.T) {
	const hangs = "  command = [\"sleep\", \"1000\"]\n"
	const newRuns = `docker ps --format '{{.Names}}' | grep -qx web.kilatera-new`
	killed := regexp.MustCompile(`(?i)exit\s+status|killed`)
	for _, c := range []struct {
		name, first, broken, when string
	}{
		{"start_first", "  start_first = true\n", "  start_first = true\n" + hangs, newRuns},
		{"stop first", "", hangs, `docker ps --format '{{.Names}}' | grep -qx web && docker ps -a --format '{{.Names}}' | grep -qx web.kilatera-old`},
		{"reload", "", "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			containerServer(t)
			var id string
			broken := web("two", containerReload+c.broken)
			if c.name == "reload" {
				broken = web("two", "  check = [\"nginx\", \"-t\"]\n  reload = [\"sleep\", \"1000\"]\n")
				c.when = `docker ps -q --filter name='^web$' | xargs -r docker top | grep -q 'sleep 1000'`
			}
			containerSteps(t,
				resource.TestStep{Config: sshRoot(web("one", containerReload+c.first)), Check: anotherContainer(t, &id)},
				resource.TestStep{PreConfig: func() { killWhen(t, c.when) }, Config: sshRoot(broken), ExpectError: killed},
				resource.TestStep{RefreshState: true, ExpectNonEmptyPlan: true},
				// The next apply is also wrong, so the old container and files have to come back first.
				resource.TestStep{Config: sshRoot(webWith(map[string]string{"site.conf": "servr {}"}, containerReload+c.first)), ExpectError: regexp.MustCompile("servr")},
				resource.TestStep{
					PreConfig: func() {
						if err := resource.ComposeTestCheckFunc(served(t, "one"), sameContainer(t, &id))(nil); err != nil {
							t.Error(err)
						}
					},
					Config: sshRoot(web("three", containerReload+c.first)), Check: resource.ComposeTestCheckFunc(served(t, "three"), sameContainer(t, &id)),
				},
			)
		})
	}
	t.Run("create", func(t *testing.T) {
		containerServer(t)
		containerSteps(t,
			resource.TestStep{PreConfig: func() { killWhen(t, newRuns) }, Config: sshRoot(web("one", containerReload+hangs)), ExpectError: killed},
			resource.TestStep{Config: sshRoot(webWith(map[string]string{"other.conf": site("two")}, containerReload)), Check: resource.ComposeTestCheckFunc(served(t, "two"), func(*terraform.State) error {
				if got := on(t, "ls /srv/web/conf.d"); got != "other.conf" {
					return fmt.Errorf("files: %s", got)
				}
				return nil
			})},
		)
	})
	// The old one is waste here: the new one was proven before the script died.
	t.Run("before the old one goes", func(t *testing.T) {
		containerServer(t)
		var id string
		config := sshRoot(web("one", containerReload+"  start_first = true\n"))
		containerSteps(t,
			resource.TestStep{Config: config, Check: anotherContainer(t, &id)},
			resource.TestStep{PreConfig: func() {
				on(t, "docker run -d --name web.kilatera-old --network front "+os.Getenv("KILATERA_TEST_IMAGE"))
			}, RefreshState: true, ExpectNonEmptyPlan: true},
			resource.TestStep{Config: config, Check: resource.ComposeTestCheckFunc(served(t, "one"), sameContainer(t, &id))},
		)
	})
}

// dropWhen ends the SSH connection, and leaves the script on the server alone.
func dropWhen(t *testing.T, condition string) {
	inBackground(t, `for _ in $(seq 300); do if `+condition+`; then pkill -9 sshd-session; exit; fi; sleep 0.1; done`)
}

func TestAccContainerDroppedConnection(t *testing.T) {
	containerServer(t)
	var id string
	const newRuns = `docker ps --format '{{.Names}}' | grep -qx web.kilatera-new`
	const oldStopped = `docker ps -a --format '{{.Names}}' | grep -qx web.kilatera-old`
	dropped := regexp.MustCompile(`exit\s+status\s+255`)
	// The health check is slow, so the connection drops while the script waits for it.
	slow := func(config string) string {
		return sshRoot(strings.Replace(config, `["wget"`, `["sh", "-c", "sleep 3; wget \"$@\"", "wget"`, 1))
	}
	containerSteps(t,
		resource.TestStep{PreConfig: func() { dropWhen(t, newRuns) }, Config: slow(web("one", containerReload)), ExpectError: dropped},
		// The script made the container without anybody listening, and a changed configuration may take it over.
		resource.TestStep{Config: sshRoot(webWith(map[string]string{"other.conf": site("two")}, containerReload)), Check: resource.ComposeTestCheckFunc(served(t, "two"), anotherContainer(t, &id))},
		resource.TestStep{PreConfig: func() { dropWhen(t, oldStopped) }, Config: slow(web("one", containerReload+"  memory_mb = 64\n")), ExpectError: dropped},
		resource.TestStep{Config: slow(web("one", containerReload+"  memory_mb = 64\n")), Check: resource.ComposeTestCheckFunc(served(t, "one"), anotherContainer(t, &id))},
	)
}

func TestAccContainerImport(t *testing.T) {
	containerServer(t)
	var id string
	var stop func()
	on(t, `mkdir -p /srv/web/conf.d; printf '%s' '`+site("one")+`' > /srv/web/conf.d/site.conf
cat > /tmp/compose.yml <<Y
name: theirs
services:
  www:
    container_name: web
    image: `+os.Getenv("KILATERA_TEST_IMAGE")+`
    restart: unless-stopped
    environment: { TOKEN: hidden-value }
    volumes: ["/srv/web/conf.d:/etc/nginx/conf.d:ro"]
    networks: [front]
networks: { front: { external: true } }
Y
docker compose -f /tmp/compose.yml up -d --quiet-pull 2> /dev/null`)
	config := sshRoot(web("one", containerReload+"  start_first = true\n"))
	untouched := func() {
		if id != "" && containerID(t, "web") != id {
			t.Error("the container changed before the apply")
		}
		id = containerID(t, "web")
	}
	containerSteps(t,
		resource.TestStep{PreConfig: untouched, Config: config, ExpectError: regexp.MustCompile(`(?s)did\s+not\s+make.*terraform\s+import`)},
		resource.TestStep{
			PreConfig: untouched, Config: config, ResourceName: "kilatera_linux_container.web", ImportState: true, ImportStateId: "web", ImportStatePersist: true,
			ImportStateVerify: false,
		},
		resource.TestStep{
			PreConfig: func() { untouched(); stop = startRequests(t) }, Config: config,
			ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("kilatera_linux_container.web", plancheck.ResourceActionUpdate)}},
			Check: resource.ComposeTestCheckFunc(served(t, "one"), anotherContainer(t, &id), func(s *terraform.State) error {
				stop()
				if got := on(t, "docker inspect web"); strings.Contains(got, "hidden-value") || strings.Contains(got, "com.docker.compose") {
					return fmt.Errorf("something of Compose is left")
				}
				if strings.Contains(s.String(), "hidden-value") {
					return fmt.Errorf("a value of the environment is in the state")
				}
				return nil
			}),
		},
		resource.TestStep{
			ResourceName: "kilatera_linux_container.web", ImportState: true, ImportStateId: "web", ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "name",
			ImportStateVerifyIgnore: []string{"config", "mounts", "check", "reload", "start_first", "wait_seconds"},
		},
	)
}

// A container on the network of the server, or of another container, must not turn connections away there.
func TestAccContainerImportSharedNetwork(t *testing.T) {
	for _, network := range []string{"host", "container:client"} {
		t.Run(network, func(t *testing.T) {
			containerServer(t)
			const firewalls = `iptables -S INPUT; nsenter -t "$(docker inspect -f '{{.State.Pid}}' client)" -n iptables -S INPUT`
			before := on(t, "docker run -d --name web --network "+network+" "+os.Getenv("KILATERA_TEST_IMAGE")+" > /dev/null; "+firewalls)
			config := sshRoot(web("one", containerReload+"  start_first = true\n"))
			containerSteps(t,
				resource.TestStep{Config: config, ResourceName: "kilatera_linux_container.web", ImportState: true, ImportStateId: "web", ImportStatePersist: true},
				resource.TestStep{Config: config, Check: resource.ComposeTestCheckFunc(served(t, "one"), func(*terraform.State) error {
					if got := on(t, firewalls); got != before {
						return fmt.Errorf("the firewall changed: %s", got)
					}
					return nil
				})},
			)
		})
	}
}

func TestAccContainerDestroy(t *testing.T) {
	containerServer(t)
	on(t, "mkdir -p /srv/source; echo data > /srv/source/f")
	more := `  mounts = { "/source" = { source = "/srv/source", read_only = false } }
`
	two := strings.Replace(web("one", containerReload+more), "config = {", `config = {
    "/etc/more" = { directory = "/srv/web/more", files = { "a" = "a" } }`, 1)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{Config: sshRoot(two)},
			// A folder that leaves the configuration goes too.
			{Config: sshRoot(web("one", containerReload+more)), Check: func(*terraform.State) error {
				if got := on(t, "ls /srv/web"); got != "conf.d" {
					return fmt.Errorf("left: %s", got)
				}
				on(t, "docker volume create precious; echo theirs > /srv/web/conf.d/theirs")
				return nil
			}, ExpectNonEmptyPlan: true},
		},
		CheckDestroy: func(*terraform.State) error {
			got := on(t, "docker ps -a --format '{{.Names}}'; ls /srv/web/conf.d; cat /srv/source/f; docker volume ls -q; docker image inspect -f ok "+os.Getenv("KILATERA_TEST_IMAGE")+"; ls /var/lib/kilatera/containers")
			if got != "client\ntheirs\ndata\nprecious\nok" {
				return fmt.Errorf("left after destroy: %q", got)
			}
			return nil
		},
	})
}

func TestContainerRefusesWrongSettings(t *testing.T) {
	t.Setenv("TF_ACC", "1")
	const start = "provider \"kilatera\" { command = [\"false\"] }\nresource \"kilatera_linux_container\" \"x\" {\n  name = \"xx\"\n  image = \"nginx\"\n"
	for wrong, message := range map[string]string{
		"networks = { host = {} }":                                                                              "networks",
		"networks = { bridge = { aliases = [\"a\"] } }":                                                         "bridge",
		"networks = { web = { aliases = [\"a b\"] } }":                                                          "a b",
		"mounts = { \"data\" = { source = \"/srv\" } }":                                                         "absolute path",
		"mounts = { \"/data/../x\" = { source = \"/srv\" } }":                                                   "absolute path",
		"config = { \"/data/./x\" = { directory = \"/b\", files = {} } }":                                       "absolute path",
		"mounts = { \"/data\" = { source = \"volume\" } }":                                                      "absolute path",
		"config = { \"/a\" = { directory = \"/b\", files = { \"../c\" = \"\" } } }":                             "file name",
		"config = { \"/a\" = { directory = \"/b\", files = {} }, \"/c\" = { directory = \"/b\", files = {} } }": "one folder",
		"config = { \"/a\" = { directory = \"/b\", files = {} } }\n mounts = { \"/a\" = { source = \"/b\" } }":  "both",
		"healthcheck = { command = [] }":                                                                        "command",
		"restart = \"sometimes\"":                                                                               "restart",
		"memory_mb = 0":                                                                                         "at least",
		"cpus = 0":                                                                                              "at least",
		"cap_drop = [\"net raw\"]":                                                                              "net raw",
		"reload = [\"true\"]":                                                                                   "config",
	} {
		t.Run(wrong, func(t *testing.T) {
			if os.Getenv("TF_ACC_TERRAFORM_PATH") == "" {
				t.Skip("needs the server of tests/run.sh")
			}
			resource.Test(t, resource.TestCase{ProtoV6ProviderFactories: factories, Steps: []resource.TestStep{
				{Config: start + "  " + wrong + "\n}\n", PlanOnly: true, ExpectError: regexp.MustCompile("(?s)" + strings.ReplaceAll(message, " ", `\s+`))},
			}})
		})
	}
}

func TestAccContainerImportEditedFile(t *testing.T) {
	containerServer(t)
	on(t, `mkdir -p /srv/web/conf.d; echo "# by hand" > /srv/web/conf.d/site.conf
docker run -d --name web --network front -v /srv/web/conf.d:/etc/nginx/conf.d:ro `+os.Getenv("KILATERA_TEST_IMAGE")+` > /dev/null`)
	id := containerID(t, "web")
	config := sshRoot(web("one", containerReload))
	containerSteps(t,
		resource.TestStep{Config: config, ResourceName: "kilatera_linux_container.web", ImportState: true, ImportStateId: "web", ImportStatePersist: true},
		resource.TestStep{Config: config, ExpectError: regexp.MustCompile(`no\s+plan\s+showed\s+them:\s+/srv/web/conf.d/site.conf`)},
		resource.TestStep{
			PreConfig: func() {
				if got := on(t, "cat /srv/web/conf.d/site.conf; ls /var/lib/kilatera/containers"); got != "# by hand" || containerID(t, "web") != id {
					t.Errorf("the refusal changed something: %q", got)
				}
				on(t, "printf '%s' '"+site("one")+"' > /srv/web/conf.d/site.conf")
			},
			Config: config, Check: served(t, "one"),
		},
	)
}

// planHides wants a plan without the text, which still shows that the command is another one.
type planHides string

func (secret planHides) CheckPlan(_ context.Context, req plancheck.CheckPlanRequest, resp *plancheck.CheckPlanResponse) {
	plan, err := json.Marshal(req.Plan)
	if err != nil {
		resp.Error = err
	} else if strings.Contains(string(plan), string(secret)) {
		resp.Error = fmt.Errorf("%s is in the plan", secret)
	} else if !strings.Contains(string(plan), "Terraform did not make this command") {
		resp.Error = fmt.Errorf("the plan does not show the other command")
	}
}

func TestAccContainerImportCommand(t *testing.T) {
	image := os.Getenv("KILATERA_TEST_IMAGE")
	with := func(command string) string {
		return sshRoot(fmt.Sprintf("resource \"kilatera_linux_container\" \"web\" {\n  name = \"web\"\n  image = %q\n  networks = { front = {} }\n%s}\n", image, command))
	}
	for _, c := range []struct {
		name, run, config string
		kept              bool
	}{
		{"another command", image + " sh -c 'sleep 100000' hidden-value", with(""), false},
		{"a command with another value", image + " sh -c 'sleep 100000' hidden-value", with("  command = [\"sh\", \"-c\", \"sleep 100000\", \"other-value\"]\n"), false},
		{"a command that the configuration has", image + " sleep 100000", with("  command = [\"sleep\", \"100000\"]\n"), true},
	} {
		t.Run(c.name, func(t *testing.T) {
			containerServer(t)
			on(t, "docker run -d --name web "+byUs+"--network front "+c.run+" > /dev/null")
			id := containerID(t, "web")
			containerSteps(t,
				resource.TestStep{Config: c.config, ResourceName: "kilatera_linux_container.web", ImportState: true, ImportStateId: "web", ImportStatePersist: true},
				resource.TestStep{
					Config:           c.config,
					ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{planHides("hidden-value")}},
					Check: func(s *terraform.State) error {
						if strings.Contains(s.String(), "hidden-value") {
							return fmt.Errorf("the command is in the state")
						}
						if kept := containerID(t, "web") == id; kept != c.kept {
							return fmt.Errorf("kept the container: %t", kept)
						}
						return nil
					},
				},
			)
		})
	}
}

// Docker deletes such a container when it stops, so it could not come back.
func TestAccContainerRemovedWhenItStops(t *testing.T) {
	containerServer(t)
	on(t, "docker run -d --rm --name web --network front "+os.Getenv("KILATERA_TEST_IMAGE")+" > /dev/null")
	id := containerID(t, "web")
	config := sshRoot(web("one", containerReload))
	containerSteps(t,
		resource.TestStep{Config: config, ResourceName: "kilatera_linux_container.web", ImportState: true, ImportStateId: "web", ImportStatePersist: true},
		resource.TestStep{Config: config, ExpectError: regexp.MustCompile(`docker\s+run\s+--rm`)},
		resource.TestStep{
			PreConfig: func() {
				if got := on(t, "docker inspect -f '{{.Id}} {{.State.Status}}' web; ls /srv"); got != id+" running" {
					t.Errorf("the refusal changed something: %q", got)
				}
				on(t, "docker rm -f web > /dev/null")
			},
			Config: config, Check: served(t, "one"),
		},
	)
}

// A volume that the image asks for is no setting, but a replacement leaves its data behind.
func TestAccContainerReplacementWarns(t *testing.T) {
	containerServer(t)
	const config = "resource \"kilatera_linux_container\" \"web\" {\n  name = \"web\"\n  image = \"web:volume\"\n  command = [\"sleep\", \"100000\"]\n}\n"
	on(t, "docker commit --change 'VOLUME /data/' --change 'ENTRYPOINT [\"env\"]' client web:volume > /dev/null")
	containerSteps(t, resource.TestStep{Config: sshRoot(config), Check: func(*terraform.State) error {
		ctx := context.Background()
		server, err := factories["kilatera"]()
		if err != nil {
			return err
		}
		schemas, err := server.GetProviderSchema(ctx, &tfprotov6.GetProviderSchemaRequest{})
		if err != nil {
			return err
		}
		command := stringList("docker", "exec", "-i", os.Getenv("KILATERA_TEST_CONTAINER"))
		if _, err := server.ConfigureProvider(ctx, &tfprotov6.ConfigureProviderRequest{Config: object(t, schemas.Provider.ValueType(), map[string]any{"command": command})}); err != nil {
			return err
		}
		typ := schemas.ResourceSchemas["kilatera_linux_container"].ValueType()
		plan := func(prior *tfprotov6.DynamicValue, memory any) (*tfprotov6.DynamicValue, string) {
			wanted := object(t, typ, map[string]any{"name": "web", "image": "web:volume", "command": stringList("sleep", "100000"), "memory_mb": memory})
			resp, err := server.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{TypeName: "kilatera_linux_container", PriorState: prior, Config: wanted, ProposedNewState: wanted})
			if err != nil {
				t.Fatal(err)
			}
			var said strings.Builder
			for _, d := range resp.Diagnostics {
				said.WriteString(d.Severity.String() + " " + d.Detail)
			}
			return resp.PlannedState, said.String()
		}
		state, said := plan(object(t, typ, nil), nil)
		if said != "" {
			return fmt.Errorf("a new container: %s", said)
		}
		if _, said = plan(state, nil); said != "" {
			return fmt.Errorf("without a change: %s", said)
		}
		volume := on(t, "docker inspect -f '{{(index .Mounts 0).Name}}' web")
		if _, said = plan(state, 64); !strings.HasPrefix(said, "WARNING") || !strings.Contains(said, "/data (volume "+volume+")") {
			return fmt.Errorf("with another limit: %q", said)
		}
		on(t, "docker rm -f web > /dev/null; docker run -d --name web "+byUs+"--network none --ulimit nofile=1024 web:volume sleep 100000 > /dev/null")
		if _, said = plan(state, 64); !strings.Contains(said, "does not need another value: nofile.") {
			return fmt.Errorf("with ulimits: %q", said)
		}
		return nil
	}})
}

func TestAccContainerTwoAppliesAtOnce(t *testing.T) {
	containerServer(t)
	image := os.Getenv("KILATERA_TEST_IMAGE")
	prepare := func(token, text string) {
		if err := containerAction(t, "/usr/bin", "folder 0 /srv/web/conf.d\nfile 0 site.conf "+encode(text)+"\n", "prepare", "web", token, image); err != nil {
			t.Fatal(err)
		}
	}
	replace := func(token string) error {
		return containerAction(t, "/usr/bin", "", "replace", "web", token, "", "first", "60", "", "", "", "--network", "front", image)
	}
	prepare("first", "# one")
	prepare("second", "# two")
	if err := replace("first"); err == nil || !strings.Contains(err.Error(), "Another apply") || strings.Contains(err.Error(), "is back") {
		t.Errorf("the first apply: %v", err)
	}
	if got := on(t, "docker ps -a --format '{{.Names}}'; ls -A /srv/web 2> /dev/null || true"); got != "client" {
		t.Errorf("the first apply left: %s", got)
	}
	if err := replace("second"); err != nil {
		t.Errorf("the second apply: %v", err)
	}
	if got := on(t, "cat /srv/web/conf.d/site.conf"); got != "# two" {
		t.Errorf("files: %s", got)
	}
	prepare("third", "# three")
	prepare("fourth", "# four")
	err := containerAction(t, "/usr/bin", "", "reload", "web", "third", containerID(t, "web"), "0", "true")
	if got := on(t, "cat /srv/web/conf.d/site.conf"); err == nil || !strings.Contains(err.Error(), "Another apply") || got != "# two" {
		t.Errorf("a reload of the third apply: %v, files: %s", err, got)
	}
}

// containerAction runs one action of the script, with the programs of first before the others.
func containerAction(t *testing.T, first, stdin string, args ...string) error {
	t.Helper()
	path := "PATH=" + first + ":/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
	_, err := newRemote("", []string{"docker", "exec", "-i", "-e", path, os.Getenv("KILATERA_TEST_CONTAINER")}, false).run(t.Context(), stdin, containerScript, args...)
	return err
}

func TestAccContainerOldOneStopsItself(t *testing.T) {
	containerServer(t)
	image := os.Getenv("KILATERA_TEST_IMAGE")
	on(t, `docker run -d --name web --network front `+image+` > /dev/null; mkdir -p /srv/source
real=$(command -v docker)
printf '#!/bin/sh\ncase "$*" in *State.Pid*) echo 4194304 ;; *) exec %s "$@" ;; esac\n' "$real" > /srv/source/docker; chmod +x /srv/source/docker`)
	old := containerID(t, "web")
	if err := containerAction(t, "/usr/bin", "", "prepare", "web", "token", image); err != nil {
		t.Fatal(err)
	}
	if err := containerAction(t, "/srv/source", "", "replace", "web", "token", old, "beside", "60", "", "", "", "--network", "front", image); err != nil {
		t.Error(err)
	}
	if got := on(t, "docker ps -a --format '{{.Names}}' | sort | tr '\n' ' '"); got != "client web" || containerID(t, "web") == old {
		t.Errorf("left: %s", got)
	}
}
