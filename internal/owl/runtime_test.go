package owl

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

func rootless(user, more string) string {
	return fmt.Sprintf("resource \"kilatera_owl_runtime\" \"r\" {\n  user = %q\n  %s\n}\n", user, more)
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

// It runs before the other tests in this file, because it needs a server without Docker.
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
				ProtoV6ProviderFactories: Factories,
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
		ProtoV6ProviderFactories: Factories,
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
							resource.TestCheckResourceAttr("kilatera_owl_runtime.r", "subuid_start", on(t, "sed -n 's/^apps:\\([0-9]*\\):.*/\\1/p' /etc/subuid")),
							resource.TestCheckResourceAttr("kilatera_owl_runtime.r", "subgid_start", on(t, "sed -n 's/^apps:\\([0-9]*\\):.*/\\1/p' /etc/subgid")))(s)
					},
					resource.TestMatchResourceAttr("kilatera_owl_runtime.r", "docker_host", regexp.MustCompile(`^unix:///run/user/[0-9]+/docker\.sock$`))),
			},
			{ResourceName: "kilatera_owl_runtime.r", ImportState: true, ImportStateId: "apps", ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "user"},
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

const stackCount = `docker ps -q --filter label=com.docker.compose.project=stack | wc -l`

func hostedStack(host string) string {
	return direct(rootless("apps", "") + strings.Replace(stack("sleep 1000"), "wait_seconds", "docker_host  = "+host+"\n  wait_seconds", 1))
}

func TestAccDockerRootlessMove(t *testing.T) {
	config := direct(rootless("moving", `memory_max = "1G"`))
	resource.Test(t, resource.TestCase{
		Steps: moveSteps(t, config, `id moving; cd /etc/systemd/system/user-$(id -u moving).slice.d; stat -c '%n %Y %i' *; cat *; pgrep -u moving -x dockerd`, 1),
	})
}

func TestAccDockerRootlessStack(t *testing.T) {
	config := hostedStack("kilatera_owl_runtime.r.docker_host")
	theirs := strings.Replace(config, `{ path = "/srv/stack" }`, "{\n  path  = \"/srv/stack\"\n  owner = \"${kilatera_owl_runtime.r.uid}:0\"\n}", 1)
	var daemon string
	const all = `docker ps -aq --filter label=com.docker.compose.project=stack | wc -l`
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: Factories,
		CheckDestroy:             expectOn(t, rootDocker+`docker ps -aq; ls /srv`, ""),
		Steps: []resource.TestStep{
			{Config: hostedStack(`"tcp://10.0.0.1:2375"`), ExpectError: regexp.MustCompile("must be a socket")},
			{Config: direct(rootless("apps", ""))},
			{PreConfig: func() { loadImage(t, rootlessDocker) }, Config: config, Check: expectOn(t, rootlessDocker+stackCount, "1")},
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
			{PreConfig: func() { on(t, rootlessDocker+"cd /srv/stack && docker compose stop -t 1 2> /dev/null") }, Config: config, Check: expectOn(t, rootlessDocker+stackCount, "1")},
			{
				PreConfig: func() {
					on(t, `u=$(id -u apps); cd /; runuser -u apps -- env XDG_RUNTIME_DIR=/run/user/$u systemctl --user disable --now docker.service 2> /dev/null
rm /home/apps/.config/systemd/user/docker.service`)
				},
				Config: config, Check: expectOn(t, rootlessDocker+stackCount, "1"),
			},
			{
				PreConfig: func() {
					on(t, `chown apps /srv/stack; ln -sf /etc/shadow /srv/stack/compose.yml`)
				},
				RefreshState: true, ExpectNonEmptyPlan: true,
				Check: resource.TestCheckResourceAttr("kilatera_owl_stack.s", "content", ""),
			},
			{Config: theirs, ExpectError: regexp.MustCompile(`must\s+belong\s+to\s+root`)},
			{
				PreConfig: func() {
					on(t, `echo keep > /root/victim; rm /srv/stack/compose.yml; ln -sf /root/victim /srv/stack/.compose.new.yml`)
				},
				Config: config,
				Check:  resource.ComposeTestCheckFunc(expectOn(t, rootlessDocker+stackCount, "1"), expectOn(t, `cat /root/victim; stat -c %F /srv/stack/compose.yml`, "keep\nregular file")),
			},
			{
				PreConfig: func() {
					on(t, "systemctl start docker.service")
					loadImage(t, rootDocker)
					on(t, `u=$(id -u apps); cd /; runuser -u apps -- env XDG_RUNTIME_DIR=/run/user/$u systemctl --user stop docker.service
runuser -u apps -- ln -sf /var/run/docker.sock /run/user/$u/docker.sock`)
				},
				Config: config,
				Check:  resource.ComposeTestCheckFunc(expectOn(t, rootDocker+all, "0"), expectOn(t, rootlessDocker+stackCount, "1")),
			},
			{
				PreConfig: func() {
					on(t, `mkdir -p /srv/real/stack; chmod 755 /srv/real; ln -s real /srv/link`)
				},
				Config: strings.Replace(config, "kilatera_owl_directory.s.path", `"/srv/link/stack"`, 1), ExpectError: regexp.MustCompile(`For\s+a\s+rootless\s+daemon`),
			},
			{PreConfig: func() { on(t, "rm -r /srv/link /srv/real") }, Config: config},
			{
				PreConfig: func() {
					on(t, `loginctl disable-linger apps; systemctl stop "user@$(id -u apps).service"; userdel apps`)
				},
				Config: direct(""), Check: expectOn(t, "ls /srv", ""),
			},
			{Config: config, Check: expectOn(t, rootlessDocker+stackCount, "1")},
			{
				Config: hostedStack(`"unix:///var/run/docker.sock"`),
				Check:  resource.ComposeTestCheckFunc(expectOn(t, rootDocker+stackCount, "1"), expectOn(t, rootlessDocker+`docker ps -aq --filter label=com.docker.compose.project=stack | wc -l`, "0")),
			},
		},
	})
}

