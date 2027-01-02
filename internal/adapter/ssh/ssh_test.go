package ssh

import (
	"context"
	"testing"
)

func TestRunKeepsArguments(t *testing.T) {
	r := &Server{command: []string{"sh", "-c"}, ssh: true, slots: make(chan struct{}, 1)}
	want := `it's $HOME "x"` + "\n; rm *"
	got, err := r.Run(context.Background(), "in", `cat; printf %s "$1"`, want)
	if err != nil || got != "in"+want {
		t.Fatalf("got %q, %v", got, err)
	}
}
