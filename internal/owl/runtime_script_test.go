package owl

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/kilateracloud/terraform-provider-kilatera/internal/adapter/ssh"
)

func TestDockerRootlessPlanWarnsBeforePurge(t *testing.T) {
	ctx := context.Background()
	r := &runtimeResource{}
	var s fwresource.SchemaResponse
	r.Schema(ctx, fwresource.SchemaRequest{}, &s)
	raw := func(user string, purge bool) tftypes.Value {
		state := tfsdk.State{Schema: s.Schema, Raw: tftypes.NewValue(s.Schema.Type().TerraformType(ctx), nil)}
		if user != "" {
			if d := state.Set(ctx, runtimeModel{User: types.StringValue(user), PurgeOnDestroy: types.BoolValue(purge)}); d.HasError() {
				t.Fatal(d)
			}
		}
		return state.Raw
	}
	for _, c := range []struct {
		name, before, after string
		purge               bool
		want                string
	}{
		{"destroy with purge", "apps", "", true, "This deletes the user apps and all its data"},
		{"change of user with purge", "apps", "other", true, "This deletes the user apps and all its data"},
		{"same user with purge", "apps", "apps", true, ""},
		{"create with purge", "", "apps", true, ""},
		{"destroy without purge", "apps", "", false, ""},
		{"change of user without purge", "apps", "other", false, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			req := fwresource.ModifyPlanRequest{
				State: tfsdk.State{Schema: s.Schema, Raw: raw(c.before, c.purge)},
				Plan:  tfsdk.Plan{Schema: s.Schema, Raw: raw(c.after, c.purge)},
			}
			resp := fwresource.ModifyPlanResponse{Plan: req.Plan}
			r.ModifyPlan(ctx, req, &resp)
			if resp.Diagnostics.HasError() {
				t.Fatal(resp.Diagnostics)
			}
			var got []string
			for _, w := range resp.Diagnostics.Warnings() {
				got = append(got, w.Summary())
			}
			if strings.Join(got, "\n") != c.want {
				t.Fatalf("warnings %q, want %q", got, c.want)
			}
		})
	}
}

const fakeCommands = `#!/bin/sh
root=${0%/bin/*}
f=$root/fake
unit=$root/home/apps/.config/systemd/user/docker.service
for last; do :; done
case ${0##*/} in
id) if [ $# = 1 ]; then echo 0; exit 0; fi; [ -e "$f/user" ] || exit 1; if [ "$1" = -u ]; then echo 1001; else echo apps; fi ;;
getent) [ $# = 2 ] || echo "root:x:0:0:root:$root/root:/bin/sh"; [ -e "$f/user" ] || exit 0; echo "apps:x:1001:1001:kilatera-docker-rootless:$root/home/apps:/usr/sbin/nologin" ;;
dpkg-query) [ -e "$f/pkg/$last" ] || exit 1; printf installed ;;
stat) [ -e "$last" ] || exit 1; echo 1001 ;;
pgrep | sudo) exit 1 ;;
loginctl) [ ! -e "$f/late" ] || cat "$f/late" >> "$root/proc/self/mountinfo" ;;
journalctl) echo "journal of $last" ;;
timeout) [ "$1" != -k ] || shift 2; shift; exec "$@" ;;
apt-get)
  for a; do
    [ "$a" != -s ] || exit 0
    rm -f "$f/pkg/$a"
  done ;;
systemctl)
  echo "$*" >> "$f/calls"
  case $1 in
  is-active) exit 3 ;;
  is-enabled) echo disabled; exit 1 ;;
  start)
    n=$(cat "$f/failures" 2> /dev/null || echo 0)
    [ "$n" -gt 0 ] || exit 0
    echo $((n - 1)) > "$f/failures"
    echo "Job for $2 failed" >&2
    exit 1 ;;
  esac ;;
userdel) echo "$*" > "$f/userdel"; rm "$f/user"; [ "$1" != --remove ] || rm -r "$root/home/apps" ;;
runuser)
  shift 3
  for a; do
    shift
    case $a in
    PATH=*) set -- "$@" "PATH=$root/bin" ;;
    sh) exit 0 ;;
    *) set -- "$@" "$a" ;;
    esac
  done
  exec "$@" ;;
dockerd-rootless-setuptool.sh) echo "${LEAK:-clean} $*" > "$f/setuptool"; rm "$unit" ;;
esac
`

