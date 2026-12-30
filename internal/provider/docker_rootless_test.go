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

func loadImage(t *testing.T, daemon string) {
	t.Helper()
	cmd := exec.Command("sh", "-c", `docker save "$1" | docker exec -i "$2" sh -euc "$3"' loaded="$(docker load -q)"; docker tag "${loaded##* }" "$0"' "$4"`,
		"sh", os.Getenv("KILATERA_TEST_IMAGE_FROM"), os.Getenv("KILATERA_TEST_CONTAINER"), daemon, os.Getenv("KILATERA_TEST_IMAGE"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}

// It runs before TestAccDockerRootless, because it needs a server without Docker.
func TestAccDockerRootlessRefuses(t *testing.T) {
	for _, c := range []struct{ name, before, user, reason, after string }{
		{"containerd of Ubuntu", `mkdir -p /tmp/c/DEBIAN; printf 'Package: containerd\nVersion: 1\nArchitecture: all\nMaintainer: test\nDescription: test\n' > /tmp/c/DEBIAN/control
dpkg-deb -b /tmp/c /tmp/c.deb; dpkg -i /tmp/c.deb`, "apps", `containerd is in the way`, `dpkg -s containerd > /dev/null; dpkg -P containerd`},
		{"a group as strong as root", `groupadd lxd; useradd -m -G lxd vm`, "vm", `in the group lxd`, `userdel -r vm 2> /dev/null; groupdel lxd`},
		{"the group docker", `groupadd docker; useradd -m -G docker dock`, "dock", `in the group docker`, `userdel -r dock 2> /dev/null; groupdel docker`},
		{"Docker from elsewhere", `: > /var/lib/kilatera-docker-rootless.installing; printf '[Service]\nExecStart=/bin/sleep infinity\n' > /etc/systemd/system/docker.service; systemctl daemon-reload; systemctl start docker.service`,
			"apps", `not\s+from\s+the\s+package\s+docker-ce`, `rm /var/lib/kilatera-docker-rootless.installing; systemctl is-active docker.service; systemctl stop docker.service; rm /etc/systemd/system/docker.service; systemctl daemon-reload`},
	} {
		t.Run(c.name, func(t *testing.T) {
			on(t, c.before)
			t.Cleanup(func() { on(t, c.after) })
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories,
				Steps:                    []resource.TestStep{{Config: sshSudo(rootless(c.user, "")), ExpectError: regexp.MustCompile(c.reason)}},
			})
		})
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
					on(t, `echo 'DPkg::Pre-Invoke {"! [ -e /var/lib/kilatera-docker-rootless.installing ] || exit 1";};' > /etc/apt/apt.conf.d/99break`)
				},
				Config: sshSudo(limited), ExpectError: regexp.MustCompile("Pre-Invoke"),
			},
			{
				PreConfig: func() {
					if on(t, "ls /var/lib/kilatera-docker-rootless.installing 2> /dev/null || true") != "" {
						t.Fatal("the mark of an installation stayed, but nothing was installed")
					}
					on(t, `echo 'DPkg::Post-Invoke {"! dpkg -s docker-ce-rootless-extras > /dev/null 2>&1 || exit 1";};' > /etc/apt/apt.conf.d/99break`)
				},
				Config: sshSudo(limited), ExpectError: regexp.MustCompile("Post-Invoke"),
			},
			{
				PreConfig: func() { on(t, "rm /etc/apt/apt.conf.d/99break; systemctl is-active docker.service") },
				Config:    sshSudo(limited),
				Check: resource.ComposeTestCheckFunc(rootOff, limits,
					expect(`find $(find /run -maxdepth 1 -type d -perm /022) -maxdepth 1 -name 'kilatera*'`, ""),
					expect(`stat -c %a /run/kilatera-docker-rootless.lock`, "600"),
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
					loadImage(t, rootlessDocker)
					on(t, rootlessDocker+`docker run -d --init --name probe --cpus 0.5 --restart unless-stopped `+os.Getenv("KILATERA_TEST_IMAGE")+` sleep 100000`)
					on(t, `sed -i s/1G/2G/ /etc/systemd/system/user-*.slice.d/kilatera.conf; systemctl daemon-reload; loginctl disable-linger apps`)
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
					on(t, `mkdir -p /etc/docker; echo '{"broken' > /etc/docker/daemon.json; systemctl start docker.socket`)
				},
				Config: direct(off), ExpectError: regexp.MustCompile(`root\s+daemon\s+does\s+not\s+answer`),
			},
			{
				PreConfig: func() {
					on(t, "rm /etc/docker/daemon.json; systemctl stop docker.socket docker.service; systemctl reset-failed docker.socket docker.service; systemctl start docker.service")
					loadImage(t, rootDocker)
					on(t, rootDocker+`docker run -d --init --name old `+os.Getenv("KILATERA_TEST_IMAGE")+` sleep 100000`)
				},
				Config: direct(off), ExpectError: regexp.MustCompile("still has containers"),
			},
			{Config: direct(limited), Check: expect(rootDocker+`docker ps --format '{{.Names}}'`, "old")},
			{
				PreConfig: func() {
					on(t, rootDocker+`docker rm -f old
cat > /tmp/late << 'S'
exec 9> /run/kilatera-docker-rootless.lock
flock 9
for i in $(seq 300); do ! grep -q -e '-> FLOCK' /proc/locks || break; sleep 0.2; done
docker run -d --init --name late `+os.Getenv("KILATERA_TEST_IMAGE")+` sleep 100000 9>&-
S
nohup sh /tmp/late > /dev/null 2>&1 &
sleep 1`)
				},
				Config: direct(off), ExpectError: regexp.MustCompile("still has containers"),
			},
			{
				PreConfig: func() {
					if got := on(t, rootDocker+`docker ps --format '{{.Names}}'; docker rm -f late > /dev/null`); got != "late" {
						t.Fatalf("a container that started during the apply was stopped: %q", got)
					}
				},
				Config: direct(off), Check: resource.ComposeTestCheckFunc(rootOff, probe),
			},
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
	theirs := strings.Replace(config, `{ path = "/srv/stack" }`, "{\n  path  = \"/srv/stack\"\n  owner = \"${kilatera_docker_rootless.r.uid}:0\"\n}", 1)
	var daemon string
	const all = `docker ps -aq --filter label=com.docker.compose.project=stack | wc -l`
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		CheckDestroy:             expectOn(t, rootDocker+`docker ps -aq; ls /srv`, ""),
		Steps: []resource.TestStep{
			{Config: hosted(`"tcp://10.0.0.1:2375"`), ExpectError: regexp.MustCompile("must be a socket")},
			{Config: direct(rootless("apps", ""))},
			{PreConfig: func() { loadImage(t, rootlessDocker) }, Config: config, Check: expectOn(t, rootlessDocker+count, "1")},
			{
				PreConfig: func() {
					daemon = on(t, "pgrep -u apps -x dockerd")
					on(t, `mv /usr/bin/docker /usr/bin/docker.real; cat > /usr/bin/docker << 'S'
#!/bin/sh
case $* in *info) ! pgrep -f docker-ce-rootless-extras > /dev/null || sleep 12 ;; esac
exec /usr/bin/docker.real "$@"
S
chmod 755 /usr/bin/docker`)
				},
				Config: strings.Replace(config, `user = "apps"`, "user = \"apps\"\n  memory_max = \"2G\"", 1),
				Check: func(*terraform.State) error {
					if got := on(t, "mv /usr/bin/docker.real /usr/bin/docker; pgrep -u apps -x dockerd"); got != daemon {
						return fmt.Errorf("a slow daemon was restarted")
					}
					return nil
				},
			},
			{PreConfig: func() { on(t, rootlessDocker+"cd /srv/stack && docker compose stop -t 1 2> /dev/null") }, Config: config, Check: expectOn(t, rootlessDocker+count, "1")},
			{
				PreConfig: func() {
					on(t, `u=$(id -u apps); cd /; runuser -u apps -- env XDG_RUNTIME_DIR=/run/user/$u systemctl --user disable --now docker.service 2> /dev/null
rm /home/apps/.config/systemd/user/docker.service`)
				},
				Config: config, Check: expectOn(t, rootlessDocker+count, "1"),
			},
			{
				PreConfig: func() {
					on(t, `chown apps /srv/stack; ln -sf /etc/shadow /srv/stack/compose.yml`)
				},
				RefreshState: true, ExpectNonEmptyPlan: true,
				Check: resource.TestCheckResourceAttr("kilatera_compose_stack.s", "content", ""),
			},
			{Config: theirs, ExpectError: regexp.MustCompile(`must\s+belong\s+to\s+root`)},
			{
				PreConfig: func() {
					on(t, `echo keep > /root/victim; rm /srv/stack/compose.yml; ln -sf /root/victim /srv/stack/.compose.new.yml`)
				},
				Config: config,
				Check:  resource.ComposeTestCheckFunc(expectOn(t, rootlessDocker+count, "1"), expectOn(t, `cat /root/victim; stat -c %F /srv/stack/compose.yml`, "keep\nregular file")),
			},
			{
				PreConfig: func() {
					on(t, "systemctl start docker.service")
					loadImage(t, rootDocker)
					on(t, `u=$(id -u apps); cd /; runuser -u apps -- env XDG_RUNTIME_DIR=/run/user/$u systemctl --user stop docker.service
runuser -u apps -- ln -sf /var/run/docker.sock /run/user/$u/docker.sock`)
				},
				Config: config,
				Check:  resource.ComposeTestCheckFunc(expectOn(t, rootDocker+all, "0"), expectOn(t, rootlessDocker+count, "1")),
			},
			{
				PreConfig:    func() { on(t, "pkill -STOP -u apps -x dockerd") },
				RefreshState: true, ExpectNonEmptyPlan: true,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("kilatera_docker_rootless.r", "running", "false"),
					resource.TestCheckResourceAttr("kilatera_compose_stack.s", "running", "false")),
			},
			{Config: config, Check: expectOn(t, rootlessDocker+"timeout 20 "+count, "1")},
			{
				PreConfig: func() {
					on(t, `mkdir -p /srv/real/stack; chmod 755 /srv/real; ln -s real /srv/link`)
				},
				Config: strings.Replace(config, "kilatera_directory.s.path", `"/srv/link/stack"`, 1), ExpectError: regexp.MustCompile(`For\s+a\s+rootless\s+daemon`),
			},
			{PreConfig: func() { on(t, "rm -r /srv/link /srv/real") }, Config: config},
			{
				PreConfig: func() {
					on(t, `loginctl disable-linger apps; systemctl stop "user@$(id -u apps).service"; userdel apps`)
				},
				Config: direct(""), Check: expectOn(t, "ls /srv", ""),
			},
			{Config: config, Check: expectOn(t, rootlessDocker+count, "1")},
			{
				Config: hosted(`"unix:///var/run/docker.sock"`),
				Check:  resource.ComposeTestCheckFunc(expectOn(t, rootDocker+count, "1"), expectOn(t, rootlessDocker+`docker ps -aq --filter label=com.docker.compose.project=stack | wc -l`, "0")),
			},
		},
	})
}

