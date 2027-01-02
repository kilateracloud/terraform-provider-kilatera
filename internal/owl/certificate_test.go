package owl

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

type certificateServer struct {
	t      *testing.T
	server tfprotov6.ProviderServer
	schema *tfprotov6.Schema
}

func object(t *testing.T, typ tftypes.Type, values map[string]any) *tfprotov6.DynamicValue {
	t.Helper()
	var v tftypes.Value
	if values == nil {
		v = tftypes.NewValue(typ, nil)
	} else {
		attrs := map[string]tftypes.Value{}
		for name, at := range typ.(tftypes.Object).AttributeTypes {
			attrs[name] = tftypes.NewValue(at, values[name])
		}
		v = tftypes.NewValue(typ, attrs)
	}
	d, err := tfprotov6.NewDynamicValue(typ, v)
	if err != nil {
		t.Fatal(err)
	}
	return &d
}

func stringList(items ...string) []tftypes.Value {
	list := []tftypes.Value{}
	for _, s := range items {
		list = append(list, tftypes.NewValue(tftypes.String, s))
	}
	return list
}

func errorText(diags []*tfprotov6.Diagnostic) string {
	var text []string
	for _, d := range diags {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			text = append(text, d.Summary+": "+d.Detail)
		}
	}
	return strings.Join(text, "\n")
}

func newCertificateServer(t *testing.T, command ...string) certificateServer {
	t.Helper()
	server, err := Factories["kilatera"]()
	if err != nil {
		t.Fatal(err)
	}
	resp, err := server.GetProviderSchema(context.Background(), &tfprotov6.GetProviderSchemaRequest{})
	if err != nil || errorText(resp.Diagnostics) != "" {
		t.Fatalf("%v %s", err, errorText(resp.Diagnostics))
	}
	schema := resp.ResourceSchemas["kilatera_owl_certificate"]
	if schema == nil {
		t.Fatal("the provider has no resource kilatera_owl_certificate")
	}
	config := object(t, resp.Provider.ValueType(), map[string]any{"command": stringList(command...)})
	configured, err := server.ConfigureProvider(context.Background(), &tfprotov6.ConfigureProviderRequest{Config: config})
	if err != nil || errorText(configured.Diagnostics) != "" {
		t.Fatalf("%v %s", err, errorText(configured.Diagnostics))
	}
	return certificateServer{t, server, schema}
}

func (s certificateServer) config(names ...string) *tfprotov6.DynamicValue {
	return object(s.t, s.schema.ValueType(), map[string]any{"path": "/srv/tls", "names": stringList(names...)})
}

