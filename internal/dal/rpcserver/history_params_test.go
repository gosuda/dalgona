package rpcserver

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"

	"github.com/gosuda/dalgona/internal/dal/config"
)

func TestHistoryPageDefaultsToTwentyOlderTurns(t *testing.T) {
	q := pageQuery{historyID: "h"}
	if !q.valid() || q.limit != 20 || q.direction != "older" {
		t.Fatalf("an empty page query = limit %d direction %q, want 20 older", q.limit, q.direction)
	}
}

func TestHistoryRejectsBadCursorsAndRangesBeforeStorage(t *testing.T) {
	r := newRig(t, config.ApprovalYolo)
	c := r.connectNative(ServeOptions{})
	other := r.connectNative(ServeOptions{})
	threadID := c.startThread(r)
	reply := strings.Repeat("blob text ", 8000)
	r.llm.push(llmReply{body: sseText(reply)})
	c.ok("turn/start", prompt(threadID, "hi"), nil)
	c.awaitEvent("turn/completed", nil)
	var snap, foreign, elsewhere rpc.HistorySnapshot
	c.ok("dalgona/history/open", map[string]string{"threadId": threadID}, &snap)
	c.ok("dalgona/history/open", map[string]string{"threadId": threadID}, &foreign)
	other.ok("dalgona/history/open", map[string]string{"threadId": threadID}, &elsewhere)
	var page rpc.HistoryPage
	c.ok("dalgona/history/page", map[string]any{"historyId": snap.HistoryID, "limit": 100}, &page)
	ref, ok := rpc.ContentReference{}, false
	for _, turn := range page.Turns {
		for _, header := range turn.Items {
			if header.Type == rpc.KindAgent {
				ref, ok = contentField(header, "text")
			}
		}
	}
	if !ok || ref.Total != "80000" {
		t.Fatalf("snapshot text reference = %+v, want 80000 bytes", ref)
	}
	if err := os.Remove(filepath.Join(r.home, "blobs", sha256Hex(reply))); err != nil {
		t.Fatal(err)
	}
	pages := map[string]map[string]any{
		"limit 101":                  {"historyId": snap.HistoryID, "limit": 101},
		"limit -1":                   {"historyId": snap.HistoryID, "limit": -1},
		"direction sideways":         {"historyId": snap.HistoryID, "direction": "sideways"},
		"no historyId":               {"limit": 1},
		"malformed cursor":           {"historyId": snap.HistoryID, "cursor": "garbage"},
		"cursor of another snapshot": {"historyId": snap.HistoryID, "cursor": foreign.NewestCursor},
	}
	for name, params := range pages {
		t.Run("page "+name, func(t *testing.T) { _ = c.failsWith("dalgona/history/page", params, rpc.ErrorInvalidParams) })
	}
	_ = c.failsWith("dalgona/history/page", map[string]any{"historyId": elsewhere.HistoryID}, rpc.ErrorExpired)
	source := map[string]any{"kind": "snapshot", "historyId": snap.HistoryID}
	reads := map[string]map[string]any{
		"limit 256 KiB + 1":      {"source": source, "contentId": ref.ContentID, "limit": 256<<10 + 1},
		"limit -1":               {"source": source, "contentId": ref.ContentID, "limit": -1},
		"offset past total":      {"source": source, "contentId": ref.ContentID, "offset": "80001"},
		"malformed contentId":    {"source": source, "contentId": "garbage"},
		"contentId of no turn":   {"source": source, "contentId": "9.0.text"},
		"contentId of no item":   {"source": source, "contentId": "0.999.text"},
		"contentId of no field":  {"source": source, "contentId": strings.TrimSuffix(ref.ContentID, "text") + "nofield"},
		"contentId over 128":     {"source": source, "contentId": strings.Repeat("0", 129)},
		"unknown source kind":    {"source": map[string]any{"kind": "file", "historyId": snap.HistoryID}, "contentId": ref.ContentID},
		"blob path as contentId": {"source": source, "contentId": "blobs/" + sha256Hex(reply)},
	}
	for name, params := range reads {
		t.Run("read "+name, func(t *testing.T) { _ = c.failsWith("dalgona/history/content/read", params, rpc.ErrorInvalidParams) })
	}
	foreignSource := map[string]any{"kind": "snapshot", "historyId": elsewhere.HistoryID}
	_ = c.failsWith("dalgona/history/content/read", map[string]any{"source": foreignSource, "contentId": ref.ContentID}, rpc.ErrorExpired)
	_ = c.failsWith("dalgona/history/content/read", map[string]any{"source": source, "contentId": ref.ContentID, "limit": 256 << 10}, rpc.ErrorUnavailable)
}

func TestHistoryZeroLengthContentReadsAsZero(t *testing.T) {
	r := newRig(t, config.ApprovalYolo)
	c := r.connectNative(ServeOptions{})
	threadID := c.startThread(r)
	r.llm.push(llmReply{body: sseText("ok")})
	c.ok("turn/start", prompt(threadID, ""), nil)
	c.awaitEvent("turn/completed", nil)
	empty, ok := contentField(pageItemHeader(t, c, threadID, rpc.KindUser), "text")
	if !ok || empty.Total != "0" {
		t.Fatalf("empty prompt reference = %+v, want 0 bytes", empty)
	}
	var zero rpc.ContentChunk
	c.ok("dalgona/history/content/read", map[string]any{"source": empty.Source, "contentId": empty.ContentID}, &zero)
	if zero != (rpc.ContentChunk{Offset: "0", Next: "0", Total: "0", Digest: sha256Hex("")}) {
		t.Fatalf("zero-length read = %+v, want offset, next and total \"0\"", zero)
	}
}

func TestHistoryContentReadsDefaultTo64KiBAndAllow256KiB(t *testing.T) {
	r := newRig(t, config.ApprovalYolo)
	c := r.connectNative(ServeOptions{})
	threadID := c.startThread(r)
	reply := strings.Repeat("0123456789abcdef", 20<<10)
	r.llm.push(llmReply{body: sseText(reply)})
	c.ok("turn/start", prompt(threadID, "hi"), nil)
	c.awaitEvent("turn/completed", nil)
	ref, ok := contentField(pageItemHeader(t, c, threadID, rpc.KindAgent), "text")
	if !ok || ref.Total != "327680" {
		t.Fatalf("snapshot text reference = %+v, want 327680 bytes", ref)
	}
	cases := []struct {
		params map[string]any
		from   int
		to     int
	}{
		{map[string]any{}, 0, 65536},
		{map[string]any{"limit": 256 << 10}, 0, 262144},
		{map[string]any{"offset": "262144", "limit": 256 << 10}, 262144, 327680},
		{map[string]any{"offset": "327680"}, 327680, 327680},
	}
	for _, tc := range cases {
		tc.params["source"] = ref.Source
		tc.params["contentId"] = ref.ContentID
		var chunk rpc.ContentChunk
		c.ok("dalgona/history/content/read", tc.params, &chunk)
		want := rpc.ContentChunk{
			DataBase64: base64.StdEncoding.EncodeToString([]byte(reply[tc.from:tc.to])), Offset: strconv.Itoa(tc.from),
			Next: strconv.Itoa(tc.to), Total: "327680", Digest: ref.Digest,
		}
		if chunk != want {
			t.Fatalf("read %v = offset %s next %s total %s, want bytes %d..%d of 327680", tc.params, chunk.Offset, chunk.Next, chunk.Total, tc.from, tc.to)
		}
	}
}
