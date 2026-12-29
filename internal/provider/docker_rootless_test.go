package provider

import (
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func expectOn(t *testing.T, script, want string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := on(t, script); got != want {
			return fmt.Errorf("%s: got %q, want %q", script, got, want)
		}
		return nil
	}
}

func rootless(user, more string) string {
	return fmt.Sprintf("resource \"kilatera_docker_rootless\" \"r\" {\n  user = %q\n  %s\n}\n", user, more)
}

const (
	rootlessDocker = `export DOCKER_HOST=unix:///run/user/$(id -u apps)/docker.sock; `
	rootDocker     = `export DOCKER_HOST=unix:///var/run/docker.sock; `
)

// direct goes through docker exec, because the port of ssh changes when the test server restarts.
func direct(config string) string {
	return fmt.Sprintf("provider \"kilatera\" { command = [\"docker\", \"exec\", \"-i\", %q] }\n", os.Getenv("KILATERA_TEST_CONTAINER")) + config
}

// load copies the test image into a daemon of the test server.
func load(t *testing.T, daemon string) {
	t.Helper()
	cmd := exec.Command("sh", "-c", `docker save "$1" | docker exec -i "$2" sh -c "$3 docker load -q > /dev/null; docker tag ${1##*@} $4"`,
		"sh", os.Getenv("KILATERA_TEST_IMAGE_FROM"), os.Getenv("KILATERA_TEST_CONTAINER"), daemon, os.Getenv("KILATERA_TEST_IMAGE"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}

func TestAccDockerRootless(t *testing.T) {
	container := os.Getenv("KILATERA_TEST_CONTAINER")
	expect := func(script, want string) resource.TestCheckFunc { return expectOn(t, script, want) }
	rootOff := expect(`systemctl is-active docker.service docker.socket containerd.service || true; [ -e /var/run/docker.sock ] || echo gone`, "inactive\ninactive\ninactive\ngone")
	limits := expect(`cat /sys/fs/cgroup/user.slice/user-$(id -u apps).slice/memory.max`, "1073741824")
	probe := expect(rootlessDocker+`for i in $(seq 30); do docker ps --format '{{.Names}}' 2> /dev/null | grep -x probe && break; sleep 1; done`, "probe")
	limited := rootless("apps", `memory_max = "1G"`)
	off := rootless("apps", "memory_max = \"1G\"\n  disable_rootful = true")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		CheckDestroy: func(s *terraform.State) error {
			return expect(rootlessDocker+`docker info > /dev/null 2>&1 || echo stopped; id -nu apps; [ -d /home/apps/.local/share/docker ] && echo data; ls /var/lib/systemd/linger`, "stopped\napps\ndata")(s)
		},
		Steps: []resource.TestStep{
			{Config: sshSudo(rootless("boss", "")), ExpectError: regexp.MustCompile("in the group sudo")},
			{Config: sshSudo(rootless("helper", "")), ExpectError: regexp.MustCompile("sudo gives it some")},
			{Config: sshSudo(rootless("daemon", "")), ExpectError: regexp.MustCompile("is a system account")},
			{PreConfig: func() { on(t, "useradd -m bare; sed -i /^bare:/d /etc/subuid") }, Config: sshSudo(rootless("bare", "")), ExpectError: regexp.MustCompile("no range in /etc/subuid")},
			{
				PreConfig: func() { on(t, "mv /run/systemd/system /run/systemd/away") },
				Config:    sshSudo(rootless("apps", "")), ExpectError: regexp.MustCompile("does not run systemd"),
			},
			{
				PreConfig: func() {
					on(t, `mv /run/systemd/away /run/systemd/system
mkdir -p /tmp/p/DEBIAN; printf 'Package: docker.io\nVersion: 1\nArchitecture: all\nMaintainer: test\nDescription: test\n' > /tmp/p/DEBIAN/control
dpkg-deb -b /tmp/p /tmp/p.deb; dpkg -i /tmp/p.deb`)
				},
				Config: sshSudo(rootless("apps", "")), ExpectError: regexp.MustCompile("docker.io is in the way"),
			},
			{PreConfig: func() { on(t, "dpkg -P docker.io") }, Config: sshSudo(rootless("apps", `memory_max = "lots"`)), ExpectError: regexp.MustCompile("a size such as")},
			{
				PreConfig: func() {
					if on(t, "command -v docker || true; id apps 2> /dev/null || true") != "" {
						t.Fatal("a refused apply changed the server")
					}
				},
				Config: sshSudo(limited),
				Check: resource.ComposeTestCheckFunc(rootOff, limits,
					expect(rootlessDocker+`docker info -f '{{.SecurityOptions}} {{.CgroupDriver}}' | grep -o -e 'name=rootless' -e systemd`, "name=rootless\nsystemd"),
					expect(`getent passwd apps | cut -d: -f7; id -nG apps; passwd -S apps | cut -d' ' -f2`, "/usr/sbin/nologin\napps\nL"),
					func(s *terraform.State) error {
						return resource.ComposeTestCheckFunc(
							resource.TestCheckResourceAttr("kilatera_docker_rootless.r", "subuid_start", on(t, "sed -n 's/^apps:\\([0-9]*\\):.*/\\1/p' /etc/subuid")),
							resource.TestCheckResourceAttr("kilatera_docker_rootless.r", "subgid_start", on(t, "sed -n 's/^apps:\\([0-9]*\\):.*/\\1/p' /etc/subgid")))(s)
					},
					resource.TestMatchResourceAttr("kilatera_docker_rootless.r", "docker_host", regexp.MustCompile(`^unix:///run/user/[0-9]+/docker\.sock$`))),
			},
			{ResourceName: "kilatera_docker_rootless.r", ImportState: true, ImportStateId: "apps", ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "user"},
			{
				PreConfig: func() {
					load(t, rootlessDocker)
					on(t, rootlessDocker+`docker run -d --init --name probe --cpus 0.5 --restart unless-stopped `+os.Getenv("KILATERA_TEST_IMAGE")+` sleep 100000`)
					on(t, `sed -i s/1G/2G/ /etc/systemd/system/user-*.slice.d/kilatera.conf; loginctl disable-linger apps`)
				},
				Config: sshSudo(limited),
				Check: resource.ComposeTestCheckFunc(limits, probe,
					expect(rootlessDocker+`test "$(ps -o uid= -p "$(docker inspect -f '{{.State.Pid}}' probe)")" -ne 0 && echo unprivileged`, "unprivileged"),
					expect(rootlessDocker+`docker exec probe cat /sys/fs/cgroup/cpu.max`, "50000 100000")),
			},
			{
				PreConfig: func() {
					if out, err := exec.Command("docker", "restart", container).CombinedOutput(); err != nil {
						t.Fatalf("%v: %s", err, out)
					}
					if err := probe(nil); err != nil {
						t.Fatalf("after a reboot: %v", err)
					}
				},
				Config: direct(limited), PlanOnly: true,
			},
			{
				PreConfig: func() {
					on(t, "systemctl start docker.service")
					load(t, rootDocker)
					on(t, rootDocker+`docker run -d --init --name old `+os.Getenv("KILATERA_TEST_IMAGE")+` sleep 100000`)
				},
				Config: direct(off), ExpectError: regexp.MustCompile("still has containers"),
			},
			{Config: direct(limited), Check: expect(rootDocker+`docker ps --format '{{.Names}}'`, "old")},
			{PreConfig: func() { on(t, rootDocker+"docker rm -f old") }, Config: direct(off), Check: resource.ComposeTestCheckFunc(rootOff, probe)},
			{PreConfig: func() { on(t, "systemctl start docker.service") }, Config: direct(off), Check: rootOff},
			{Config: direct(off), Destroy: true},
			{Config: direct(off), Check: expect(rootlessDocker+`docker ps -a --format '{{.Names}}'`, "probe")},
		},
	})
}

