package tui

import (
	"strings"
	"testing"
	"testing/synctest"
)

func TestStartupDockAndWelcomeAtInitialize(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		em, run := startInitialized(100, 24)
		defer run.stop()
		bandAtBottom(t, run, em, 24, "initialize alone")
		run.send(func(m *model) { m.commit("early", []string{"early output"}) })
		run.waitFor(t, "welcome before early output", func(h, s string) bool {
			before, _, found := strings.Cut(h+s, "early output")
			return found && strings.Contains(before, "dalgona test")
		})
	})
}
