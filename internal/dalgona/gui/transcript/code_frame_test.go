//go:build gui

package transcript

import (
	"context"
	"image"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/pointer"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func TestCodeBlockCopyShowsCopiedForOnePointFiveSecondsAtZeroIdleFPS(t *testing.T) {
	const source = "```go\nfmt.Println(\"hello\")\n```\n"
	withTranscript(t, assistantTurn(source), func(t *testing.T, h *harness) {
		h.expect("go", "Copy", "Save")
		h.click("Copy")
		h.expect("Copied")
		h.router.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(1, 1)})
		h.now = h.now.Add(theme.MotionQuick + 10*time.Millisecond)
		h.frame()
		_, _ = h.router.WakeupTime()
		h.frame()
		h.expect("Copied")
		wake, woke := h.router.WakeupTime()
		if !woke {
			t.Fatal("Copied confirmation did not schedule a one-shot revert deadline")
		}
		if delta := wake.Sub(h.now); delta <= time.Second || delta > copiedConfirmDuration {
			t.Fatalf("Copied wakeup scheduled in %v, want one-shot deadline near %v", delta, copiedConfirmDuration)
		}
		h.now = wake
		h.frame()
		if h.has("Copied") || !h.has("Copy") {
			t.Fatalf("Copy button did not revert at deadline: labels %q", h.labels())
		}
		_, _ = h.router.WakeupTime()
		for i := range 3 {
			h.frame()
			if next, again := h.router.WakeupTime(); again {
				t.Fatalf("frame %d after Copied revert scheduled wakeup at %v", i, next)
			}
		}
	})
}

func TestWideCodeBlockScrollsHorizontallyWithoutWrappingAndHitsAccurately(t *testing.T) {
	wide := "\talphaToken := combineIdentifiers(" + strings.Repeat("segmentValue, ", 20) + "tailMarker)"
	source := "```go\n" + wide + "\n```\n"
	withTranscript(t, assistantTurn(source), func(t *testing.T, h *harness) {
		h.size = image.Pt(420, 400)
		h.frame()
		pl := h.placedText("alphaToken")
		if len(pl.layout.Lines) != 1 {
			t.Fatalf("wide code line wrapped into %d lines, want 1", len(pl.layout.Lines))
		}
		if pl.code == nil || pl.code.maxWidth <= float32(pl.code.viewWidth) {
			t.Fatalf("wide code did not record horizontal overflow: %+v", pl.code)
		}
		probe := f32.Pt(float32(pl.text.X+24), float32(pl.y+pl.text.Y)+pl.layout.Height/2)
		before, ok := h.tr.panes[h.key].hit(probe)
		if !ok {
			t.Fatal("initial hit inside wide code failed")
		}
		h.router.Queue(pointer.Event{Kind: pointer.Scroll, Source: pointer.Mouse, Position: probe, Scroll: f32.Pt(180, 0)})
		h.frame()
		if pl.code.scrollX <= 0 {
			t.Fatalf("horizontal wheel did not scroll code block: scrollX=%v", pl.code.scrollX)
		}
		after, ok := h.tr.panes[h.key].hit(probe)
		if !ok || after.Offset <= before.Offset {
			t.Fatalf("hit after horizontal scroll stayed at %d -> %d, want advancement", before.Offset, after.Offset)
		}
		_, _ = h.router.WakeupTime()
		h.frame()
		if wake, woke := h.router.WakeupTime(); woke {
			t.Fatalf("horizontally scrolled code block requested idle wakeup at %v", wake)
		}
	})
}

func TestMultiLineCodeBlockWithShortFirstLineRetainsHorizontalScroll(t *testing.T) {
	wide := "\tconst wideValue = " + strings.Repeat("segment+", 24) + "endMarker"
	source := "```go\nfunc f() {\n" + wide + "\n}\n```\n"
	withTranscript(t, assistantTurn(source), func(t *testing.T, h *harness) {
		h.size = image.Pt(420, 420)
		h.frame()
		pl := h.placedText("wideValue")
		if pl.code == nil || pl.code.maxWidth <= float32(pl.code.viewWidth) {
			t.Fatalf("multi-line code block did not record horizontal overflow: %+v", pl.code)
		}
		probe := f32.Pt(float32(pl.text.X+24), float32(pl.y+pl.text.Y)+pl.layout.Height/2)
		before, ok := h.tr.panes[h.key].hit(probe)
		if !ok {
			t.Fatal("initial hit on line 1 failed")
		}
		h.router.Queue(pointer.Event{Kind: pointer.Scroll, Source: pointer.Mouse, Position: probe, Scroll: f32.Pt(160, 0)})
		for i := range 3 {
			h.frame()
			if pl.code.scrollX <= 0 {
				t.Fatalf("frame %d reset multi-line horizontal scroll back to 0", i)
			}
		}
		after, ok := h.tr.panes[h.key].hit(probe)
		if !ok || after.Offset <= before.Offset {
			t.Fatalf("line 1 hit after horizontal scroll stayed at %d -> %d", before.Offset, after.Offset)
		}
	})
}

