package agent

import (
	"strings"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/auth"
	model "github.com/gosuda/dalgona/llm"
)

func TestMaskedModelMentionOmittedFromJournalAndRequest(t *testing.T) {
	t.Parallel()
	const secret = "private-model-42"
	store, err := auth.NewWithPatterns(t.TempDir(), []string{secret, `^openai/hidden-model$`})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetAPIKey("openai", "sk-catalog-test-key-0001"); err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, func(h *harness) { h.cfg.Auth = store })
	h.host.cacheModels("openai", []model.Model{{ID: secret}, {ID: "hidden-model"}, {ID: "public-model"}}, time.Time{})
	thread := h.start()
	h.submit(thread, "compare @openai/private-model-42 @openai/hidden-model @openai/public-model")
	h.waitIdle(thread)
	checkMaskedJournalMentions(t, h.events(thread.ID()), secret)
	text := strings.Join(userTexts(h.model.request(0)), "\n")
	if strings.Contains(text, secret) || !strings.Contains(text, `<model-mention ids="openai/public-model"`) {
		t.Errorf("request exposed masked model or lost public model: %q", text)
	}
}

func checkMaskedJournalMentions(t *testing.T, records []event.Seqd, secret string) {
	t.Helper()
	for _, item := range records {
		message, ok := item.Event.(event.UserMessage)
		if !ok {
			continue
		}
		if strings.Contains(message.Text, secret) || len(message.Mentions) != 1 || message.Mentions[0].Model != "openai/public-model" {
			t.Errorf("journal retained masked model or lost public model: %q %+v", message.Text, message.Mentions)
		}
	}
}

func TestReplayOmitsMaskedModelMention(t *testing.T) {
	t.Parallel()
	store, err := auth.NewWithPatterns(t.TempDir(), []string{"private-model-42"})
	if err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, func(h *harness) { h.cfg.Auth = store })
	b := transcript{host: h.host}
	text := b.renderUser(event.UserMessage{Text: "compare", Mentions: []event.Mention{{Model: "openai/private-model-42"}}})
	if b.err != nil || text != "compare" {
		t.Fatalf("replayed masked model annotation: %q, %v", text, b.err)
	}
}