const everyDockerFile = `ls -d /etc/apt/sources.list.d/docker.sources /etc/apt/keyrings/docker.asc /etc/modules-load.d/docker-rootless.conf /etc/systemd/system/user@.service.d/delegate.conf /etc/systemd/system/user-*.slice.d /var/lib/kilatera-docker-rootless 2> /dev/null || true`

// It runs after TestAccDockerRootless, which leaves the packages, the user apps and their marks.
func TestAccDockerRootlessPurge(t *testing.T) {
	daemon := func(name, more string) string {
		return strings.Replace(rootless(name, "purge_on_destroy = true\n  "+more), `"r"`, fmt.Sprintf("%q", name), 1)
	}
	both := direct(daemon("apps", "") + daemon("second", ""))
	installed := expectOn(t, `dpkg-query -W -f '${db:Status-Status} ' docker-ce docker-ce-cli containerd.io docker-compose-plugin docker-ce-rootless-extras`, "installed installed installed installed installed")
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		CheckDestroy: resource.ComposeTestCheckFunc(
			expectOn(t, `command -v docker dockerd containerd || true; id second 2> /dev/null || true; ls -d /home/second 2> /dev/null || true; grep ^second: /etc/subuid /etc/subgid || true`, ""),
			expectOn(t, everyDockerFile, ""),
			expectOn(t, `id -nu mine; cat /home/mine/keep; dpkg-query -W -f '${db:Status-Status}' uidmap; systemctl is-active ssh.service`, "mine\nkeep\ninstalledactive")),
		Steps: []resource.TestStep{
			{
				PreConfig: func() { on(t, `useradd -m mine; echo keep > /home/mine/keep`) },
				Config:    direct(daemon("mine", "")), ExpectError: regexp.MustCompile(`mine\s+was\s+on\s+the\s+server\s+before`),
			},
			{Config: both, Check: installed},
			{ResourceName: "kilatera_docker_rootless.second", ImportState: true, ImportStateId: "second", ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "user", ImportStateVerifyIgnore: []string{"purge_on_destroy"}},
			{
				PreConfig: func() {
					loadImage(t, rootlessDocker)
					on(t, rootlessDocker+`docker run -d --init --name probe2 --user 1000 -v probe2:/data `+os.Getenv("KILATERA_TEST_IMAGE")+` sleep 100000`)
				},
				Config: direct(daemon("second", "")),
				Check: resource.ComposeTestCheckFunc(installed,
					expectOn(t, `id apps 2> /dev/null || true; ls -d /home/apps 2> /dev/null || true; ls /var/lib/systemd/linger; ls /etc/systemd/system/user-*.slice.d`, "second\nkilatera.conf"),
					expectOn(t, `DOCKER_HOST=unix:///run/user/$(id -u second)/docker.sock docker info -f '{{.ServerVersion}}' > /dev/null && echo answers`, "answers")),
			},
			{
				PreConfig: func() {
					on(t, "systemctl start docker.service")
					loadImage(t, rootDocker)
					on(t, rootDocker+`docker run -d --init --name old `+os.Getenv("KILATERA_TEST_IMAGE")+` sleep 100000; docker stop -t 1 old; systemctl stop docker.socket docker.service`)
				},
				Config: direct(daemon("second", "")), Destroy: true, ExpectError: regexp.MustCompile(`root\s+daemon\s+has\s+containers`),
			},
			{
				PreConfig: func() {
					on(t, `systemctl start docker.service; `+rootDocker+`docker rm old; docker volume prune -af > /dev/null; systemctl stop docker.socket docker.service
mkdir -p /tmp/n/DEBIAN; printf 'Package: needs-docker\nVersion: 1\nArchitecture: all\nDepends: docker-ce\nMaintainer: test\nDescription: test\n' > /tmp/n/DEBIAN/control
dpkg-deb -b /tmp/n /tmp/n.deb; dpkg -i /tmp/n.deb`)
				},
				Config: direct(daemon("second", "")), Destroy: true, ExpectError: regexp.MustCompile(`Another\s+package\s+needs`),
			},
			{
				PreConfig: func() {
					on(t, `dpkg -P needs-docker`)
					if err := expectOn(t, `DOCKER_HOST=unix:///run/user/$(id -u second)/docker.sock docker info > /dev/null && echo answers`, "answers")(nil); err != nil {
						t.Fatalf("a refused destroy changed the server: %v", err)
					}
					on(t, `echo 'DPkg::Pre-Invoke {"exit 1";};' > /etc/apt/apt.conf.d/99break`)
				},
				Config: direct(daemon("second", "")), Destroy: true, ExpectError: regexp.MustCompile("Pre-Invoke"),
			},
			{PreConfig: func() { on(t, "rm /etc/apt/apt.conf.d/99break; id second") }, Config: direct(daemon("second", "")), Destroy: true},
		},
	})
}

func TestAccDockerRootlessPurgeKeepsDocker(t *testing.T) {
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		CheckDestroy: resource.ComposeTestCheckFunc(
			expectOn(t, `id guest 2> /dev/null || true; ls -d /home/guest 2> /dev/null || true`, ""),
			expectOn(t, `dpkg-query -W -f '${db:Status-Status} ' docker-ce docker-ce-rootless-extras; ls /etc/apt/sources.list.d/docker.sources /etc/apt/keyrings/docker.asc`, "installed installed /etc/apt/keyrings/docker.asc\n/etc/apt/sources.list.d/docker.sources")),
		Steps: []resource.TestStep{{Config: direct(rootless("guest", "purge_on_destroy = true"))}},
	})
}
