package owl

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/kilateracloud/terraform-provider-kilatera/internal/adapter/ssh"
)

func TestAccCutOff(t *testing.T) {
	needsServer(t)
	for _, bytes := range []string{"1", "9"} {
		cut := ssh.New("", []string{"sh", "-c", `head -c "$1" | { shift; docker exec -i "$0" "$@"; }`, os.Getenv("KILATERA_TEST_CONTAINER"), bytes}, false)
		text, file := types.StringValue("my-token-that-is-long"), types.StringValue("/srv/cut/compose.yml")
		owner, mode := types.StringValue("0:0"), types.StringValue("0400")
		for name, write := range map[string]func(*diag.Diagnostics){
			"secret": func(diags *diag.Diagnostics) {
				(&secretResource{client{remote: cut}}).apply(t.Context(), &secretModel{Path: file, Owner: owner, Mode: mode}, text, false, diags)
			},
			"file": func(diags *diag.Diagnostics) {
				(&fileResource{client{remote: cut}}).apply(t.Context(), fileModel{Path: file, Content: text, Owner: owner, Mode: mode}, diags)
			},
			"stack": func(diags *diag.Diagnostics) {
				(&stackResource{client{remote: cut}}).apply(t.Context(), stackModel{Directory: types.StringValue("/srv/cut"), Content: text, WaitSeconds: types.Int64Value(5)}, diags)
			},
		} {
			t.Run(name+" after "+bytes, func(t *testing.T) {
				on(t, "mkdir /srv/cut; printf old > /srv/cut/compose.yml")
				t.Cleanup(func() { on(t, "rm -r /srv/cut") })
				var diags diag.Diagnostics
				write(&diags)
				if got := fmt.Sprint(diags); !strings.Contains(got, "the connection ended") || strings.Contains(got, "my-to") {
					t.Errorf("want an error about the connection, without the content, got %s", got)
				}
				if got := on(t, "cat /srv/cut/compose.yml; ls -A /srv/cut"); got != "oldcompose.yml" {
					t.Errorf("a part was written, or a file is left: %q", got)
				}
			})
		}
	}
}