var serverPaths = regexp.MustCompile(`(^|[^a-zA-Z}])/(etc|var|run|proc)/`)

type fakeServer struct {
	t    *testing.T
	root string
}

func newFakeServer(t *testing.T) *fakeServer {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := &fakeServer{t, root}
	for _, d := range []string{"bin", "fake/pkg", "etc/systemd/system", "run/systemd/system", "var/run", "var/lib/docker/image", "var/lib/containerd/image"} {
		s.dir(d)
	}
	s.write("fake/stub", fakeCommands)
	if err := os.Chmod(s.path("fake/stub"), 0o755); err != nil { // nosemgrep: incorrect-default-permission -- the test runs this stand-in as a program
		t.Fatal(err)
	}
	link := func(from, name string) {
		if err := os.Symlink(from, s.path("bin/"+name)); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range strings.Fields("id getent dpkg-query stat pgrep sudo flock modprobe apt-mark sleep docker loginctl journalctl timeout apt-get systemctl userdel runuser dockerd-rootless-setuptool.sh") {
		link(s.path("fake/stub"), c)
	}
	for _, c := range strings.Fields("awk cat chmod cut date dirname env find grep mkdir readlink rm rmdir sed sh") {
		real, err := exec.LookPath(c)
		if err != nil {
			t.Fatal(err)
		}
		link(real, c)
	}
	s.write("etc/os-release", "ID=ubuntu\nVERSION_CODENAME=test\n")
	s.write("etc/subuid", "apps:100000:65536\n")
	s.write("etc/subgid", "apps:100000:65536\n")
	s.write("proc/self/mountinfo", "")
	s.write("fake/user", "")
	s.write("var/lib/kilatera-docker-rootless", "")
	s.write("home/apps/.config/systemd/user/docker.service", "")
	for _, p := range strings.Fields("docker-ce docker-ce-cli containerd.io docker-compose-plugin docker-ce-rootless-extras uidmap dbus-user-session slirp4netns iproute2 iptables") {
		s.write("fake/pkg/"+p, "")
	}
	return s
}

func (s *fakeServer) path(name string) string { return filepath.Join(s.root, name) }

func (s *fakeServer) dir(name string) {
	s.t.Helper()
	if err := os.MkdirAll(s.path(name), 0o755); err != nil { // nosemgrep: incorrect-default-permission -- a folder needs the right to enter
		s.t.Fatal(err)
	}
}

func (s *fakeServer) write(name, text string) {
	s.t.Helper()
	s.dir(filepath.Dir(name))
	if err := os.WriteFile(s.path(name), []byte(text), 0o644); err != nil {
		s.t.Fatal(err)
	}
}

func (s *fakeServer) remove(name string) {
	s.t.Helper()
	if err := os.RemoveAll(s.path(name)); err != nil {
		s.t.Fatal(err)
	}
}

func (s *fakeServer) has(name string) bool {
	_, err := os.Lstat(s.path(name))
	return err == nil
}

func (s *fakeServer) read(name string) string {
	b, _ := os.ReadFile(s.path(name))
	return strings.TrimSpace(string(b))
}

func (s *fakeServer) mount(name string) string {
	return "2 1 0:1 / " + s.path(name) + " rw - ext4 /dev/sda rw\n"
}

func (s *fakeServer) run(script string, args ...string) error {
	r := ssh.New("", []string{"env", "-i", "LEAK=leaked", "PATH=" + s.path("bin")}, false)
	_, err := r.Run(context.Background(), "", serverPaths.ReplaceAllString(script, "${1}"+s.root+"/${2}/"), args...)
	return err
}

func (s *fakeServer) apply() error {
	return s.run(runtimeScript, "apps", "infinity", "infinity", "false", "true")
}

func (s *fakeServer) purge() error { return s.run(runtimeDestroyScript, "apps", "true") }

func (s *fakeServer) must(err error) {
	s.t.Helper()
	if err != nil {
		s.t.Fatal(err)
	}
}

func (s *fakeServer) refused(err error, reason string) {
	s.t.Helper()
	if err == nil || !strings.Contains(err.Error(), reason) {
		s.t.Fatalf("got %v, want an error with %q", err, reason)
	}
}

func TestPurgeScriptFinishesWithoutPackages(t *testing.T) {
	s := newFakeServer(t)
	s.remove("fake/pkg")
	s.dir("fake/pkg")
	s.remove("bin/dockerd-rootless-setuptool.sh")
	s.must(s.purge())
	if s.has("fake/user") || s.has("var/lib/docker") || s.has("var/lib/kilatera-docker-rootless") {
		t.Fatal("the purge left the user or Docker")
	}
	if !strings.Contains(s.read("fake/calls"), "stop user@1001.service") {
		t.Fatal("the daemon of the user was not stopped")
	}
}

func TestDestroyScriptWithoutPurgeNeedsSetuptool(t *testing.T) {
	s := newFakeServer(t)
	s.remove("bin/dockerd-rootless-setuptool.sh")
	if err := s.run(runtimeDestroyScript, "apps", "false"); err == nil {
		t.Fatal("a destroy without purge passed, but nothing stopped the daemon")
	}
}

func TestPurgeScriptFinishesWithoutHome(t *testing.T) {
	s := newFakeServer(t)
	s.remove("home/apps")
	s.must(s.purge())
	if got := s.read("fake/userdel"); got != "apps" {
		t.Fatalf("userdel %q, want it without --remove", got)
	}
}

func TestPurgeScriptRefusesDanglingHomeLink(t *testing.T) {
	s := newFakeServer(t)
	s.remove("home/apps")
	s.must(os.Symlink(s.path("home/nowhere"), s.path("home/apps")))
	s.refused(s.purge(), "is a link")
}

func TestPurgeScriptRefusesMountBelowData(t *testing.T) {
	for _, d := range []string{"var/lib/docker/image", "var/lib/containerd/image"} {
		t.Run(d, func(t *testing.T) {
			s := newFakeServer(t)
			s.write("proc/self/mountinfo", s.mount(d))
			s.refused(s.purge(), "is a mount")
			if !s.has(d) || s.has("fake/calls") && strings.Contains(s.read("fake/calls"), "start") {
				t.Fatal("a refused purge changed the server")
			}
		})
		t.Run(d+" late", func(t *testing.T) {
			s := newFakeServer(t)
			s.write("fake/late", s.mount(d))
			s.refused(s.purge(), "is a mount")
			if !s.has(d) {
				t.Fatal("the mount was entered")
			}
		})
	}
}

func TestPurgeScriptEmptiesMountedData(t *testing.T) {
	s := newFakeServer(t)
	s.write("proc/self/mountinfo", s.mount("var/lib/docker")+s.mount("var/lib/containerd")+s.mount("var/lib/docker2/x"))
	s.must(s.purge())
	if s.has("var/lib/docker/image") || s.has("var/lib/containerd/image") {
		t.Fatal("data stayed")
	}
}

func TestPurgeScriptRefusesUbuntuDocker(t *testing.T) {
	for _, p := range []string{"docker.io", "containerd"} {
		t.Run(p, func(t *testing.T) {
			s := newFakeServer(t)
			s.remove("fake/pkg")
			s.write("fake/pkg/"+p, "")
			s.refused(s.purge(), p+" of Ubuntu is installed")
			if !s.has("var/lib/docker/image") || !s.has("home/apps/.config/systemd/user/docker.service") {
				t.Fatal("a refused purge changed the server")
			}
		})
	}
}

func TestDestroyScriptClearsEnvironment(t *testing.T) {
	for _, purge := range []string{"true", "false"} {
		s := newFakeServer(t)
		s.must(s.run(runtimeDestroyScript, "apps", purge))
		if got := s.read("fake/setuptool"); got != "clean uninstall --force" {
			t.Fatalf("purge %s: got %q", purge, got)
		}
	}
}

func TestApplyScriptRetriesUserManager(t *testing.T) {
	s := newFakeServer(t)
	s.write("fake/failures", "1")
	s.must(s.apply())
	if n := strings.Count(s.read("fake/calls"), "start user@1001.service"); n != 2 {
		t.Fatalf("%d starts, want 2", n)
	}
}

func TestApplyScriptShowsWhyUserManagerFails(t *testing.T) {
	s := newFakeServer(t)
	s.write("fake/failures", "100")
	s.refused(s.apply(), "journal of user@1001.service")
	calls := s.read("fake/calls")
	if n := strings.Count(calls, "start user@1001.service"); n < 2 || n > 5 {
		t.Fatalf("%d starts", n)
	}
	if strings.Contains(calls, "reset-failed") {
		t.Fatal("units were reset")
	}
}
