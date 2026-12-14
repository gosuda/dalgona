package auth_test

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dal/auth"
)

func TestWorkersAIInvalidKeyReturnsLowercaseError(t *testing.T) {
	account, token, err := auth.ParseWorkersAIKey("bad:private-token")
	if account != "" || token != "" || err == nil || err.Error() != "enter the account ID, a colon, then the API token" {
		t.Fatal("invalid key must return no credential and a lowercase format error")
	}
}