func TestStreamingCodeBlockRetainsHorizontalScrollThroughGrowthAndFenceClose(t *testing.T) {
	for _, ending := range []struct{ name, eol string }{{"LF", "\n"}, {"CRLF", "\r\n"}} {
		t.Run(ending.name+"/unterminated", func(t *testing.T) {
			checkStreamingCodeBlockScroll(t, "", ending.eol, "")
		})
		t.Run(ending.name+"/same-line-growth", func(t *testing.T) {
			checkStreamingCodeBlockScroll(t, "", ending.eol, " + more")
		})
		t.Run(ending.name+"/terminated", func(t *testing.T) {
			checkStreamingCodeBlockScroll(t, ending.eol, "", "")
		})
	}
}

func checkStreamingCodeBlockScroll(t *testing.T, firstEnd, nextEnd, extension string) {
	t.Helper()
	eol := firstEnd + nextEnd
	withTranscript(t, func(*daemon) []rpc.HistoryTurn { return nil }, func(t *testing.T, h *harness) {
		h.size = image.Pt(420, 420)
		h.d.event(h.key.Thread, "turn/started", map[string]any{"turn": map[string]string{"id": "u1", "status": "inProgress"}})
		h.d.event(h.key.Thread, "item/started", map[string]any{"turnId": "u1", "item": h.d.header("a1", rpc.KindAgent, nil)})
		delta := func(text string) {
			h.d.event(h.key.Thread, "item/agentMessage/delta", map[string]string{"turnId": "u1", "itemId": "a1", "delta": text})
			h.settle()
		}
		wide := "result := " + strings.Repeat("part+", 32) + "0"
		expectLine := func(line string) {
			t.Helper()
			if eol == "\r\n" && h.has(line+"\r") {
				return
			}
			h.expect(line)
		}
		delta("```go" + eol + "func f() {" + eol + wide + firstEnd)
		h.expect("go")
		expectLine("func f() {")
		expectLine(wide)
		probe := h.textPoint("result")
		hit := func() int {
			t.Helper()
			pos, ok := h.tr.panes[h.key].hit(probe)
			if !ok {
				t.Fatal("no text hit on the streamed result line")
			}
			return pos.Offset
		}
		left := hit()
		h.router.Queue(pointer.Event{Kind: pointer.Scroll, Source: pointer.Mouse, Position: probe, Scroll: f32.Pt(160, 0)})
		h.frame()
		right := hit()
		if right-left < len("result") {
			t.Fatalf("horizontal wheel moved the hit from %d to %d, want to scroll past result", left, right)
		}
		checkHit := func(stage string) {
			t.Helper()
			expectLine(wide)
			if got := hit(); got != right {
				t.Fatalf("%s moved the hit from %d to %d", stage, right, got)
			}
		}
		if extension != "" {
			delta(extension)
			wide += extension
			checkHit("extending the wide line")
		}
		delta(nextEnd + "}" + eol)
		expectLine("}")
		checkHit("appending a short line")
		delta("```" + eol + eol + "# After" + eol)
		h.expect("After")
		checkHit("closing the fence")
	})
}

func TestCodeScrollSurvivesReplacingAnotherLine(t *testing.T) {
	wide := "result := " + strings.Repeat("part+", 32) + "0"
	source := "```go\nprepare()\n" + wide + "\nbefore()\n```\n"
	withTranscript(t, assistantTurn(source), func(t *testing.T, h *harness) {
		h.size = image.Pt(420, 420)
		h.frame()
		h.expect(wide, "before()")
		hit := func() int {
			t.Helper()
			pos, ok := h.tr.panes[h.key].hit(h.textPoint("result"))
			if !ok {
				t.Fatal("no text hit on the result line")
			}
			return pos.Offset
		}
		left := hit()
		h.router.Queue(pointer.Event{Kind: pointer.Scroll, Source: pointer.Mouse, Position: h.textPoint("result"), Scroll: f32.Pt(160, 0)})
		h.frame()
		right := hit()
		if right <= left {
			t.Fatalf("horizontal scroll did not advance from %d", left)
		}
		h.d.mu.Lock()
		replacement := assistantTurn(strings.Replace(source, "before()", "after()", 1))(h.d)[0]
		h.d.mu.Unlock()
		item := replacement.Items[0]
		item.ItemRevision += "-revised"
		h.d.event(h.key.Thread, "item/completed", map[string]any{"turnId": replacement.TurnID, "item": item})
		h.settle()
		h.expect(wide, "after()")
		if got := hit(); got != right {
			t.Fatalf("editing another line moved the hit from %d to %d", right, got)
		}
	})
}

