package auth_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/auth"
)

func TestStore_MultiSlotStorageBackwardCompatibleAndDeduplicated(t *testing.T) {
	home := t.TempDir()
	t.Setenv("ANTHROPIC_API_KEY", "")
	writeAuthFile(t, home, "auth.json", `{"anthropic":{"type":"oauth","access":"tok-first-12345","refresh":"ref-first-12345","email":"alice@example.com","account_id":"acct-a"}}`, 0o600)
	store := loadStore(t, home)

	mustAddStoreSlot(t, store, "anthropic", auth.Credential{Type: "oauth", Access: "tok-second-12345", Refresh: "ref-second-12345", Email: "bob@example.com", AccountID: "acct-b", OrgID: "org-2", Source: "login"})
	mustAddStoreSlot(t, store, "anthropic", auth.Credential{Type: "api_key", Key: "sk-ant-fallback-999", Source: "login"})
	mustAddStoreSlot(t, store, "anthropic", auth.Credential{Type: "oauth", Access: "tok-alice-v2-999", Refresh: "ref-alice-v2-999", Email: "alice@example.com", AccountID: "acct-a"})
	requirePrivateMode(t, filepath.Join(home, "auth.json"))

	reloaded := loadStore(t, home)
	checkReloadedSlots(t, reloaded)
	checkMaskAllSlots(t, reloaded)
}

func mustAddStoreSlot(t *testing.T, store *auth.Store, provider string, cred auth.Credential) {
	t.Helper()
	if err := store.AddSlot(provider, cred); err != nil {
		t.Fatalf("AddSlot(%s): %v", provider, err)
	}
}

func checkReloadedSlots(t *testing.T, reloaded *auth.Store) {
	t.Helper()
	slots, err := reloaded.StoredSlots(t.Context(), "anthropic")
	if err != nil || len(slots) != 3 {
		t.Fatalf("StoredSlots = %+v, %v; want 3 slots", slots, err)
	}
	got := [3]string{slots[0].Access, slots[1].AccountID, slots[2].Key}
	want := [3]string{"tok-alice-v2-999", "acct-b", "sk-ant-fallback-999"}
	if got != want {
		t.Fatalf("slots = %q, want %q", got, want)
	}
	primary, err := reloaded.Token(t.Context(), "anthropic")
	if err != nil || primary != slots[0] {
		t.Fatalf("primary Token = %+v, %v", primary, err)
	}
}

func checkMaskAllSlots(t *testing.T, reloaded *auth.Store) {
	t.Helper()
	const input = "a=tok-alice-v2-999 b=tok-second-12345 c=sk-ant-fallback-999"
	masked := reloaded.Mask(input)
	for _, secret := range []string{"tok-alice-v2-999", "tok-second-12345", "sk-ant-fallback-999"} {
		if strings.Contains(masked, secret) {
			t.Fatalf("slot secret %q leaked in masked output %q", secret, masked)
		}
	}
	unmasked, err := reloaded.UnmaskStrict(masked)
	if err != nil || unmasked != input {
		t.Fatalf("UnmaskStrict = %q, %v; want %q", unmasked, err, input)
	}
}

func TestStore_AdoptExternalChangesAndRemoveSlot(t *testing.T) {
	home := t.TempDir()
	t.Setenv("OPENAI_API_KEY", "")
	storeA := loadStore(t, home)
	storeB := loadStore(t, home)
	if err := storeA.AddSlot("openai", auth.Credential{Type: "api_key", Key: "sk-slot-one-1111"}); err != nil {
		t.Fatal(err)
	}
	if err := storeA.AddSlot("openai", auth.Credential{Type: "api_key", Key: "sk-slot-two-2222"}); err != nil {
		t.Fatal(err)
	}
	if err := storeB.AdoptExternalChanges(); err != nil {
		t.Fatalf("AdoptExternalChanges: %v", err)
	}
	slots, err := storeB.StoredSlots(t.Context(), "openai")
	if err != nil || len(slots) != 2 {
		t.Fatalf("storeB slots = %+v, %v", slots, err)
	}
	if err := storeB.RemoveSlot("openai", 0); err != nil {
		t.Fatalf("RemoveSlot: %v", err)
	}
	raw := readAuthJSON(t, home)
	if strings.Contains(raw, "sk-slot-one-1111") || !strings.Contains(raw, "sk-slot-two-2222") {
		t.Fatalf("auth.json after RemoveSlot = %s", raw)
	}
}