func TestAccDockerRootlessStackHang(t *testing.T) {
	config := hostedStack("kilatera_owl_runtime.r.docker_host")
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: Factories,
		CheckDestroy:             expectOn(t, `ls /srv`, ""),
		Steps: []resource.TestStep{
			{Config: direct(rootless("apps", ""))},
			{PreConfig: func() { loadImage(t, rootlessDocker) }, Config: config, Check: expectOn(t, rootlessDocker+stackCount, "1")},
			{
				PreConfig:    func() { on(t, "pkill -STOP -u apps -x dockerd") },
				RefreshState: true, ExpectNonEmptyPlan: true,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("kilatera_owl_runtime.r", "running", "false"),
					resource.TestCheckResourceAttr("kilatera_owl_stack.s", "running", "false")),
			},
			{Config: config, Check: expectOn(t, rootlessDocker+"timeout 20 "+stackCount, "1")},
		},
	})
}

const (
	everyDockerFile = `ls -d /etc/apt/sources.list.d/docker.sources /etc/apt/keyrings/docker.asc /etc/modules-load.d/docker-rootless.conf /etc/systemd/system/user@.service.d/delegate.conf /etc/systemd/system/user-*.slice.d /var/lib/kilatera-docker-rootless /var/lib/docker /var/lib/containerd /var/run/docker.sock 2> /dev/null || true`
	dockerPackages  = `dpkg-query -W -f '${db:Status-Status} ' docker-ce docker-ce-cli containerd.io docker-compose-plugin docker-ce-rootless-extras`
	allInstalled    = "installed installed installed installed installed"
	noMark          = `\s+has\s+no\s+mark\s+of\s+this\s+resource`
	removeDocker    = `systemctl disable --now --quiet docker.socket docker.service containerd.service; DEBIAN_FRONTEND=noninteractive apt-get -q -y purge docker-ce docker-ce-cli containerd.io docker-compose-plugin docker-ce-rootless-extras > /dev/null; `
	addRepository   = `export DEBIAN_FRONTEND=noninteractive
apt-get update -q > /dev/null
apt-get install -y -q --no-install-recommends ca-certificates curl > /dev/null
curl -fsSL --create-dirs -o /etc/apt/keyrings/docker.asc https://download.docker.com/linux/ubuntu/gpg
. /etc/os-release
printf 'Types: deb\nURIs: https://download.docker.com/linux/ubuntu\nSuites: %s\nComponents: stable\nSigned-By: /etc/apt/keyrings/docker.asc\n' "$VERSION_CODENAME" > /etc/apt/sources.list.d/docker.sources
apt-get update -q > /dev/null
`
)

