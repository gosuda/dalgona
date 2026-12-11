package oauth

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	cursorKeyExchangeURL  = "https://api2.cursor.sh/auth/exchange_user_api_key"
	cursorRefreshEndpoint = "https://api2.cursor.sh/oauth/token"
	cursorDPoPPrefix      = "session_rt_"
	cursorDashboardPrefix = "crsr_"
	cursorFallbackExpiry  = 55 * time.Minute
)

type cursorPollState uint8

const (
	cursorPollComplete cursorPollState = iota
	cursorPollPending
	cursorPollRateLimited
	cursorPollRejected
	cursorPollTransient
)

func CursorPoll(ctx context.Context, provider Provider, open func(string) error, _ func(context.Context) (string, error)) (Token, error) {
	verifier, challenge, err := verifierPair()
	if err != nil {
		return Token{}, fmt.Errorf("oauth Cursor verifier: %w", err)
	}
	identifier, err := cursorUUID()
	if err != nil {
		return Token{}, fmt.Errorf("oauth Cursor UUID: %w", err)
	}
	deepLink, err := url.Parse(provider.AuthorizeURL)
	if err != nil {
		return Token{}, fmt.Errorf("parse Cursor deep link: %w", err)
	}
	query := deepLink.Query()
	query.Set("challenge", challenge)
	query.Set("uuid", identifier)
	query.Set("mode", "login")
	query.Set("redirectTarget", "cli")
	deepLink.RawQuery = query.Encode()
	if openErr := open(deepLink.String()); openErr != nil {
		return Token{}, fmt.Errorf("open Cursor deep link: %w", openErr)
	}
	return pollCursor(ctx, provider, identifier, verifier)
}

func CursorRefresh(ctx context.Context, provider Provider, refresh string) (Token, error) {
	if refresh == "" {
		return Token{}, errors.New("cursor token refresh failed: no refresh token stored; run login again")
	}
	if strings.HasPrefix(refresh, cursorDashboardPrefix) {
		return refreshCursorDashboardKey(ctx, provider, refresh)
	}
	if strings.HasPrefix(refresh, cursorDPoPPrefix) {
		return Token{}, errors.New("invalid_grant: Cursor DPoP-bound refresh token cannot renew; run /login cursor again")
	}
	return refreshCursorSession(ctx, provider, refresh)
}

func refreshCursorDashboardKey(ctx context.Context, provider Provider, refresh string) (Token, error) {
	endpoint := cmp.Or(provider.KeyExchangeURL, cursorKeyExchangeURL)
	headers := maps.Clone(provider.ExtraHeaders)
	if headers == nil {
		headers = make(map[string]string, 1)
	}
	headers["Authorization"] = "Bearer " + refresh
	response, err := postWithHeaders(ctx, endpoint, "application/json", headers, []byte("{}"))
	decoded, err := decodeTokenResponse(provider, response, err)
	if err != nil {
		return Token{}, err
	}
	return finishCursorRefresh(decoded, refresh)
}

func refreshCursorSession(ctx context.Context, provider Provider, refresh string) (Token, error) {
	endpoint := cmp.Or(provider.RefreshURL, provider.TokenURL, cursorRefreshEndpoint)
	provider.ClientID = cmp.Or(provider.ClientID, cursorPublicID)
	decoded, err := jsonTokenRequest(ctx, provider, endpoint, refreshValues(provider, refresh))
	if err != nil {
		return Token{}, err
	}
	return finishCursorRefresh(decoded, refresh)
}

func finishCursorRefresh(decoded object, refresh string) (Token, error) {
	if logoutErr := checkLogoutMarker(decoded); logoutErr != nil {
		return Token{}, logoutErr
	}
	token, err := tokenFromObject(decoded, refresh)
	if err != nil {
		return Token{}, err
	}
	return applyCursorFallbackExpiry(token), nil
}

func applyCursorFallbackExpiry(token Token) Token {
	if token.Expires.IsZero() {
		token.Expires = time.Now().Add(cursorFallbackExpiry)
	}
	return token
}

func cursorUUID() (string, error) {
	buffer := make([]byte, 16)
	if _, err := rand.Read(buffer); err != nil {
		return "", fmt.Errorf("read Cursor UUID bytes: %w", err)
	}
	buffer[6] = buffer[6]&0x0f | 0x40
	buffer[8] = buffer[8]&0x3f | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		buffer[0:4], buffer[4:6], buffer[6:8], buffer[8:10], buffer[10:16]), nil
}

func pollCursor(ctx context.Context, provider Provider, identifier, verifier string) (Token, error) {
	delay := time.Second
	consecutiveErrors := 0
	for range 150 {
		if waitErr := wait(ctx, delay); waitErr != nil {
			return Token{}, waitErr
		}
		token, state, err := cursorPollAttempt(ctx, provider, identifier, verifier)
		switch state {
		case cursorPollComplete:
			return token, nil
		case cursorPollPending:
			consecutiveErrors = 0
			delay = min(delay*6/5, 10*time.Second)
		case cursorPollRateLimited:
			delay = min(delay*6/5, 10*time.Second)
		case cursorPollRejected:
			return Token{}, err
		case cursorPollTransient:
			consecutiveErrors++
			if consecutiveErrors >= 3 {
				return Token{}, fmt.Errorf("too many consecutive errors during Cursor auth polling: %w", err)
			}
		}
	}
	return Token{}, errors.New("cursor authentication polling timeout")
}

func cursorPollAttempt(ctx context.Context, provider Provider, identifier, verifier string) (Token, cursorPollState, error) {
	endpoint, err := url.Parse(provider.PollURL)
	if err != nil {
		return Token{}, cursorPollRejected, fmt.Errorf("parse Cursor poll URL: %w", err)
	}
	query := endpoint.Query()
	query.Set("uuid", identifier)
	query.Set("verifier", verifier)
	endpoint.RawQuery = query.Encode()
	response, err := get(ctx, endpoint.String())
	if err != nil {
		return Token{}, cursorPollTransient, err
	}
	return classifyCursorPollResponse(response)
}

func classifyCursorPollResponse(response wireResponse) (Token, cursorPollState, error) {
	switch response.status {
	case http.StatusNotFound:
		return Token{}, cursorPollPending, nil
	case http.StatusTooManyRequests:
		return Token{}, cursorPollRateLimited, nil
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusGone:
		return Token{}, cursorPollRejected, fmt.Errorf("cursor login rejected: %w", response.requireSuccess())
	}
	if statusErr := response.requireSuccess(); statusErr != nil {
		return Token{}, cursorPollTransient, statusErr
	}
	decoded, err := response.object()
	if err != nil {
		return Token{}, cursorPollTransient, err
	}
	token, err := tokenFromObject(decoded, "")
	if err != nil {
		return Token{}, cursorPollTransient, err
	}
	return applyCursorFallbackExpiry(token), cursorPollComplete, nil
}
