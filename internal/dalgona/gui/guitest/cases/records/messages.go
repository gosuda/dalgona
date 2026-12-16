//go:build gui

package records

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
)

func Cases() []cases.Case {
	message, thinkingRow, text := route{35, "message"}, route{36, "thinking"}, route{37, "text"}
	prompt := []item{{kind: rpc.KindUser, fields: []guitest.Field{{
		Name: "text", Data: "Review the catalog.\nRead index.txt.\nCheck title order.\nFind missing dates.\nCompare row counts.\nKeep existing IDs.\nReport duplicates.",
	}}}}
	thinking := []item{{kind: rpc.KindReasoning, meta: map[string]any{"durationMs": 0}, fields: []guitest.Field{{
		Name: "content", Data: "Checked row counts.\nCompared catalog dates.",
	}}}}
	unknown := []item{{kind: "catalogRecord", meta: map[string]any{"status": rpc.StatusCompleted}, fields: []guitest.Field{{
		Name: "payload", Data: `{"title":"**Index**","rows":24}`, JSON: true,
	}}}}
	out := []cases.Case{
		message.scene("user", "folded", screen{
			items: prompt, absent: []string{"Report duplicates.", "Show less"},
		}, "Show more", "You", "Review the catalog.", "Keep existing IDs."),
		message.scene("user", "expanded", screen{items: prompt, drive: func(t *testing.T, r *guitest.Rig) {
			expect(t, r, "Show more", "Keep existing IDs.")
			click(t, r, "Show more")
		}}, "Report duplicates.", "You", "Show less"),
		message.scene("assistant", "settled", screen{
			items: []item{{kind: rpc.KindAgent, fields: []guitest.Field{{Name: "text", Data: "## Catalog audit\n\nAll **24 titles** are distinct."}}}},
		}, "All 24 titles are distinct.", "dalgona", "Catalog audit"),
		message.scene("assistant", "streaming", screen{
			active: true, items: []item{{kind: rpc.KindAgent}},
			drive: stream("item/agentMessage/delta", "text", "Found ", "24 titles"),
		}, "Found 24 titles", "dalgona"),
		thinkingRow.scene("zero-elapsed", "folded", screen{
			items: thinking, absent: []string{"Checked row counts.", "Compared catalog dates."},
		}, "Thinking", "2 lines", "0 ms", "Open full text"),
		thinkingRow.scene("zero-elapsed", "expanded", screen{items: thinking, drive: func(t *testing.T, r *guitest.Rig) {
			expect(t, r, "Thinking", "2 lines")
			click(t, r, "Thinking")
			expect(t, r, "Checked row counts.")
			if !r.Access.Find(t, "Thinking", platform.RoleButton).Selected {
				t.Fatal("expanded reasoning is not selected")
			}
		}}, "Compared catalog dates.", "Thinking", "0 ms"),
		thinkingRow.scene("streaming", "latest-line", screen{
			active: true, items: []item{{kind: rpc.KindReasoning}}, absent: []string{"Checked row counts."},
			drive: stream("item/reasoning/textDelta", "content", "Checked row counts.\n", "Comparing dates."),
		}, "Comparing dates.", "Thinking", "2 lines"),
		thinkingRow.scene("unavailable", "empty", screen{
			items: []item{{kind: rpc.KindReasoning}}, absent: []string{"1 line", "0 ms"},
		}, "Thinking", "Open full text"),
		text.scene("plain", "recorded", screen{
			items: []item{{kind: "plan", fields: []guitest.Field{{Name: "text", Data: "Read **index.txt** literally."}}}},
		}, "Read **index.txt** literally.", "Plan"),
		text.scene("unknown", "summary", screen{
			items: unknown, absent: []string{"**Index**"},
		}, "Catalog record", "Open full text", "Done"),
		text.scene("unknown", "full-text", screen{items: unknown, drive: func(t *testing.T, r *guitest.Rig) {
			expect(t, r, "Catalog record", "Open full text")
			click(t, r, "Open full text")
			expect(t, r, "Full text")
			r.Access.Find(t, "Full text", platform.RoleDialog)
		}}, `{"title":"**Index**","rows":24}`, "Close"),
	}
	out = append(out, operations()...)
	out = append(out, changes()...)
	return append(out, collaboration()...)
}