func TestCertificateSchema(t *testing.T) {
	s := newCertificateServer(t, "false")
	got := map[string]string{}
	for _, a := range s.schema.Block.Attributes {
		got[a.Name] = fmt.Sprintf("required=%t optional=%t computed=%t", a.Required, a.Optional, a.Computed)
	}
	want := map[string]string{
		"path":     "required=true optional=false computed=false",
		"names":    "required=true optional=false computed=false",
		"owner":    "required=false optional=true computed=true",
		"rotation": "required=false optional=true computed=false",
		"version":  "required=false optional=false computed=true",
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestCertificateNames(t *testing.T) {
	s := newCertificateServer(t, "false")
	for _, c := range []struct {
		names []string
		valid bool
	}{
		{[]string{"db-postgres"}, true},
		{[]string{"db.example.com", "db"}, true},
		{[]string{strings.Repeat("a", 63) + "." + strings.Repeat("b", 63)}, true},
		{[]string{}, false},
		{[]string{""}, false},
		{[]string{"db,DNS:other"}, false},
		{[]string{"db/O=x"}, false},
		{[]string{"$(id)"}, false},
		{[]string{"-db"}, false},
		{[]string{"db..example"}, false},
		{[]string{strings.Repeat("a", 64)}, false},
		{[]string{strings.Repeat(strings.Repeat("a", 60)+".", 5) + "a"}, false},
	} {
		resp, err := s.server.ValidateResourceConfig(context.Background(), &tfprotov6.ValidateResourceConfigRequest{TypeName: "kilatera_owl_certificate", Config: s.config(c.names...)})
		if err != nil {
			t.Fatal(err)
		}
		if got := errorText(resp.Diagnostics); (got == "") != c.valid {
			t.Errorf("%q: valid=%t, got %q", c.names, c.valid, got)
		}
	}
}

func TestCertificateNeedsOpenssl(t *testing.T) {
	empty := t.TempDir()
	s := newCertificateServer(t, "env", "PATH="+empty, "/bin/sh", "-c", `shift; exec /bin/sh "$@"`, "sh")
	none := object(t, s.schema.ValueType(), nil)
	config := s.config("db")
	plan, err := s.server.PlanResourceChange(context.Background(), &tfprotov6.PlanResourceChangeRequest{
		TypeName: "kilatera_owl_certificate", PriorState: none, ProposedNewState: config, Config: config,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := errorText(plan.Diagnostics); !strings.Contains(got, "openssl") {
		t.Errorf("the plan does not refuse a server without openssl: %q", got)
	}
	planned := object(t, s.schema.ValueType(), map[string]any{"path": "/srv/tls", "owner": "0:0", "names": stringList("db"), "version": tftypes.UnknownValue})
	applied, err := s.server.ApplyResourceChange(context.Background(), &tfprotov6.ApplyResourceChangeRequest{
		TypeName: "kilatera_owl_certificate", PriorState: none, PlannedState: planned, Config: config,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := errorText(applied.Diagnostics); !strings.Contains(got, "openssl") {
		t.Errorf("the apply does not refuse a server without openssl: %q", got)
	}
}

func TestCertificateReadKeepsOtherContent(t *testing.T) {
	dir := t.TempDir()
	answer := filepath.Join(dir, "answer")
	if err := os.WriteFile(answer, []byte("70:70\nok\nnot a certificate: hidden-text\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := newCertificateServer(t, "sh", "-c", `cat "$0"`, answer)
	state := object(t, s.schema.ValueType(), map[string]any{"path": "/srv/tls", "owner": "70:70", "names": stringList("db"), "version": "old"})
	resp, err := s.server.ReadResource(context.Background(), &tfprotov6.ReadResourceRequest{TypeName: "kilatera_owl_certificate", CurrentState: state})
	if err != nil {
		t.Fatal(err)
	}
	if got := errorText(resp.Diagnostics); got != "" {
		t.Fatal(got)
	}
	v, err := resp.NewState.Unmarshal(s.schema.ValueType())
	if err != nil {
		t.Fatal(err)
	}
	var attrs map[string]tftypes.Value
	var names []tftypes.Value
	if v.As(&attrs) != nil || attrs["names"].As(&names) != nil || len(names) != 0 || strings.Contains(v.String(), "hidden-text") {
		t.Fatalf("an unreadable certificate should give no names, so that the plan replaces it: %s", v)
	}
}

func certificate(names, more string) string {
	return fmt.Sprintf("resource \"kilatera_owl_certificate\" \"c\" {\n  path  = \"/srv/cert/tls\"\n  owner = \"70:70\"\n  names = %s\n  %s\n}\n", names, more)
}

func TestAccCertificate(t *testing.T) {
	const pair = `cd /srv/cert/tls; [ "$(openssl pkey -pubout < server.key)" = "$(openssl x509 -noout -pubkey < server.crt)" ] && echo pair`
	const modes = `cd /srv/cert/tls; stat -c '%u:%g %a' . server.key server.crt; ls -A | grep -v '^data$'`
	const good = "70:70 700\n70:70 400\n70:70 444\nserver.crt\nserver.key"
	var fingerprint, version string
	read := func(renewed bool) resource.TestCheckFunc {
		return resource.ComposeTestCheckFunc(expectOn(t, pair, "pair"), expectOn(t, modes, good), func(s *terraform.State) error {
			now := on(t, "openssl x509 -noout -fingerprint -sha256 -in /srv/cert/tls/server.crt")
			nowVersion := s.RootModule().Resources["kilatera_owl_certificate.c"].Primary.Attributes["version"]
			if fingerprint != "" && ((now != fingerprint) != renewed || (nowVersion != version) != renewed) {
				return fmt.Errorf("renewed should be %t: certificate %s -> %s, version %s -> %s", renewed, fingerprint, now, version, nowVersion)
			}
			fingerprint, version = now, nowVersion
			line := on(t, "sed -n 10p /srv/cert/tls/server.key")
			if len(line) < 40 || strings.Contains(s.String(), line) || strings.Contains(s.String(), "PRIVATE KEY") {
				return fmt.Errorf("the key is missing, or it is in the state")
			}
			return nil
		})
	}
	first := sshSudo(certificate(`["db", "db.example.com"]`, ""))
	rotated := sshSudo(certificate(`["db", "db.example.com"]`, `rotation = "2"`))
	renamed := sshSudo(certificate(`["other"]`, `rotation = "2"`))
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: Factories,
		PreCheck: func() {
			on(t, "mkdir /srv/cert")
			t.Cleanup(func() { on(t, "rm -rf /srv/cert") })
		},
		CheckDestroy: expectOn(t, "ls -A /srv/cert/tls", "data"),
		Steps: []resource.TestStep{
			{Config: sshSudo(certificate(`["db,DNS:evil"]`, "")), ExpectError: regexp.MustCompile(`DNS\s+name`)},
			{Config: first, Check: resource.ComposeTestCheckFunc(read(true),
				expectOn(t, "openssl x509 -noout -ext subjectAltName -in /srv/cert/tls/server.crt | tail -1", "DNS:db, DNS:db.example.com"),
				expectOn(t, "openssl x509 -noout -text -in /srv/cert/tls/server.crt | grep -oE 'CA:(TRUE|FALSE)'", "CA:FALSE"),
				expectOn(t, "openssl verify -CAfile /srv/cert/tls/server.crt /srv/cert/tls/server.crt", "/srv/cert/tls/server.crt: OK"))},
			{ResourceName: "kilatera_owl_certificate.c", ImportState: true, ImportStateId: "/srv/cert/tls", ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "path"},
			{PreConfig: func() { on(t, "chown 0:0 /srv/cert/tls/server.key") }, Config: first, Check: read(false)},
			{PreConfig: func() { on(t, "chmod 644 /srv/cert/tls/server.key") }, Config: first, Check: read(false)},
			{Config: rotated, Check: read(true)},
			{Config: renamed, Check: resource.ComposeTestCheckFunc(read(true), resource.TestCheckResourceAttr("kilatera_owl_certificate.c", "names.0", "other"))},
			{PreConfig: func() { on(t, "openssl genrsa 2048 2> /dev/null > /srv/cert/tls/server.key") }, Config: renamed, Check: read(true)},
			{PreConfig: func() { on(t, "rm /srv/cert/tls/server.key") }, Config: renamed, Check: read(true)},
			{PreConfig: func() { on(t, "touch /srv/cert/tls/data") }, Config: renamed, Check: read(false)},
		},
	})
}

func TestAccCertificateStoppedBySignal(t *testing.T) {
	config := fmt.Sprintf("provider \"kilatera\" { command = [\"docker\", \"exec\", \"-i\", \"-e\", \"PATH=/srv/signal/bin:/usr/sbin:/usr/bin:/sbin:/bin\", %q] }\n", os.Getenv("KILATERA_TEST_CONTAINER")) +
		"resource \"kilatera_owl_certificate\" \"c\" {\n  path  = \"/srv/signal/tls\"\n  names = [\"db\"]\n}\n"
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: Factories,
		PreCheck: func() {
			on(t, `mkdir -p /srv/signal/bin
printf '#!/bin/sh\n[ "$1" != genrsa ] || { echo half; touch /srv/signal/stopped; kill -TERM "$PPID"; }\nexec /usr/bin/openssl "$@"\n' > /srv/signal/bin/openssl
chmod 755 /srv/signal/bin/openssl`)
			t.Cleanup(func() {
				if got := on(t, "ls /srv/signal/stopped; ls -A /srv/signal/tls"); got != "/srv/signal/stopped" {
					t.Errorf("a stopped apply left files: %q", got)
				}
				on(t, "rm -rf /srv/signal")
			})
		},
		Steps: []resource.TestStep{{Config: config, ExpectError: regexp.MustCompile(`exit\s+status`)}},
	})
}

func TestAccCertificateWithoutOpenssl(t *testing.T) {
	without := fmt.Sprintf("provider \"kilatera\" { command = [\"docker\", \"exec\", \"-i\", \"-e\", \"PATH=/srv/bare/bin\", %q] }\n", os.Getenv("KILATERA_TEST_CONTAINER"))
	config := func(path string) string {
		return without + fmt.Sprintf("resource \"kilatera_owl_certificate\" \"c\" {\n  path  = %q\n  names = [\"db\"]\n}\n", path)
	}
	untouched := `ls -A /srv/bare/new; ls -A /srv/bare/old; stat -c '%u %a' /srv/bare/old`
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: Factories,
		PreCheck: func() {
			on(t, `mkdir -p /srv/bare/bin /srv/bare/new /srv/bare/old; chown 70:70 /srv/bare/old; chmod 755 /srv/bare/old
for f in /usr/sbin/* /usr/bin/* /sbin/* /bin/*; do ln -sf "$f" /srv/bare/bin/; done
rm /srv/bare/bin/openssl`)
			t.Cleanup(func() {
				if got := on(t, untouched); got != "70 755" {
					t.Errorf("a refused apply changed the server: %q", got)
				}
				on(t, "rm -rf /srv/bare")
			})
		},
		Steps: []resource.TestStep{
			{Config: config("/srv/bare/new/tls"), ExpectError: regexp.MustCompile(`no\s+openssl`)},
			{Config: config("/srv/bare/old"), ExpectError: regexp.MustCompile(`no\s+openssl`)},
		},
	})
}

func TestAccCertificateLinks(t *testing.T) {
	config := sshRoot(certificate(`["db"]`, ""))
	refused := regexp.MustCompile(`symbolic\s+link`)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: Factories,
		PreCheck: func() {
			on(t, "mkdir -p /srv/cert /root/victim; echo secret > /root/victim/server.key; echo secret > /root/victim/server.crt; chmod 600 /root/victim/*")
			t.Cleanup(func() { on(t, "rm -rf /srv/cert /root/victim") })
		},
		CheckDestroy: expectOn(t, `cat /root/victim/*; stat -c '%u %a' /root/victim/*`, "secret\nsecret\n0 600\n0 600"),
		Steps: []resource.TestStep{
			{PreConfig: func() { on(t, "ln -s /root/victim /srv/cert/tls") }, Config: config, ExpectError: refused},
			{PreConfig: func() { on(t, "rm /srv/cert/tls") }, Config: config},
			{PreConfig: func() { on(t, "ln -sf /root/victim/server.key /srv/cert/tls/server.key") }, Config: config, ExpectError: refused},
			{PreConfig: func() {
				on(t, "rm /srv/cert/tls/server.key; mv /srv/cert/tls /srv/cert/away; ln -s /root/victim /srv/cert/tls")
			}, Config: config, Destroy: true, ExpectError: refused},
			{PreConfig: func() { on(t, "rm /srv/cert/tls; mv /srv/cert/away /srv/cert/tls") }, Config: config},
		},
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
