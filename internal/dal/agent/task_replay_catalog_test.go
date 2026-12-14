package agent

import (
	"testing"
	"time"

	"github.com/gosuda/dalgona/dal/model"
)

func TestLateEmptyCatalogCannotEvictNewAccount(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withCatalog(t))
	if err := h.cfg.Auth.SetAPIKey("stub", "sk-stub-test-key-0001"); err != nil {
		t.Fatal(err)
	}
	old := h.host.catalogIdentity(t.Context(), "stub")
	clock := h.host.clock
	h.host.clock = func() time.Time {
		if err := h.cfg.Auth.SetAPIKey("stub", "sk-stub-test-key-0002"); err != nil {
			t.Fatal(err)
		}
		h.host.cacheModels("stub", []model.Model{{ID: "current"}}, time.Time{})
		return clock()
	}
	published := h.host.storeCatalog(t.Context(), "stub", old, nil)
	h.host.clock = clock
	if _, reason := h.host.mentionedModel(t.Context(), "", "stub/current"); reason != "" || published {
		t.Fatalf("current model visible = %t, stale result published = %t", reason == "", published)
	}
}
