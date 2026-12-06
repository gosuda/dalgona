package rpcserver

import (
	"strings"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/rpc"

	"github.com/gosuda/dalgona/internal/dal/config"
)

func registerLive(t *testing.T, contents *liveContents, threadID string) string {
	t.Helper()
	key, err := contents.register(&liveRef{threadID: threadID, field: "text"})
	if err != nil {
		t.Fatalf("register a live reference: %v", err)
	}
	return key
}

func requireLive(t *testing.T, contents *liveContents, key string, now time.Time, what string) {
	t.Helper()
	ref, err := contents.lookup(key, now)
	if err != nil {
		t.Fatalf("%s: %v, want a live reference", what, err)
	}
	contents.release(ref)
}

func requireExpired(t *testing.T, contents *liveContents, key string, now time.Time, what string) {
	t.Helper()
	_, err := contents.lookup(key, now)
	if data, ok := rpc.ErrorDataOf(err); !ok || data.Kind != rpc.ErrorExpired {
		t.Fatalf("%s: error %v, want kind expired", what, err)
	}
}

func TestLiveReferencesKeepTheNewest4096(t *testing.T) {
	contents := newLiveContents()
	now := time.Now()
	keys := make([]string, 0, 4097)
	for range 4096 {
		keys = append(keys, registerLive(t, contents, "thread"))
	}
	requireLive(t, contents, keys[0], now, "the first of 4096 references")
	keys = append(keys, registerLive(t, contents, "thread"))
	requireExpired(t, contents, keys[1], now, "the least recently used reference after the 4097th")
	requireLive(t, contents, keys[0], now, "the reference read before the 4097th")
	requireLive(t, contents, keys[2], now, "the third reference")
	requireLive(t, contents, keys[4096], now, "the 4097th reference")
	if len(contents.refs) != 4096 {
		t.Fatalf("the connection holds %d references, want 4096", len(contents.refs))
	}
}

func TestCapacityPressureSkipsAPinnedLiveReference(t *testing.T) {
	contents := newLiveContents()
	now := time.Now()
	keys := make([]string, 0, 4098)
	for range 4096 {
		keys = append(keys, registerLive(t, contents, "thread"))
	}
	pinned, err := contents.lookup(keys[0], now)
	if err != nil {
		t.Fatalf("pin the first reference: %v", err)
	}
	for _, key := range keys[1:] {
		requireLive(t, contents, key, now, "a reference read after the pin")
	}
	keys = append(keys, registerLive(t, contents, "thread"))
	if _, ok := contents.refs[keys[0]]; !ok {
		t.Fatal("capacity pressure expired the least recently used reference while a read pinned it")
	}
	requireExpired(t, contents, keys[1], now, "the least recently used unpinned reference after the 4097th")
	contents.release(pinned)
	keys = append(keys, registerLive(t, contents, "thread"))
	requireExpired(t, contents, keys[0], now, "the released reference after the 4098th")
}

func TestLiveRegistrationFailsWhenEveryReferenceIsPinned(t *testing.T) {
	contents := newLiveContents()
	now := time.Now()
	for range 4096 {
		if _, err := contents.lookup(registerLive(t, contents, "thread"), now); err != nil {
			t.Fatalf("pin a reference: %v", err)
		}
	}
	_, err := contents.register(&liveRef{threadID: "thread", field: "text"})
	if data, ok := rpc.ErrorDataOf(err); !ok || data.Kind != rpc.ErrorLimitExceeded {
		t.Fatalf("a 4097th reference with 4096 pinned: error %v, want limit_exceeded", err)
	}
	if len(contents.refs) != 4096 {
		t.Fatalf("the connection holds %d references, want the 4096 pinned ones", len(contents.refs))
	}
}

func TestLiveReferenceMetadataStaysInside4MiB(t *testing.T) {
	contents := newLiveContents()
	now := time.Now()
	megabyte := strings.Repeat("t", 1<<20)
	keys := make([]string, 0, 4)
	for range 3 {
		keys = append(keys, registerLive(t, contents, megabyte))
	}
	for i, key := range keys {
		requireLive(t, contents, key, now, "one of three 1 MiB references "+string(rune('0'+i)))
	}
	keys = append(keys, registerLive(t, contents, megabyte))
	requireExpired(t, contents, keys[0], now, "the oldest 1 MiB reference after a fourth")
	for _, key := range keys[1:] {
		requireLive(t, contents, key, now, "a newer 1 MiB reference")
	}
	if contents.bytes > 4<<20 {
		t.Fatalf("live metadata holds %d bytes, want at most 4 MiB", contents.bytes)
	}
	_, err := contents.register(&liveRef{threadID: strings.Repeat("t", 4<<20)})
	if data, ok := rpc.ErrorDataOf(err); !ok || data.Kind != rpc.ErrorLimitExceeded {
		t.Fatalf("one reference above 4 MiB: error %v, want limit_exceeded", err)
	}
	requireLive(t, contents, keys[3], now, "a reference after the refused one")
}

func TestLiveReferenceExpiresAfterFiveIdleMinutes(t *testing.T) {
	contents := newLiveContents()
	idle := registerLive(t, contents, "thread")
	read := registerLive(t, contents, "thread")
	start := contents.refs[read].used
	requireLive(t, contents, read, start.Add(5*time.Minute), "a read at five minutes")
	requireLive(t, contents, read, start.Add(9*time.Minute), "a read four minutes after the last read")
	requireExpired(t, contents, idle, start.Add(5*time.Minute+time.Second), "a reference with no read for over five minutes")
	requireExpired(t, contents, read, start.Add(14*time.Minute+time.Second), "a reference last read at nine minutes")
	requireExpired(t, contents, read, start.Add(14*time.Minute+2*time.Second), "an expired reference read again")
	if len(contents.refs) != 0 || contents.bytes != 0 {
		t.Fatalf("expired references left %d entries and %d bytes", len(contents.refs), contents.bytes)
	}
}

func TestExpiredLiveReferenceKeepsTheConnectionOpen(t *testing.T) {
	r := newRig(t, config.ApprovalYolo)
	s, c := manualNativeServer(t, r)
	threadID := c.startThread(r)
	r.llm.push(llmReply{body: sseText("still here")})
	c.ok("turn/start", prompt(threadID, "hi"), nil)
	completed := c.awaitEvent("item/completed", func(event rpc.Event) bool { return eventItem(t, event).Type == rpc.KindAgent })
	c.awaitEvent("turn/completed", nil)
	ref, ok := contentField(eventItem(t, completed), "text")
	if !ok {
		t.Fatal("agent item has no text reference")
	}
	if got := c.readContent(ref); string(got) != "still here" {
		t.Fatalf("live read = %q", got)
	}
	contents := s.native.Load().contents
	contents.mu.Lock()
	contents.refs[ref.ContentID].used = time.Now().Add(-5*time.Minute - time.Second)
	contents.mu.Unlock()
	query := map[string]any{"source": ref.Source, "contentId": ref.ContentID}
	_ = c.failsWith("dalgona/history/content/read", query, rpc.ErrorExpired)
	_ = c.failsWith("dalgona/history/content/read", query, rpc.ErrorExpired)
	snapshot, ok := contentField(pageItemHeader(t, c, threadID, rpc.KindAgent), "text")
	if !ok || snapshot.Digest != ref.Digest {
		t.Fatalf("snapshot reference = %+v after the live one expired, want digest %s", snapshot, ref.Digest)
	}
	if got := c.readContent(snapshot); string(got) != "still here" {
		t.Fatalf("snapshot read on the same connection = %q", got)
	}
}