func TestStore_RefreshSlotUnderLockPreventsDoubleBurn(t *testing.T) {
	home := t.TempDir()
	storeA := loadStore(t, home)
	storeB := loadStore(t, home)
	initial := auth.Credential{Type: "oauth", Access: "expired-access", Refresh: "single-use-refresh-1", Expires: "2020-01-01T00:00:00Z", AccountID: "acct-1"}
	if err := storeA.SetCredential("chatgpt", initial); err != nil {
		t.Fatal(err)
	}
	var refreshCalls atomic.Int32
	refreshFn := func(_ context.Context, current auth.Credential) (auth.Credential, bool, error) {
		if current.Access != "expired-access" {
			return current, false, nil
		}
		refreshCalls.Add(1)
		current.Access = "fresh-access-2"
		current.Refresh = "single-use-refresh-2"
		current.Expires = "2099-01-01T00:00:00Z"
		return current, true, nil
	}

	var wg sync.WaitGroup
	results := make([]auth.Credential, 2)
	errs := make([]error, 2)
	start := make(chan struct{})
	for i, st := range []*auth.Store{storeA, storeB} {
		wg.Go(func() {
			<-start
			results[i], errs[i] = st.RefreshSlotUnderLock(t.Context(), "chatgpt", initial.IdentityKey(), refreshFn)
		})
	}
	close(start)
	wg.Wait()
	for i := range 2 {
		if errs[i] != nil {
			t.Fatalf("worker %d err: %v", i, errs[i])
		}
		if results[i].Access != "fresh-access-2" || results[i].Refresh != "single-use-refresh-2" {
			t.Fatalf("worker %d result = %+v", i, results[i])
		}
	}
	if got := refreshCalls.Load(); got != 1 {
		t.Fatalf("refresh calls across concurrent stores = %d, want 1", got)
	}
}

func TestStore_NewProviderEnvironmentOverrides(t *testing.T) {
	t.Setenv("META_API_KEY", "meta-env-key")
	t.Setenv("XAI_OAUTH_TOKEN", "xai-oauth-env-token")
	t.Setenv("XAI_API_KEY", "xai-api-env-key")
	t.Setenv("ZAI_API_KEY", "zai-env-key")
	store := loadStore(t, t.TempDir())

	requireEnvToken(t, store, "muse-code", auth.Credential{Type: "api_key", Key: "meta-env-key", Source: "env"})
	requireEnvToken(t, store, "xai", auth.Credential{Type: "oauth", Access: "xai-oauth-env-token", Source: "env"})
	t.Setenv("XAI_OAUTH_TOKEN", "")
	requireEnvToken(t, store, "xai", auth.Credential{Type: "api_key", Key: "xai-api-env-key", Source: "env"})
	requireEnvToken(t, store, "zai", auth.Credential{Type: "api_key", Key: "zai-env-key", Source: "env"})
}

func requireEnvToken(t *testing.T, store *auth.Store, provider string, want auth.Credential) {
	t.Helper()
	got, err := store.Token(t.Context(), provider)
	if err != nil || got != want {
		t.Fatalf("%s env = %+v, %v; want %+v", provider, got, err, want)
	}
}

