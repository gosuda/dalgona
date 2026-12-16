//go:build gui

package guitest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"strconv"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func fixtureThreads() []rpc.Thread {
	return []rpc.Thread{
		{
			ID: ThreadID, SessionID: "sess-1", Name: "Polish desktop chrome surfaces",
			Preview: "Verify translucent frosted chrome contrast and offscreen rendering",
			Model:   "claude-sonnet-4", ModelProvider: "anthropic", Cwd: "/workspace/dalgona",
			CreatedAt: BaseUnix - 3600, UpdatedAt: BaseUnix, Status: rpc.ThreadStatus{Type: "idle"},
		},
		{
			ID: "thread-ci-matrix", SessionID: "sess-2", Name: "Enable macOS and Windows PR CI",
			Preview: "Add pull_request and merge_group triggers to desktop lanes",
			Model:   "claude-sonnet-4", ModelProvider: "anthropic", Cwd: "/workspace/dalgona",
			CreatedAt: BaseUnix - 7200, UpdatedAt: BaseUnix - 900,
			Status: rpc.ThreadStatus{Type: "active"},
		},
		{
			ID: "thread-auth-flow", SessionID: "sess-3", Name: "Unify token refresh in daemon",
			Preview: "Share credential lock across GUI and CLI reconnects",
			Model:   "gpt-5.4", ModelProvider: "openai", Cwd: "/workspace/dalgona",
			CreatedAt: BaseUnix - 10800, UpdatedAt: BaseUnix - 4200,
			Status: rpc.ThreadStatus{Type: "idle"},
		},
	}
}

func (p *Fixture) fixtureTurns() ([]rpc.HistoryTurn, error) {
	earlier, err := p.fixtureEarlierTurn()
	if err != nil {
		return nil, err
	}
	latest, err := p.fixtureLatestTurn()
	if err != nil {
		return nil, err
	}
	return []rpc.HistoryTurn{latest, earlier}, nil
}

func (p *Fixture) fixtureEarlierTurn() (rpc.HistoryTurn, error) {
	userItem, err := p.Item("item-u0", rpc.KindUser, nil, Field{
		Name: "text",
		Data: "Audit chrome surface tokens across Night and Day palettes before running offscreen renders.",
	})
	if err != nil {
		return rpc.HistoryTurn{}, err
	}
	agentItem, err := p.Item("item-a0", rpc.KindAgent, nil, Field{
		Name: "text",
		Data: "### Palette audit\n\nVerified WCAG AA contrast across Night, SoftNight, Day, and SoftDay with opaque high-contrast fallbacks.",
	})
	if err != nil {
		return rpc.HistoryTurn{}, err
	}
	items := []rpc.ItemHeader{userItem, agentItem}
	return rpc.HistoryTurn{
		TurnID: "turn-0", TurnRevision: "rev-turn-0", Status: rpc.StatusCompleted,
		StartedAt: BaseUnix - 95, CompletedAt: BaseUnix - 70, DurationMs: 25_000,
		FirstItemIndex: 0, NextItemIndex: len(items), ItemsComplete: true, Items: items,
	}, nil
}

func (p *Fixture) fixtureLatestTurn() (rpc.HistoryTurn, error) {
	userItem, err := p.Item("item-u1", rpc.KindUser, nil, Field{
		Name: "text",
		Data: "Verify translucent frosted chrome contrast and add deterministic offscreen headless rendering tests for the desktop client.",
	})
	if err != nil {
		return rpc.HistoryTurn{}, err
	}
	thinkingItem, err := p.Item("item-r1", rpc.KindReasoning, map[string]any{
		"durationMs": 1400,
		"summary":    []string{"Checked chrome opacity tokens across all four palettes.", "Verified Mesa surfaceless EGL capture under nox11,novulkan."},
	}, Field{
		Name: "content",
		Data: "Checked chrome opacity tokens across all four palettes.\nVerified Mesa surfaceless EGL capture under nox11,novulkan.",
	})
	if err != nil {
		return rpc.HistoryTurn{}, err
	}
	tools, err := p.fixtureRoutineTools()
	if err != nil {
		return rpc.HistoryTurn{}, err
	}
	agentItem, err := p.Item("item-a1", rpc.KindAgent, nil, Field{
		Name: "text",
		Data: fixtureAssistantMarkdown,
	})
	if err != nil {
		return rpc.HistoryTurn{}, err
	}
	items := append([]rpc.ItemHeader{userItem, thinkingItem}, tools...)
	items = append(items, agentItem)
	return rpc.HistoryTurn{
		TurnID: "turn-1", TurnRevision: "rev-turn-1", Status: rpc.StatusCompleted,
		StartedAt: BaseUnix - 45, CompletedAt: BaseUnix - 12, DurationMs: 33_000,
		FirstItemIndex: 0, NextItemIndex: len(items), ItemsComplete: true, Items: items,
	}, nil
}

