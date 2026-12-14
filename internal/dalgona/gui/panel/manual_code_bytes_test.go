//go:build gui

package panel

import (
	"strconv"
	"strings"
	"testing"

	"gioui.org/io/key"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access/accesstest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
)

func TestManualCodeLimitCountsUTF8BytesWithoutTruncation(t *testing.T) {
	for _, size := range []int{16383, 16384, 16385} {
		t.Run(strconv.Itoa(size), func(t *testing.T) {
			h := manualFlow(t)
			h.ax = accesstest.New()
			h.frame()
			field := h.ax.Find(t, "Redirect URL or authorization code", platform.RoleSecureField)
			h.ax.Request(t, field, platform.ActionFocus)
			h.settle()
			value := strings.Repeat("a", size-3) + "한"
			h.router.Queue(key.EditEvent{Text: value})
			h.settle()
			if size > 16384 {
				requireManualCodeRefusal(t, h)
				return
			}
			h.click("Submit code")
			got := params[rpc.AuthSubmitParams](t, h.call("dalgona/auth/submit"))
			if got.Response.Value != value {
				t.Fatalf("submitted %d bytes, want exact %d-byte code", len(got.Response.Value), size)
			}
		})
	}
}

func requireManualCodeRefusal(t *testing.T, h *harness) {
	t.Helper()
	if !strings.Contains(strings.Join(h.labels(), " "), "16384 byte") {
		t.Fatal("missing byte-limit diagnostic")
	}
	h.click("Submit code")
	if got := h.methods(); len(got) != 0 {
		t.Fatalf("oversized paste dispatched %v", got)
	}
}
