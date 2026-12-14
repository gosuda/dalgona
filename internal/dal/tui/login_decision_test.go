package tui

import "testing"

func TestLoginKeyEntryIdentifiesDecisionVendor(t *testing.T) {
	provider := keyProvider("nace", "The API key starts with nace_sk_.")
	provider.DisplayName = "Nace"
	m := openKeyEntry(t, provider)
	assertContains(t, dockText(m), provider.DisplayName, provider.KeyHint)
}
