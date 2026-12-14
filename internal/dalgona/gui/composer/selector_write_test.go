//go:build gui

package composer

import (
	"errors"
	"testing"
)

func TestSelectorFailureCannotReplaceAnotherDraftNotice(t *testing.T) {
	h := quickSelectorHarness(t)
	h.click("Effort: medium")
	h.click("high")
	role := assertThreadEffort(t, h, "high")
	h.env.Thread.Thread = "other"
	h.frame()
	h.dock.notice.fail("other error")
	role.Selector.Done <- errors.New("effort refused")
	h.frame()
	if got := h.dock.notice.text; got != "other error" {
		t.Fatalf("another draft replaced the active notice with %q", got)
	}
	h.env.Thread = testThreadKey
	h.frame()
	if got := h.dock.notice.text; got != "effort refused" {
		t.Fatalf("originating draft notice = %q", got)
	}
}