func TestAccDockerRootlessStack(t *testing.T) {
	const count = `docker ps -q --filter label=com.docker.compose.project=stack | wc -l`
	hosted := func(host string) string {
		return direct(rootless("apps", "") + strings.Replace(stack("sleep 1000"), "wait_seconds", "docker_host  = "+host+"\n  wait_seconds", 1))
	}
	config := hosted("kilatera_docker_rootless.r.docker_host")
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		CheckDestroy:             expectOn(t, rootDocker+`docker ps -aq; ls /srv`, ""),
		Steps: []resource.TestStep{
			{Config: hosted(`"tcp://10.0.0.1:2375"`), ExpectError: regexp.MustCompile("must be a socket")},
			{Config: direct(rootless("apps", ""))},
			{PreConfig: func() { load(t, rootlessDocker) }, Config: config, Check: expectOn(t, rootlessDocker+count, "1")},
			{PreConfig: func() { on(t, rootlessDocker+"cd /srv/stack && docker compose stop -t 1 2> /dev/null") }, Config: config, Check: expectOn(t, rootlessDocker+count, "1")},
			{
				PreConfig: func() {
					on(t, `u=$(id -u apps); cd /; runuser -u apps -- env XDG_RUNTIME_DIR=/run/user/$u systemctl --user disable --now docker.service 2> /dev/null
rm /home/apps/.config/systemd/user/docker.service`)
				},
				Config: config, Check: expectOn(t, rootlessDocker+count, "1"),
			},
			{
				PreConfig: func() { on(t, "systemctl start docker.service"); load(t, rootDocker) },
				Config:    hosted(`"unix:///var/run/docker.sock"`),
				Check:     resource.ComposeTestCheckFunc(expectOn(t, rootDocker+count, "1"), expectOn(t, rootlessDocker+`docker ps -aq --filter label=com.docker.compose.project=stack | wc -l`, "0")),
			},
		},
	})
}
