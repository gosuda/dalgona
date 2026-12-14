package auth_test

import (
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/auth"
)

func TestWorkersAIEnvironmentRequiresBothPartsAndNeverUsesRunnerToken(t *testing.T) {
	const account = "0123456789abcdef0123456789abcdef"
	t.Setenv("DALGONA_CLOUDFLARE_TOKEN", "runner-secret")
	t.Setenv("CLOUDFLARE_ACCOUNT_ID", account)
	t.Setenv("CLOUDFLARE_API_TOKEN", "")
	store := loadStore(t, t.TempDir())
	if _, ok := store.EnvCredential(auth.WorkersAI, ""); ok {
		t.Fatal("accepted an account with no API token")
	}
	t.Setenv("CLOUDFLARE_ACCOUNT_ID", "")
	t.Setenv("CLOUDFLARE_API_TOKEN", "workers-token")
	if _, ok := store.EnvCredential(auth.WorkersAI, ""); ok {
		t.Fatal("accepted a token with no account")
	}
	t.Setenv("CLOUDFLARE_ACCOUNT_ID", account)
	cred, ok := store.EnvCredential(auth.WorkersAI, "")
	if !ok || cred.Key != account+":workers-token" {
		t.Fatal("did not pair the Workers AI account with its API token")
	}
}

func TestWorkersAIRejectsCombinedKeyInAccountVariable(t *testing.T) {
	t.Setenv("CLOUDFLARE_ACCOUNT_ID", "0123456789abcdef0123456789abcdef:pasted-token")
	store := loadStore(t, t.TempDir())
	for _, token := range []string{"", "separate-token"} {
		t.Setenv("CLOUDFLARE_API_TOKEN", token)
		if _, ok := store.EnvCredential(auth.WorkersAI, ""); ok {
			t.Error("accepted a combined key instead of a standalone account ID")
		}
	}
}

func TestWorkersAIStoredKeyMasksThePairAndEachPart(t *testing.T) {
	const account, token = "0123456789abcdef0123456789abcdef", "workers-test:token"
	store := loadStore(t, t.TempDir())
	mustAddStoreSlot(t, store, auth.WorkersAI, auth.Credential{Type: "api_key", Key: account + ":" + token})
	input := account + ":" + token + " /accounts/" + account + " Bearer " + token
	masked := store.Mask(input)
	if strings.Contains(masked, account) || strings.Contains(masked, token) || store.Unmask(masked) != input {
		t.Fatal("failed to mask or restore the combined and separated values")
	}
}
