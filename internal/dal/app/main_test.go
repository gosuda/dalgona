package app

import (
	"os"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/claudetest"
	"github.com/gosuda/dalgona/internal/dal/runner"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "__shim" {
		os.Exit(runner.ShimMain(os.Args[2:]))
	}
	code := m.Run()
	claudetest.Cleanup()
	os.Exit(code)
}
