package oauth

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

const (
	museKeyTimeout = 20 * time.Second
	museAPIVersion = "1.0.0"
)

func AttachMuseCodeKey(ctx context.Context, provider Provider, existing Token) (Token, error) {
	if existing.Access != "" && existing.Refresh != "" && existing.Access != existing.Refresh {
		return existing, nil
	}
	return ExchangeMuseCodeKey(ctx, provider, existing.Access, true)
}

func ExchangeMuseCodeKey(ctx context.Context, provider Provider, oauthAccessToken string, onboard bool) (Token, error) {
	return exchangeMuseCodeKeyWith(ctx, nil, provider, oauthAccessToken, onboard)
}

func exchangeMuseCodeKeyWith(ctx context.Context, client *http.Client, provider Provider, oauthAccessToken string, onboard bool) (Token, error) {
	endpoint := cmp.Or(provider.KeyExchangeURL, "https://api.meta.ai/muse-code/key")
	payload := []byte("{}")
	if onboard {
		payload = []byte(`{"onboard":true}`)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return Token{}, fmt.Errorf("muse-code key request: %w", err)
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Authorization", "Bearer "+oauthAccessToken)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("x-api-version", cmp.Or(provider.ExtraHeaders["x-api-version"], museAPIVersion))
	response, err := doWith(noRedirectClient(client, museKeyTimeout), request)
	if err != nil {
		return Token{}, fmt.Errorf("muse-code key exchange: %w", err)
	}
	if statusErr := response.requireSuccess(); statusErr != nil {
		return Token{}, fmt.Errorf("muse-code key exchange: %w", statusErr)
	}
	decoded, err := response.object()
	if err != nil {
		return Token{}, fmt.Errorf("muse-code key response: %w", err)
	}
	return decodeMuseCodeToken(decoded, oauthAccessToken)
}

func decodeMuseCodeToken(decoded object, oauthAccessToken string) (Token, error) {
	if err := checkMuseSubscriptionActive(decoded); err != nil {
		return Token{}, err
	}
	apiKey, err := decoded.string("api_key")
	if err != nil {
		return Token{}, fmt.Errorf("muse-code api_key: %w", err)
	}
	apiKey = strings.TrimSpace(apiKey)
	if apiKey == "" {
		return Token{}, museMissingKeyError(decoded)
	}
	email, account, err := readMuseIdentity(decoded)
	if err != nil {
		return Token{}, err
	}
	return Token{
		Access:  apiKey,
		Refresh: oauthAccessToken,
		Account: account,
		Email:   email,
	}, nil
}

func checkMuseSubscriptionActive(decoded object) error {
	value, ok := decoded["is_subs_active"]
	if !ok || value.Kind() == 'n' {
		return nil
	}
	active, err := decoded.boolean("is_subs_active")
	if err != nil {
		return fmt.Errorf("muse-code subscription status: %w", err)
	}
	if !active {
		return errors.New("invalid_grant: Muse Code subscription is inactive")
	}
	return nil
}

func museMissingKeyError(decoded object) error {
	requirePayment, err := optionalBool(decoded, "require_payment")
	if err != nil {
		return fmt.Errorf("muse-code payment status: %w", err)
	}
	actionURL, err := firstOptionalString(decoded, "action_url", "require_payment_action_url")
	if err != nil {
		return fmt.Errorf("muse-code action URL: %w", err)
	}
	if requirePayment || actionURL != "" {
		if actionURL != "" {
			return fmt.Errorf("muse-code subscription is required: %s", actionURL)
		}
		return errors.New("muse-code subscription is required")
	}
	return errors.New("muse-code key response is missing api_key")
}

func readMuseIdentity(decoded object) (string, string, error) {
	email, err := optionalString(decoded, "user_email")
	if err != nil {
		return "", "", fmt.Errorf("muse-code user_email: %w", err)
	}
	userID, err := optionalString(decoded, "user_id")
	if err != nil {
		return "", "", fmt.Errorf("muse-code user_id: %w", err)
	}
	email = strings.ToLower(strings.TrimSpace(email))
	account := cmp.Or(strings.TrimSpace(userID), email)
	if account == "" {
		return "", "", errors.New("muse-code key response is missing a stable account identity")
	}
	return email, account, nil
}

func optionalString(decoded object, key string) (string, error) {
	value, ok := decoded[key]
	if !ok || value.Kind() == 'n' {
		return "", nil
	}
	return decoded.string(key)
}

func firstOptionalString(decoded object, keys ...string) (string, error) {
	for _, key := range keys {
		value, err := optionalString(decoded, key)
		if err != nil {
			return "", err
		}
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed, nil
		}
	}
	return "", nil
}

func optionalBool(decoded object, key string) (bool, error) {
	value, ok := decoded[key]
	if !ok || value.Kind() == 'n' {
		return false, nil
	}
	return decoded.boolean(key)
}