func TestStore_RefreshSlotUnderLockResolvesByIdentityAfterRemove(t *testing.T) {
	home := t.TempDir()
	storeA := loadStore(t, home)
	storeB := loadStore(t, home)
	credA := auth.Credential{Type: "oauth", Access: "acc-a-1", Refresh: "ref-a-1", AccountID: "acct-a", Email: "a@example.com"}
	credB := auth.Credential{Type: "oauth", Access: "acc-b-1", Refresh: "ref-b-1", AccountID: "acct-b", Email: "b@example.com"}
	mustAddStoreSlot(t, storeA, "chatgpt", credA)
	mustAddStoreSlot(t, storeA, "chatgpt", credB)

	if err := storeB.RemoveSlot("chatgpt", 0); err != nil {
		t.Fatalf("RemoveSlot(0): %v", err)
	}
	refreshedB, err := storeA.RefreshSlotUnderLock(t.Context(), "chatgpt", credB.IdentityKey(), func(_ context.Context, current auth.Credential) (auth.Credential, bool, error) {
		if current.AccountID != "acct-b" {
			t.Errorf("wrong account loaded under lock: %+v", current)
		}
		current.Access = "acc-b-2"
		return current, true, nil
	})
	if err != nil || refreshedB.Access != "acc-b-2" {
		t.Fatalf("refresh shifted slot B = %+v, %v", refreshedB, err)
	}
	if _, missingErr := storeA.RefreshSlotUnderLock(t.Context(), "chatgpt", credA.IdentityKey(), func(_ context.Context, current auth.Credential) (auth.Credential, bool, error) {
		t.Errorf("removed slot A callback invoked with %+v", current)
		return current, false, nil
	}); !errors.Is(missingErr, auth.ErrNoCredential) {
		t.Fatalf("removed slot A err = %v, want ErrNoCredential", missingErr)
	}
}

func TestStore_ConcurrentRemoveSlotByIdentityRemovesOnlyTarget(t *testing.T) {
	home := t.TempDir()
	storeA := loadStore(t, home)
	storeB := loadStore(t, home)
	credA := auth.Credential{Type: "api_key", Key: "key-a"}
	credB := auth.Credential{Type: "api_key", Key: "key-b"}
	credC := auth.Credential{Type: "api_key", Key: "key-c"}
	for _, c := range []auth.Credential{credA, credB, credC} {
		mustAddStoreSlot(t, storeA, "openai", c)
	}
	results := make(chan slotRemoveOutcome, 2)
	targetID := credB.IdentityKey()
	go func() {
		c, err := storeA.RemoveSlotByIdentity("openai", targetID)
		results <- slotRemoveOutcome{cred: c, err: err}
	}()
	go func() {
		c, err := storeB.RemoveSlotByIdentity("openai", "openai:"+targetID)
		results <- slotRemoveOutcome{cred: c, err: err}
	}()
	r1, r2 := <-results, <-results
	assertConcurrentSlotRemoveResults(t, storeA, []slotRemoveOutcome{r1, r2})
}

type slotRemoveOutcome struct {
	cred auth.Credential
	err  error
}

func assertConcurrentSlotRemoveResults(t *testing.T, store *auth.Store, outcomes []slotRemoveOutcome) {
	t.Helper()
	successes, notFound := 0, 0
	for _, r := range outcomes {
		switch {
		case r.err == nil:
			successes++
			if r.cred.Key != "key-b" {
				t.Fatalf("removed wrong slot: %+v", r.cred)
			}
		case errors.Is(r.err, auth.ErrSlotNotFound):
			notFound++
		default:
			t.Fatalf("unexpected error: %v", r.err)
		}
	}
	if successes != 1 || notFound != 1 {
		t.Fatalf("concurrent remove outcomes: successes=%d notFound=%d, want 1 and 1", successes, notFound)
	}
	assertRemainingOpenAISlots(t, store)
}

func assertRemainingOpenAISlots(t *testing.T, store *auth.Store) {
	t.Helper()
	remaining, err := store.StoredSlots(t.Context(), "openai")
	if err != nil || len(remaining) != 2 || remaining[0].Key != "key-a" || remaining[1].Key != "key-c" {
		t.Fatalf("remaining slots = %+v, err=%v; want [key-a, key-c]", remaining, err)
	}
}
