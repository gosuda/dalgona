//go:build gui

package transcript

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dalgona/gui/figure"
)

const forbiddenFigureTurn = "```svg\n<svg xmlns=\"http://www.w3.org/2000/svg\">\n<script>alert(1)</script>\n</svg>\n```"

func failureLabel(h *harness) string {
	for _, l := range h.labels() {
		if strings.HasPrefix(l, "The svg figure did not render: ") {
			return l
		}
	}
	return ""
}

func awaitFailure(t *testing.T, h *harness, what string) string {
	t.Helper()
	var got string
	waitFor(t, what, func() bool {
		h.frame()
		got = failureLabel(h)
		return got != ""
	})
	return got
}

func TestForbiddenFigureShowsLocatedCauseRetryAndSourceAndRetriesOnce(t *testing.T) {
	withTranscriptLive(t, figureDeps(t, nil), assistantTurn(forbiddenFigureTurn), func(t *testing.T, h *harness) {
		got := awaitFailure(t, h, "the failure of the forbidden svg figure")
		if !strings.Contains(got, ": line 2, column 1: ") || !strings.Contains(got, "scripts") {
			t.Fatalf("failure label %q lacks the cause or its source location on line 2", got)
		}
		if _, ok := h.button("Retry"); !ok {
			t.Fatalf("a failed figure offers no Retry button among %q", h.labels())
		}
		if h.has("Resume rendering") || h.has("svg figure") {
			t.Fatalf("one failed input shows %q, want Retry with no figure and no Resume rendering", h.labels())
		}
		if !showsSource(h, "<script>alert(1)</script>") {
			t.Fatalf("the failed figure hides its source: %q", h.labels())
		}
		h.click("Retry")
		again := awaitFailure(t, h, "the failure after Retry")
		if again != got {
			t.Fatalf("Retry shows %q, want the resubmitted figure to fail with the same cause %q", again, got)
		}
		h.click("Retry")
		refused := awaitFailure(t, h, "the refusal of a second Retry")
		if !strings.Contains(refused, figure.ErrFailedInput.Error()) {
			t.Fatalf("a second Retry shows %q, want the refusal %q", refused, figure.ErrFailedInput)
		}
	})
}

func TestThreeRendererFailuresShowResumeRenderingAndResumeResubmits(t *testing.T) {
	broken, err := exec.LookPath("false")
	if err != nil {
		t.Skip("no false executable to stand in for a failing renderer child")
	}
	sup, err := figure.NewSupervisor(figure.SupervisorConfig{Executable: broken, Fonts: figureFonts()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sup.Close)
	deps := figureDeps(t, nil)
	deps.Figures = figure.NewHub(sup, func() {})
	turn := zoomFigureTurn + "\n\n" + strings.Replace(zoomFigureTurn, "400", "401", 1) + "\n\n" + strings.Replace(zoomFigureTurn, "400", "402", 1)
	withTranscriptLive(t, deps, assistantTurn(turn), func(t *testing.T, h *harness) {
		h.size.Y = 2000
		waitFor(t, "the pause after three renderer failures", func() bool {
			h.frame()
			_, ok := h.button("Resume rendering")
			return ok
		})
		if !sup.Paused() {
			t.Fatal("the transcript shows Resume rendering while the renderer is not paused")
		}
		if _, ok := h.button("Retry"); ok {
			t.Fatalf("the paused transcript offers Retry beside Resume rendering: %q", h.labels())
		}
		before := sup.Launches()
		if before != figure.FailureWindowLimit {
			t.Fatalf("renderer launches before the pause = %d, want %d", before, figure.FailureWindowLimit)
		}
		h.click("Resume rendering")
		waitFor(t, "a resubmitted job after Resume rendering", func() bool {
			h.frame()
			return sup.Launches() > before
		})
	})
}
