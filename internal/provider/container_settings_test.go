package provider

import (
	"reflect"
	"testing"
)

func TestHealthCommandSurvivesDocker(t *testing.T) {
	for _, command := range [][]string{
		{"wget", "-q", "http://127.0.0.1/"},
		{"sh", "-c", `echo "it's" '' $HOME; true`},
		{"'", "''", " ", "", `\`, "a\nb", "' '"},
	} {
		if got := wordsOf((&containerHealthcheck{command: command}).shell()); !reflect.DeepEqual(got, command) {
			t.Errorf("%q came back as %q", command, got)
		}
	}
	if got := wordsOf("curl 'a' || exit 1"); !reflect.DeepEqual(got, []string{"sh", "-c", "curl 'a' || exit 1"}) {
		t.Errorf("a command of a person came back as %q", got)
	}
}
