//go:build gui

package transcript

import (
	"runtime"
	"strings"
	"testing"
	"weak"

	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func TestSettledPatchReadsReplacementReferenceAtSameRevision(t *testing.T) {
	tr := &Transcript{loader: newLoader()}
	p := newPane(prepareThread)
	item := loaderItem("u1", "i1", "changes", 10)
	r := &row{entry: Entry{Thread: prepareThread, Kind: KindFileChange, Item: item}, pres: Presentation{Mode: ModeFull}}
	tr.loader.begin(state.Snapshot{}.View())
	tr.prepareRow(p, r)
	r.current = true
	tr.loader.begin(state.Snapshot{}.View())
	r.entry.Item.Header.Contents[0].ContentID = "patch-2"
	tr.prepareRow(p, r)
	for _, b := range tr.loader.wanted {
		if b.ref.ContentID == "patch-2" {
			return
		}
	}
	t.Fatal("settled row did not request the replacement patch")
}

func TestSettledMessageReplacesBodyWhenSnapshotReusesContentID(t *testing.T) {
	tr := &Transcript{loader: newLoader()}
	p := newPane(prepareThread)
	item := loaderItem("u1", "i1", "text", 3)
	r := &row{entry: Entry{Thread: prepareThread, Kind: KindAssistant, Item: item}, pres: Presentation{Mode: ModeFull}}
	ref := &item.Header.Contents[0]
	for _, text := range []string{"old", "new", "new text"} {
		ref.Source.HistoryID, ref.Digest = "snapshot-"+text, "digest-"+text
		size := uint64(len(text))
		ref.Total = loaderRef("text", size).Total
		tr.loader.begin(state.Snapshot{}.View())
		tr.prepareRow(p, r)
		b := tr.loader.wanted[0]
		if !b.complete() {
			tr.loader.consume(b, state.ContentPage{Total: size, Next: size, Data: []byte(text)})
			tr.prepareRow(p, r)
		}
		if r.sheet.source != text {
			t.Fatalf("snapshot shows %q, want %q", r.sheet.source, text)
		}
		if tr.loader.resident != cap(b.data) {
			t.Fatalf("resident bytes %d, want %d", tr.loader.resident, cap(b.data))
		}
		r.current = true
	}
}

func TestBodyDoesNotPinUnpresentedText(t *testing.T) {
	for _, evict := range []bool{false, true} {
		l := newLoader()
		l.begin(state.Snapshot{}.View())
		const size = 4096
		b := l.wantRef(prepareThread, state.ItemKey{Turn: "u1", Item: "i1"}, loaderRef("output", size), false)
		l.consume(b, state.ContentPage{Total: size, Next: size, Data: []byte(strings.Repeat("x", size))})
		backing := weak.Make(stringBacking(b.text()))
		if evict {
			l.presented = residentBudget
			l.evict()
		}
		runtime.GC()
		if backing.Value() != nil {
			t.Errorf("body retained uncharged text after collection, evicted=%v", evict)
		}
		runtime.KeepAlive(b)
	}
}