func fakePackage(name string) string {
	return `mkdir -p /tmp/f/DEBIAN; printf 'Package: ` + name + `\nVersion: 1\nArchitecture: all\nMaintainer: test\nDescription: test\n' > /tmp/f/DEBIAN/control; dpkg-deb -b /tmp/f /tmp/f.deb; dpkg -i /tmp/f.deb`
}

func TestAccDockerRootlessPurge(t *testing.T) {
	daemon := func(name, more string) string {
		return strings.Replace(rootless(name, "purge_on_destroy = true\n  "+more), `"r"`, fmt.Sprintf("%q", name), 1)
	}
	both := direct(daemon("apps", "") + daemon("second", ""))
	one := direct(daemon("second", ""))
	installed := expectOn(t, dockerPackages, allInstalled)
	answers := expectOn(t, `DOCKER_HOST=unix:///run/user/$(id -u second)/docker.sock docker info > /dev/null && echo answers`, "answers")
	purged := resource.ComposeTestCheckFunc(
		expectOn(t, `command -v docker dockerd containerd || true; id second 2> /dev/null || true; ls -d /home/second 2> /dev/null || true; grep ^second: /etc/subuid /etc/subgid || true`, ""),
		expectOn(t, everyDockerFile, ""))
	fails := func(before, reason string) resource.TestStep {
		return resource.TestStep{PreConfig: func() { on(t, before) }, Config: one, Destroy: true, ExpectError: regexp.MustCompile(reason)}
	}
	wrap := func(command, script string) string {
		return "mv /usr/bin/" + command + " /usr/bin/" + command + ".real; cat > /usr/bin/" + command + " << 'S'\n#!/bin/sh\n" + script + "\nS\nchmod 755 /usr/bin/" + command
	}
	stopPurge := func(packages string) string {
		return wrap("apt-get", `case " $* " in *" -s "*) exec /usr/bin/apt-get.real "$@" ;; esac
dpkg --purge --force-depends `+packages+` > /dev/null
echo "purge stopped halfway" >&2
exit 1`)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: Factories,
		CheckDestroy: resource.ComposeTestCheckFunc(purged,
			expectOn(t, `id -nu mine; cat /home/mine/keep; dpkg-query -W -f '${db:Status-Status}' uidmap; systemctl is-active ssh.service`, "mine\nkeep\ninstalledactive")),
		Steps: []resource.TestStep{
			{
				PreConfig: func() {
					if err := expectOn(t, everyDockerFile, "")(nil); err != nil {
						t.Fatalf("the server is not without Docker: %v", err)
					}
					on(t, `useradd -m mine; echo keep > /home/mine/keep`)
				},
				Config: direct(daemon("mine", "")), ExpectError: regexp.MustCompile(`mine` + noMark),
			},
			{
				PreConfig: func() { on(t, `mkdir -p /srv/homes/heir; echo old > /srv/homes/heir/keep; useradd -D -b /srv/homes`) },
				Config:    direct(daemon("heir", "")), ExpectError: regexp.MustCompile(`/srv/homes/heir\s+exists`),
			},
			{
				PreConfig: func() {
					if err := expectOn(t, everyDockerFile+`; id heir 2> /dev/null || true; cat /srv/homes/heir/keep`, "old")(nil); err != nil {
						t.Fatalf("a refused apply changed the server: %v", err)
					}
					on(t, `useradd -D -b /home; rm -r /srv/homes; echo 'DPkg::Pre-Invoke {"! [ -e /var/lib/kilatera-docker-rootless.installing ] || exit 1";};' > /etc/apt/apt.conf.d/99break`)
				},
				Config: one, ExpectError: regexp.MustCompile("Pre-Invoke"),
			},
			{
				PreConfig: func() {
					if err := expectOn(t, everyDockerFile, "")(nil); err != nil {
						t.Fatalf("a failed first install left something: %v", err)
					}
					on(t, `rm /etc/apt/apt.conf.d/99break`)
				},
				Config: both, Check: resource.ComposeTestCheckFunc(installed,
					expectOn(t, `getent passwd apps second | cut -d: -f5; test -f /var/lib/kilatera-docker-rootless && echo marked`, "kilatera-docker-rootless\nkilatera-docker-rootless\nmarked")),
			},
			{ResourceName: "kilatera_owl_runtime.second", ImportState: true, ImportStateId: "second", ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "user", ImportStateVerifyIgnore: []string{"purge_on_destroy"}},
			{
				PreConfig: func() { on(t, `useradd -m heir; echo old > /home/heir/keep; userdel heir`) },
				Config:    both + strings.Replace(rootless("heir", ""), `"r"`, `"heir"`, 1),
				Check:     expectOn(t, `getent passwd heir | cut -d: -f1,5,6; cat /home/heir/keep`, "heir::/home/heir\nold"),
			},
			{
				PreConfig: func() {
					on(t, `u=$(id -u heir); loginctl disable-linger heir; systemctl stop "user@$u.service"; userdel heir; rm -r /home/heir "/etc/systemd/system/user-$u.slice.d"`)
					loadImage(t, rootlessDocker)
					on(t, rootlessDocker+`docker run -d --init --name probe2 --user 1000 -v probe2:/data `+os.Getenv("KILATERA_TEST_IMAGE")+` sleep 100000`)
					on(t, `r=$(readlink -f "$(command -v runuser)"); mkdir /opt/real; mv "$r" /opt/real/runuser; cat > "$r" << 'S'
#!/bin/sh
case " $* " in *" dockerd-rootless-setuptool.sh "*)
  (n=$#
  for a; do
    [ "$a" != dockerd-rootless-setuptool.sh ] || break
    set -- "$@" "$a"
  done
  shift "$n"
  exec /opt/real/runuser "$@" sh -c 'echo "${LEAK_PROBE:-clean}"') > /tmp/probe ;;
esac
exec /opt/real/runuser "$@"
S
chmod 755 "$r"`)
				},
				Config: strings.Replace(one, `"exec", "-i",`, `"exec", "-i", "-e", "LEAK_PROBE=leaked",`, 1),
				Check: resource.ComposeTestCheckFunc(installed,
					expectOn(t, `mv /opt/real/runuser "$(readlink -f "$(command -v runuser)")"; cat /tmp/probe`, "clean"),
					expectOn(t, `id apps 2> /dev/null || true; ls -d /home/apps 2> /dev/null || true; ls /var/lib/systemd/linger; ls /etc/systemd/system/user-*.slice.d`, "second\nkilatera.conf"),
					expectOn(t, `DOCKER_HOST=unix:///run/user/$(id -u second)/docker.sock docker info -f '{{.ServerVersion}}' > /dev/null && echo answers`, "answers")),
			},
			fails(`usermod -c '' second`, `second`+noMark),
			fails(`usermod -c kilatera-docker-rootless second; mkdir /home/second/share; mount -t tmpfs tmpfs /home/second/share`, `/home/second/share\s+is\s+a\s+mount`),
			fails(`umount /home/second/share; systemctl enable --quiet containerd.service`, `containerd.service\s+is\s+enabled`),
			fails(`systemctl disable --quiet containerd.service; mkdir -p /etc/docker; echo '{}' > /etc/docker/daemon.json`, `/etc/docker/daemon.json\s+exists`),
			fails(`rm /etc/docker/daemon.json; mkdir /var/lib/nerdctl`, `/var/lib/nerdctl\s+exists`),
			fails(`rmdir /var/lib/nerdctl; mkdir -p /var/lib/docker/165536.165536/volumes/kept`, `root\s+daemon\s+has\s+containers`),
			fails(`rm -r /var/lib/docker/165536.165536; mkdir -p /var/lib/shared /var/lib/docker/shared; echo keep > /var/lib/shared/keep; mount --bind /var/lib/shared /var/lib/docker/shared`, `/var/lib/docker/shared\s+is\s+a\s+mount`),
			fails(`umount /var/lib/docker/shared; mkdir -p /var/lib/containerd/shared; mount --bind /var/lib/shared /var/lib/containerd/shared`, `/var/lib/containerd/shared\s+is\s+a\s+mount`),
			fails(`umount /var/lib/containerd/shared; cat /var/lib/shared/keep; rm -r /var/lib/shared /var/lib/docker/shared /var/lib/containerd/shared; apt-mark hold docker-ce`, `docker-ce\s+is\s+on\s+hold`),
			{
				PreConfig: func() {
					on(t, "apt-mark unhold docker-ce; systemctl start docker.service")
					loadImage(t, rootDocker)
					on(t, rootDocker+`docker run -d --init --name old `+os.Getenv("KILATERA_TEST_IMAGE")+` sleep 100000; docker stop -t 1 old; systemctl stop docker.socket docker.service`)
				},
				Config: one, Destroy: true, ExpectError: regexp.MustCompile(`root\s+daemon\s+has\s+containers`),
			},
			{
				PreConfig: func() {
					on(t, `systemctl start docker.service; `+rootDocker+`docker rm old; docker volume prune -af > /dev/null; systemctl stop docker.socket docker.service
mkdir -p /tmp/n/DEBIAN; printf 'Package: needs-docker\nVersion: 1\nArchitecture: all\nDepends: docker-ce\nMaintainer: test\nDescription: test\n' > /tmp/n/DEBIAN/control
dpkg-deb -b /tmp/n /tmp/n.deb; dpkg -i /tmp/n.deb`)
				},
				Config: one, Destroy: true, ExpectError: regexp.MustCompile(`Another\s+package\s+needs`),
			},
			{
				PreConfig: func() {
					on(t, `dpkg -P needs-docker`)
					if err := answers(nil); err != nil {
						t.Fatalf("a refused destroy changed the server: %v", err)
					}
					on(t, `echo 'DPkg::Pre-Invoke {"exit 1";};' > /etc/apt/apt.conf.d/99break`)
				},
				Config: one, Destroy: true, ExpectError: regexp.MustCompile("Pre-Invoke"),
			},
			fails(`rm /etc/apt/apt.conf.d/99break; id second; mv /home/second /home/moved; ln -s /home/moved /home/second`, `/home/second\s+is\s+a\s+link`),
			fails(`rm /home/second; mv /home/moved /home/second; chown root /home/second`, `does\s+not\s+belong\s+to\s+second`),
			fails("chown second /home/second\n"+wrap("loginctl", "mkdir -p /var/lib/docker/volumes/late\nexec /usr/bin/loginctl.real \"$@\""), `root\s+daemon\s+has\s+containers`),
			fails("mv /usr/bin/loginctl.real /usr/bin/loginctl; rmdir /var/lib/docker/volumes/late\n"+stopPurge("docker-ce"), `purge\s+stopped\s+halfway`),
			{
				PreConfig: func() {
					on(t, `mv /usr/bin/apt-get.real /usr/bin/apt-get`)
					if err := expectOn(t, `command -v dockerd || true; dpkg-query -W -f '${db:Status-Status} ' containerd.io; id -nu second`, "installed second")(nil); err != nil {
						t.Fatalf("the purge did not stop halfway: %v", err)
					}
				},
				Config: one, Destroy: true, Check: purged,
			},
			{Config: one, Check: resource.ComposeTestCheckFunc(installed, answers)},
			fails(stopPurge("docker-ce docker-ce-cli containerd.io docker-compose-plugin docker-ce-rootless-extras"), `purge\s+stopped\s+halfway`),
			fails("mv /usr/bin/apt-get.real /usr/bin/apt-get; "+fakePackage("docker.io"), `docker.io\s+of\s+Ubuntu\s+is\s+installed`),
			fails("dpkg -P docker.io; "+fakePackage("containerd"), `containerd\s+of\s+Ubuntu\s+is\s+installed`),
			fails("dpkg -P containerd; mkdir -p /var/lib/docker/left /var/lib/containerd/left /home/second/late\n"+
				wrap("loginctl", "mountpoint -q /home/second/late || mount -t tmpfs tmpfs /home/second/late\nexec /usr/bin/loginctl.real \"$@\""), `/home/second/late\s+is\s+a\s+mount`),
			{
				PreConfig: func() {
					on(t, `mv /usr/bin/loginctl.real /usr/bin/loginctl; umount /home/second/late; id second`)
					if err := expectOn(t, everyDockerFile, "")(nil); err != nil {
						t.Fatalf("Docker stayed after a purge of all packages: %v", err)
					}
				},
				Config: one, Destroy: true,
			},
			{Config: both, Check: resource.ComposeTestCheckFunc(installed, answers)},
			{
				PreConfig: func() {
					on(t, `loginctl disable-linger apps; systemctl stop "user@$(id -u apps).service"; rm -r /home/apps`)
				},
				Config: one,
				Check:  expectOn(t, `id apps 2> /dev/null || true; grep ^apps: /etc/subuid /etc/subgid || true`, ""),
			},
			{
				PreConfig: func() {
					on(t, removeDocker+`if command -v dockerd-rootless-setuptool.sh; then exit 1; fi; test -f /home/second/.config/systemd/user/docker.service`)
				},
				Config: one, Destroy: true, Check: purged,
			},
		},
	})
}

