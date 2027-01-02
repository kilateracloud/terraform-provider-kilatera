package owl

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type fixedAnswer struct {
	out string
	err error
}

func (f fixedAnswer) Run(context.Context, string, string, ...string) (string, error) {
	return f.out, f.err
}

func TestRunMissing(t *testing.T) {
	for want, err := range map[bool]error{
		true:  exec.Command("sh", "-c", "exit 44").Run(),
		false: exec.Command("sh", "-c", "exit 1").Run(),
	} {
		c := client{remote: fixedAnswer{err: fmt.Errorf("%w: details", err)}}
		if _, got := c.run(t.Context(), "", ""); got == nil || errors.Is(got, errMissing) != want {
			t.Errorf("%v: got %v", err, got)
		}
	}
}

func TestStat(t *testing.T) {
	c := client{remote: fixedAnswer{out: "file\n70:70\n400\n17.5\n"}}
	got, err := c.stat(t.Context(), "/srv/x")
	if want := (info{"file", "70:70", "0400", "17.5"}); err != nil || got != want {
		t.Errorf("got %+v, %v", got, err)
	}
	c = client{remote: fixedAnswer{out: "Welcome!\nfile\n70:70\n400\n17.5\n"}}
	if _, err := c.stat(t.Context(), "/srv/x"); err == nil {
		t.Error("an answer with more in it was accepted")
	}
}

func TestSecretVersion(t *testing.T) {
	for out, want := range map[string]string{"17.5\n": "17.5", "Welcome!\n17.5\n": "", "": ""} {
		var diags diag.Diagnostics
		m := secretModel{Path: types.StringValue("/srv/x")}
		(&secretResource{client{remote: fixedAnswer{out: out}}}).apply(t.Context(), &m, types.StringNull(), false, &diags)
		if m.Version.ValueString() != want || diags.HasError() != (want == "") {
			t.Errorf("%q: got %q, %v", out, m.Version.ValueString(), diags)
		}
		if want == "" && !strings.Contains(fmt.Sprint(diags), "unexpected answer") {
			t.Errorf("%q: got %v", out, diags)
		}
	}
}
