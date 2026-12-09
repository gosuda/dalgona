package agent

import (
	"context"
	"encoding/json/jsontext"
	"slices"
	"sync"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/model"
	"github.com/gosuda/dalgona/internal/dal/tool"
	"github.com/gosuda/dalgona/internal/dal/tool/patch"
	"github.com/gosuda/dalgona/internal/dal/tool/read"
)

type stubMagicCompleter struct {
	mu     sync.Mutex
	models []string
	calls  int
}

func (s *stubMagicCompleter) Complete(_ context.Context, threadModel, _ string, _ model.Request) (patch.MagicResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.models = append(s.models, threadModel)
	s.calls++
	if s.calls == 1 {
		return patch.MagicResponse{
			Message: model.Message{
				Role: "assistant",
				ToolCalls: []model.ToolCall{{
					ID:   "m1",
					Name: "replace",
					Args: jsontext.Value(`{"old_string":"two","new_string":"TWO"}`),
				}},
			},
			StopReason: "toolUse",
		}, nil
	}
	return patch.MagicResponse{
		Message:    model.Message{Role: "assistant", Text: "DONE"},
		StopReason: "stop",
	}, nil
}

func (s *stubMagicCompleter) seenModels() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.models)
}

func TestThreadMagicProfilePreservesCompleterAndModel(t *testing.T) {
	t.Parallel()
	for _, baseStyle := range []string{"anchor", "apply_patch"} {
		t.Run(baseStyle, func(t *testing.T) {
			t.Parallel()
			stub := &stubMagicCompleter{}
			h := newHarness(t, func(h *harness) {
				h.cfg.Tools = func(context.Context, string, string) ([]tool.Tool, error) {
					return []tool.Tool{
						read.New(),
						patch.New(baseStyle, patch.WithMagicCompleter(stub), patch.WithThreadModel("test/model")),
					}, nil
				}
			})
			h.write("a.txt", threeLines)
			_, events := runSpecCalls(t, h, ThreadSpec{Profile: "magic"}, "edit a.txt",
				patchCall("p1", "# a.txt\n- replace two with TWO"),
			)
			got := completedOutputs(events)["p1"]
			if !got.OK {
				t.Fatalf("patch call failed: %+v", got)
			}
			if models := stub.seenModels(); !slices.Equal(models, []string{"test/model", "test/model"}) {
				t.Fatalf("completer threadModels = %v, want [test/model test/model]", models)
			}
			if content := h.read("a.txt"); content != "one\nTWO\nthree\n" {
				t.Fatalf("a.txt = %q, want %q", content, "one\nTWO\nthree\n")
			}
		})
	}
}
