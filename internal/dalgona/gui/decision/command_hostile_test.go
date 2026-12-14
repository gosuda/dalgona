//go:build gui

package decision

import (
	"fmt"
	"image"
	"strings"
	"testing"

	"gioui.org/io/semantic"
)

func hostileApproval(t *testing.T, encoded string) *harness {
	t.Helper()
	h := newHarness(t)
	h.still = true
	h.size = image.Pt(492, 360)
	params := `{"threadId":"t1","turnId":"u1","itemId":"c1","startedAtMs":1,"command":"echo ` + encoded + `tail","cwd":"/work/repo"}`
	sc := sceneWith(thread(request("r1", methodCommand, 1, params)))
	h.frame(sc)
	h.frame(sc)
	return h
}

func TestApprovalExposesNonLayoutControls(t *testing.T) {
	for _, r := range []rune{0x1b, 0x7f, 0x85, 0x200b, 0x200e, 0x202e, 0x2066, 0x2069, 0xfeff} {
		h := hostileApproval(t, fmt.Sprintf(`\u%04x`, r))
		if !h.showsExactly(fmt.Sprintf("echo <U+%04X>tail", r)) {
			t.Errorf("%U not exposed in approval, raw command visible: %t", r, h.showsExactly("echo "+string(r)+"tail"))
		}
	}
}

func TestApprovalFloodCannotDisplaceDecisions(t *testing.T) {
	for _, encoded := range []string{strings.Repeat("x", 65536), strings.Repeat(`line\n`, 10000), strings.Repeat("\u0301", 4096), strings.Repeat("\u200b", 4096)} {
		h := hostileApproval(t, encoded)
		body := h.must(detailsLabel, semantic.Unknown).Desc.Bounds
		for _, label := range []string{"Accept", "Decline"} {
			b := h.must(label, semantic.Button).Desc.Bounds
			if b.Empty() || !b.In(image.Rectangle{Max: h.size}) || b.Overlaps(body) {
				t.Fatalf("%s at %v inaccessible beside details %v", label, b, body)
			}
		}
	}
}
