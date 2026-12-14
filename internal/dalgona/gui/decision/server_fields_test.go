//go:build gui

package decision

import (
	"strings"
	"testing"
)

func TestServerFieldsExposeOverridesWithoutBreakingJoiners(t *testing.T) {
	tail := strings.Repeat("x", 10000)
	source := "start\u202eא\u200dב" + tail
	for _, tc := range []struct{ field, method, params, replace string }{
		{"commandReason", methodCommand, commandParams, "commit the staged fix"},
		{"commandPath", methodCommand, commandParams, "/work/repo"},
		{"permissionReason", methodPermission, permissionParams, "open the file browser"},
		{"permissionRoot", methodPermission, permissionParams, "/srv/app"},
		{"trustReason", methodCommand, trustParams, "Trust workspace /work/repo to start its MCP servers?"},
	} {
		t.Run(tc.field, func(t *testing.T) {
			h := newHarness(t)
			params := strings.Replace(tc.params, tc.replace, source, 1)
			h.frame(sceneWith(thread(request("request", tc.method, 1, params))))
			for _, label := range h.labels() {
				if strings.ContainsRune(label, '\u202e') {
					t.Fatalf("raw override in %.36q", label)
				}
			}
			if !h.shows("start<U+202E>א<U+200D>ב" + tail) {
				t.Fatalf("missing escaped approval text among %.160q", strings.Join(h.labels(), "|"))
			}
		})
	}
}
