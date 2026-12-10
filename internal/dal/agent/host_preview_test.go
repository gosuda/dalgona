package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
)

func threadPreviewOf(t *testing.T, host *Host, id string) string {
	t.Helper()
	for _, item := range host.AllThreads() {
		if item.ID == id {
			return item.Preview
		}
	}
	t.Fatalf("thread %s missing from AllThreads", id)
	return ""
}

func firstTextBlobSHA(t *testing.T, events []event.Seqd) string {
	t.Helper()
	for _, rec := range events {
		if msg, ok := rec.Event.(event.UserMessage); ok && msg.TextBlob != nil {
			return msg.TextBlob.Blob
		}
	}
	t.Fatal("large prompt was not stored in a blob")
	return ""
}

func TestResolvePreviewPrefersEarliestBlob(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.model.push(text("ok1"), text("ok2"))
	thread := h.start()
	longPrompt := "blobbed-prefix-" + strings.Repeat("x", event.MaxInlineBytes+128)
	h.submit(thread, longPrompt)
	h.waitIdle(thread)
	h.submit(thread, "second")
	h.waitIdle(thread)

	id := thread.ID()
	got := threadPreviewOf(t, h.host, id)
	if !strings.HasPrefix(got, "blobbed-prefix-") || utf8.RuneCountInString(got) != 80 {
		t.Fatalf("preview = %q (runes=%d), want 80-rune prefix of earliest blobbed prompt", got, utf8.RuneCountInString(got))
	}
	blobSHA := firstTextBlobSHA(t, h.events(id))
	if err := os.Remove(filepath.Join(h.home, "blobs", blobSHA)); err != nil {
		t.Fatal(err)
	}
	if err := h.host.Close(); err != nil {
		t.Fatal(err)
	}
	h.host = h.newHost()
	if fallback := threadPreviewOf(t, h.host, id); fallback != "second" {
		t.Fatalf("preview after missing blob = %q, want %q", fallback, "second")
	}
}
