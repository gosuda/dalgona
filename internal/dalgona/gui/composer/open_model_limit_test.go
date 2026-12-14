//go:build gui

package composer

import (
	"strconv"
	"testing"

	"gioui.org/io/key"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func TestOpenMentionCannotSelectAFifthModel(t *testing.T) {
	models := []rpc.Model{{ID: "v/abc1"}, {ID: "v/abc2"}, {ID: "v/abc3"}, {ID: "v/abc4"}, {ID: "v/abc5"}}
	for count, last := range map[int]string{3: "v/abc3", 4: "v/abc4", 5: "v/abc4"} {
		t.Run(strconv.Itoa(count), func(t *testing.T) {
			h := idleHarness(t, Host{})
			h.view.endpoints = []state.EndpointView{{ID: testEndpoint, Models: models[:count]}}
			h.typeText("@abc")
			searchReady(h, "abc.go")
			h.press(key.NameUpArrow, 0)
			h.press(key.NameTab, 0)
			if got := h.text(); got != "@"+last+" " {
				t.Fatalf("wrapped selection inserted %q, want last available model %s", got, last)
			}
		})
	}
}
