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
		if pl.code == nil || pl.code.contentWidth() <= float32(pl.code.viewWidth) {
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