func TestCodeScrollSurvivesOffscreenWideLineAndClampsOnResize(t *testing.T) {
	wide := "result := " + strings.Repeat("part+", 32) + "0"
	source := "```go\nfunc f() {\nif ready {\n" + wide + "\n" + strings.Repeat("step()\n", 48) + "}\n}\n```\n\nAfter"
	withTranscript(t, assistantTurn(source), func(t *testing.T, h *harness) {
		h.size = image.Pt(480, 360)
		h.frame()
		h.scroll(-1e6)
		h.expect(wide)
		hit := func() int {
			t.Helper()
			pos, ok := h.tr.panes[h.key].hit(h.textPoint("result"))
			if !ok {
				t.Fatal("no text hit on the result line")
			}
			return pos.Offset
		}
		scrollRight := func() int {
			h.router.Queue(pointer.Event{Kind: pointer.Scroll, Source: pointer.Mouse, Position: h.textPoint("result"), Scroll: f32.Pt(1e6, 0)})
			h.frame()
			return hit()
		}
		endGap := func() float32 {
			h.scroll(1e6)
			h.frame()
			return h.textPoint("After").Y - h.textPoint("}").Y
		}

		left, right := hit(), scrollRight()
		if right <= left {
			t.Fatalf("horizontal scroll moved the hit from %d to %d, want a later character", left, right)
		}
		withBar := endGap()
		if h.has(wide) {
			t.Fatal("the widest line is still mounted at the end of the block")
		}
		h.scroll(-1e6)
		if got := hit(); got != right {
			t.Fatalf("returning from the closing braces hit %d, want %d", got, right)
		}

		h.size.X = 760
		h.frame()
		resized := hit()
		if resized <= left || resized >= right || scrollRight() != resized {
			t.Fatalf("wider viewport hit %d, want the new right limit between %d and %d", resized, left, right)
		}

		h.size.X = 480
		h.d.mu.Lock()
		replacement := assistantTurn(strings.Replace(source, wide, "result := 1", 1))(h.d)[0]
		h.d.mu.Unlock()
		item := replacement.Items[0]
		item.ItemRevision += "-short"
		h.d.event(h.key.Thread, "item/completed", map[string]any{"turnId": replacement.TurnID, "item": item})
		h.settle()
		h.scroll(-1e6)
		h.expect("result := 1")
		if gap := endGap(); gap >= withBar {
			t.Fatalf("short replacement left %v px between the braces and following text, want less than %v with a scrollbar", gap, withBar)
		}
	})
}

func TestHeadingScaleNeverShrinksBelowBodyOrGrowsWithDepth(t *testing.T) {
	style := typography(1)
	previous := style.Headings[0]
	for level, size := range style.Headings {
		if size < style.Size || size > previous {
			t.Errorf("H%d size %v outside body %v to previous %v", level+1, size, style.Size, previous)
		}
		previous = size
	}
}

func TestHeadingScaleDistinguishesLevelsOneThroughFour(t *testing.T) {
	const md = "# Level one\n\n## Level two\n\n### Level three\n\n#### Level four\n\nBody copy."
	withTranscript(t, assistantTurn(md), func(t *testing.T, h *harness) {
		h.size = image.Pt(800, 800)
		h.frame()
		h1 := h.placedText("Level one").layout.Height
		h2 := h.placedText("Level two").layout.Height
		h3 := h.placedText("Level three").layout.Height
		h4 := h.placedText("Level four").layout.Height
		if !(h1 > h2 && h2 > h3 && h3 > h4) {
			t.Fatalf("heading heights H1=%v H2=%v H3=%v H4=%v do not strictly descend", h1, h2, h3, h4)
		}
	})
}

func TestMarkdownTableRendersAlignedColumnsAndCopiesTabSeparated(t *testing.T) {
	const md = "| Metric | Value |\n| :--- | ---: |\n| Idle FPS | 0 |\n| Contrast | 7.2:1 |\n"
	withTranscript(t, assistantTurn(md), func(t *testing.T, h *harness) {
		h.frame()
		hdr := h.placedText("Metric").layout
		row := h.placedText("Idle FPS").layout
		if len(hdr.TableColumns()) != 3 || len(row.TableColumns()) != 3 {
			t.Fatalf("table columns missing: hdr=%v row=%v", hdr.TableColumns(), row.TableColumns())
		}
		p := h.tr.panes[h.key]
		all, err := p.scope.All()
		if err != nil {
			t.Fatal(err)
		}
		copied, err := p.scope.Copy(context.Background(), all, residentPager{})
		if err != nil {
			t.Fatal(err)
		}
		want := "Metric\tValue\nIdle FPS\t0\nContrast\t7.2:1"
		if copied != want {
			t.Fatalf("table copy = %q, want %q", copied, want)
		}
	})
}