func TestAccDockerRootlessPurgeKeepsDocker(t *testing.T) {
	const others = `getent passwd | while IFS=: read -r name _ _ _ comment dir _; do
  [ "$comment" != kilatera-docker-rootless ] && [ ! -e "$dir/.config/systemd/user/docker.service" ] || echo "$name"
done; ls /var/lib/systemd/linger 2> /dev/null || true`
	const delegate = "[Service]\nDelegate=cpu cpuset io memory pids"
	guest := direct(rootless("guest", "purge_on_destroy = true"))
	alone := func(cleanup, before, left string) resource.TestStep {
		return resource.TestStep{
			PreConfig: func() {
				on(t, cleanup)
				if err := expectOn(t, everyDockerFile+`; command -v docker dockerd containerd || true`, "")(nil); err != nil {
					t.Fatalf("the server is not without Docker: %v", err)
				}
				on(t, before)
				if err := expectOn(t, everyDockerFile, left)(nil); err != nil {
					t.Fatalf("more than one trace of Docker is on the server: %v", err)
				}
			},
			Config: guest,
			Check:  expectOn(t, dockerPackages+`; ls /var/lib/kilatera-docker-rootless 2> /dev/null || true`, allInstalled),
		}
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: Factories,
		CheckDestroy: resource.ComposeTestCheckFunc(
			expectOn(t, `id guest 2> /dev/null || true; ls -d /home/guest 2> /dev/null || true`, ""),
			expectOn(t, `dpkg-query -W -f '${db:Status-Status} ' docker-ce docker-ce-rootless-extras; ls /etc/apt/sources.list.d/docker.sources /etc/apt/keyrings/docker.asc`, "installed installed /etc/apt/keyrings/docker.asc\n/etc/apt/sources.list.d/docker.sources"),
			expectOn(t, dockerPackages, allInstalled),
			expectOn(t, `cat /etc/systemd/system/user@.service.d/delegate.conf /var/lib/docker/kept /var/lib/containerd/kept /etc/modules-load.d/docker-rootless.conf`, delegate+"\nkept\nkept\nnf_tables")),
		Steps: []resource.TestStep{
			alone("", `mkdir -p /etc/systemd/system/user@.service.d; printf '[Service]\nDelegate=cpu cpuset io memory pids\n' > /etc/systemd/system/user@.service.d/delegate.conf`,
				"/etc/systemd/system/user@.service.d/delegate.conf"),
			{Config: guest, Destroy: true},
			alone(removeDocker+`rm -rf /etc/apt/sources.list.d/docker.sources /etc/apt/keyrings/docker.asc /etc/modules-load.d/docker-rootless.conf /etc/systemd/system/user@.service.d /var/lib/docker /var/lib/containerd /var/run/docker.sock`,
				addRepository+`apt-get install -y -q --no-install-recommends containerd.io > /dev/null
systemctl disable --now --quiet containerd.service
rm -rf /etc/apt/sources.list.d/docker.sources /etc/apt/keyrings/docker.asc /var/lib/containerd
test "$(dpkg-query -W -f '${db:Status-Status}' containerd.io)" = installed`, ""),
			{Config: guest, Destroy: true},
			{
				PreConfig: func() {
					if got := on(t, others+`; ls -d /var/lib/kilatera-docker-rootless 2> /dev/null || true`); got != "" {
						t.Fatalf("another rootless user or a mark is on the server: %s", got)
					}
					on(t, addRepository+`apt-get install -y -q --no-install-recommends docker-ce docker-ce-cli containerd.io docker-compose-plugin docker-ce-rootless-extras > /dev/null
systemctl disable --now --quiet docker.socket docker.service containerd.service
mkdir -p /var/lib/docker /var/lib/containerd /etc/systemd/system/user@.service.d
echo kept > /var/lib/docker/kept; echo kept > /var/lib/containerd/kept
printf '[Service]\nDelegate=cpu cpuset io memory pids\n' > /etc/systemd/system/user@.service.d/delegate.conf`)
				},
				Config: direct(rootless("guest", "purge_on_destroy = true")),
				Check:  expectOn(t, others, "guest\nguest"),
			}},
	})
}

func TestAccRootlessNeedsUbuntu(t *testing.T) {
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: Factories,
		Steps:                    []resource.TestStep{{Config: sshSudo(rootless("apps", "")), ExpectError: regexp.MustCompile("Only Ubuntu is supported")}},
	})
}
