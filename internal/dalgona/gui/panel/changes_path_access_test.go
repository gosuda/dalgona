//go:build gui

package panel

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dalgona/gui/access/accesstest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
)

func TestChangesEscapedButtonSelectsMatchingAccessibleFile(t *testing.T) {
	const label = "a<U+200B>.go"
	h := openHostileChanges(t, "a\u200b.go")
	h.ax = accesstest.New()
	h.frame()
	h.ax.Find(t, label, platform.RoleButton)
	h.click(label)
	h.reject("a\u200b.go")
	if !h.ax.Find(t, label, platform.RoleButton).Selected || h.ax.Find(t, "a.go", platform.RoleButton).Selected {
		t.Fatal("escaped button did not select the matching accessible file")
	}
}