func (p *Fixture) fixtureRoutineTools() ([]rpc.ItemHeader, error) {
	readItem, err := p.Item("item-m1", rpc.KindMCP, map[string]any{
		"tool":       "read_file",
		"status":     rpc.StatusCompleted,
		"durationMs": 90,
	}, Field{
		Name: "result",
		Data: "internal/dalgona/gui/chrome/surface.go",
	})
	if err != nil {
		return nil, err
	}
	cmdItem, err := p.Item("item-c1", rpc.KindCommand, map[string]any{
		"cwd":        "/workspace/dalgona",
		"status":     rpc.StatusCompleted,
		"exitCode":   0,
		"durationMs": 420,
	}, Field{
		Name: "command",
		Data: "go test -tags gui,nox11,novulkan ./internal/dalgona/gui/chrome/...",
	}, Field{
		Name: "aggregatedOutput",
		Data: "ok  \tgithub.com/gosuda/dalgona/internal/dalgona/gui/chrome\t0.420s\nPASS: WCAG AA >= 4.5:1 across Night, SoftNight, Day, SoftDay\n",
	})
	if err != nil {
		return nil, err
	}
	diffItem, err := p.makeDiffItem()
	if err != nil {
		return nil, err
	}
	return []rpc.ItemHeader{readItem, cmdItem, diffItem}, nil
}

const fixtureAssistantMarkdown = "## Offscreen chrome verification\n\n" +
	"All four theme palettes keep text contrast above **4.5:1** under `ChromeOpacity = 0.95`.\n\n" +
	"| Surface | Contrast | Idle FPS |\n" +
	"| :--- | :---: | ---: |\n" +
	"| Night | 13.4:1 | 0 |\n" +
	"| Day | 14.1:1 | 0 |\n\n" +
	"```go\n" +
	"func captureHeadless(width, height int, ops *op.Ops) (*image.RGBA, error) {\n" +
	"\tw, err := headless.NewWindow(width, height)\n" +
	"\tdefer w.Release()\n" +
	"\timg := image.NewRGBA(image.Rect(0, 0, width, height))\n" +
	"\treturn img, cmp.Or(err, w.Frame(ops), w.Screenshot(img))\n" +
	"}\n" +
	"```\n"

func (p *Fixture) makeDiffItem() (rpc.ItemHeader, error) {
	patch := "--- a/internal/dalgona/gui/chrome/surface.go\n" +
		"+++ b/internal/dalgona/gui/chrome/surface.go\n" +
		"@@ -124,4 +124,7 @@\n" +
		" func barSheenY(edge BarEdge, border int) int {\n" +
		"-\treturn 0\n" +
		"+\tif edge == BarTop {\n" +
		"+\t\treturn border\n" +
		"+\t}\n" +
		"+\treturn 0\n" +
		" }\n"
	changes := []map[string]any{{
		"path":      "internal/dalgona/gui/chrome/surface.go",
		"kind":      map[string]string{"type": "update"},
		"additions": 4,
		"deletions": 1,
		"diff":      patch,
		"astSummary": rpc.ASTDiffSummary{
			Path:         "internal/dalgona/gui/chrome/surface.go",
			Language:     "go",
			ChangedLines: 5,
			Symbols:      []rpc.ASTSymbolDelta{{Kind: "func", Name: "barSheenY", Change: "signature", Line: 124}},
		},
	}}
	raw, err := json.Marshal(changes)
	if err != nil {
		return rpc.ItemHeader{}, err
	}
	return p.Item("item-f1", rpc.KindFileChange, map[string]any{"status": rpc.StatusCompleted}, Field{
		Name: "changes",
		Data: string(raw),
		JSON: true,
	})
}

type Field struct {
	Name string
	Data string
	JSON bool
}

func (p *Fixture) Item(id, kind string, meta map[string]any, fields ...Field) (rpc.ItemHeader, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	metadata := map[string]jsontext.Value{}
	for name, value := range meta {
		raw, err := json.Marshal(value)
		if err != nil {
			return rpc.ItemHeader{}, err
		}
		metadata[name] = raw
	}
	h := rpc.ItemHeader{ID: id, Type: kind, ItemRevision: id + "-" + kind, Metadata: metadata, Contents: []rpc.ContentReference{}}
	for _, f := range fields {
		enc := "utf8"
		if f.JSON {
			enc = "json"
		}
		cid := id + "." + f.Name + "." + strconv.Itoa(len(p.Contents))
		data := []byte(f.Data)
		p.Contents[cid] = data
		sum := sha256.Sum256(data)
		h.Contents = append(h.Contents, rpc.ContentReference{
			Source:    rpc.ContentSource{Kind: "snapshot", HistoryID: HistoryID},
			ContentID: cid, Field: f.Name, Encoding: enc,
			Total: rpc.FormatDecimal(uint64(len(data))), Digest: hex.EncodeToString(sum[:]),
		})
	}
	return h, nil
}
