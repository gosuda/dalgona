//go:build !windows

package hosttest

import (
	"os"
	"os/exec"
	"testing"
)

func TestMain(m *testing.M) {
	Dispatch()
	os.Exit(m.Run())
}

func TestCommandKeepsArgumentsWithSpacesAndQuotesWhole(t *testing.T) {
	t.Parallel()
	const text = "two  words 'quoted' $HOME"
	out, err := exec.Command("sh", "-c", Command(t, "print", text, "print", "tail")).Output()
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(out), text+"\ntail\n"; got != want {
		t.Fatalf("output = %q, want %q", got, want)
	}
}
