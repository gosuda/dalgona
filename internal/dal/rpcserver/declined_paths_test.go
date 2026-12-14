package rpcserver

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"fmt"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/tool"
	"github.com/gosuda/dalgona/internal/dal/tool/patch"
)

func TestDeclinedEditExcludesQuotedHeadersAndKeepsMoves(t *testing.T) {
	tr, _ := emissionTracker(t, nil)
	for i, body := range []string{"*** Add File: private draft", "*** Update File: hidden", "*** Move to: text"} {
		from, to := fmt.Sprintf("old%d.go", i), fmt.Sprintf("new%d.go", i)
		want := fmt.Sprintf(`{"paths":[%q,%q]}`, from, to)
		for style, input := range map[string]string{
			"anchor":            "*** File: " + from + "\n*** Find\n" + body + "\n*** Replace\nnew\n*** New File: " + to + "\ntext\n",
			"move":              "*** Move: " + from + "->" + to + "\n",
			"apply_patch":       "*** Begin Patch\n*** Update File: " + from + "\n*** Move to: " + to + "\n@@\n-" + body + "\n+new\n*** End Patch\n",
			"magic":             "# " + from + "\n~~~\n# private draft\n" + body + "\n~~~\n# " + to + "\nnew\n",
			"hashline":          "[" + from + "#ABCD]\nMV " + to + "\n",
			"hashline-light":    "[" + from + "@r0123456789abcdef0123456789abcdef.1]\nMV " + to + "\n",
			"hashline-enhanced": "[\"" + from + "\"#NEW]\nPUT >$:\n+" + body + "\n[" + to + "#NEW]\nPUT >$:\n+new\n",
			"replace":           fmt.Sprintf(`{"changes":[{"path":%q,"old":%q,"new":"new"},{"path":%q,"create":"text"}]}`, from, body, to),
		} {
			raw := jsontext.Value(input)
			if style != "replace" {
				encoded, err := json.Marshal(input)
				if err != nil {
					t.Fatal(err)
				}
				raw = encoded
			}
			got := tr.declinedTargets(event.ToolCall{Name: "patch", Args: raw})
			if string(got) != want {
				t.Errorf("%s declined targets = %s, want %s", style, got, want)
			}
		}
	}
}

func TestDeclinedAnchorSearchTextStaysOutOfThreadRead(t *testing.T) {
	r := newRig(t, config.ApprovalAsk)
	r.cfg.Tools = func(context.Context, string, string) ([]tool.Tool, error) {
		return []tool.Tool{patch.New("anchor")}, nil
	}
	reopen(t, r)
	writeWorkspaceFile(t, r, "notes.md", "*** Add File: private draft\n")
	r.llm.push(llmReply{body: sseCall("p", "patch", `{"input":"*** File: notes.md\n*** Find\n*** Add File: private draft\n*** Replace\nnew\n"}`)}, llmReply{body: sseText("done")})
	c := r.connect()
	threadID := startThread(t, r, c, nil)
	startTurn(t, c, threadID, "edit")
	select {
	case request := <-c.requests:
		c.respond(request.ID, `{"decision":"decline"}`)
	case <-time.After(waitLimit):
		t.Fatal("no approval request")
	}
	c.await("turn/completed", nil)
	var read rpc.ThreadReadResponse
	c.ok("thread/read", map[string]any{"threadId": threadID, "includeTurns": true}, &read)
	for _, item := range read.Thread.Turns[0].Items {
		if item.Type == "fileChange" && item.Status == "declined" {
			if string(item.Arguments) != `{"paths":["notes.md"]}` {
				t.Fatalf("declined anchor arguments = %s", item.Arguments)
			}
			return
		}
	}
	t.Fatal("missing declined file change")
}
