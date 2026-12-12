package oauth

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	json "encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

type wireResponse struct {
	status int
	body   []byte
}

type object map[string]json.Value

func formTokenRequest(ctx context.Context, provider Provider, endpoint string, values url.Values) (object, error) {
	response, err := postFormWithHeaders(ctx, endpoint, providerHeaders(provider), values)
	return decodeTokenResponse(provider, response, err)
}

func jsonTokenRequest(ctx context.Context, provider Provider, endpoint string, values url.Values) (object, error) {
	response, err := postJSONWithHeaders(ctx, endpoint, providerHeaders(provider), values)
	return decodeTokenResponse(provider, response, err)
}

func decodeTokenResponse(provider Provider, response wireResponse, requestErr error) (object, error) {
	if requestErr != nil {
		return nil, fmt.Errorf("%s token request: %w", provider.ID, requestErr)
	}
	if statusErr := response.requireSuccess(); statusErr != nil {
		return nil, statusErr
	}
	decoded, decodeErr := response.object()
	if decodeErr != nil {
		return nil, decodeErr
	}
	return decoded, nil
}

func postFormWithHeaders(ctx context.Context, endpoint string, headers map[string]string, values url.Values) (wireResponse, error) {
	return postWithHeaders(ctx, endpoint, "application/x-www-form-urlencoded", headers, []byte(values.Encode()))
}

func postJSON(ctx context.Context, endpoint string, values url.Values) (wireResponse, error) {
	return postJSONWithHeaders(ctx, endpoint, nil, values)
}

func postJSONWithHeaders(ctx context.Context, endpoint string, headers map[string]string, values url.Values) (wireResponse, error) {
	body, err := encodeObject(values)
	if err != nil {
		return wireResponse{}, fmt.Errorf("encode oauth request: %w", err)
	}
	return postWithHeaders(ctx, endpoint, "application/json", headers, body)
}

func postWithHeaders(ctx context.Context, endpoint, contentType string, headers map[string]string, body []byte) (wireResponse, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return wireResponse{}, fmt.Errorf("create oauth request: %w", err)
	}
	request.Header.Set("Content-Type", contentType)
	request.Header.Set("Accept", "application/json")
	applyHeaders(request.Header, headers)
	return do(request)
}

func applyHeaders(target http.Header, headers map[string]string) {
	for key, value := range headers {
		target.Set(key, value)
	}
}

func rejectRedirect(*http.Request, []*http.Request) error {
	return errors.New("oauth endpoint redirect is not permitted")
}

func noRedirectClient(base *http.Client, timeout time.Duration) *http.Client {
	if base == nil {
		return &http.Client{Timeout: timeout, CheckRedirect: rejectRedirect}
	}
	copied := *base
	if copied.Timeout == 0 {
		copied.Timeout = timeout
	}
	copied.CheckRedirect = rejectRedirect
	return &copied
}

func get(ctx context.Context, endpoint string) (wireResponse, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return wireResponse{}, fmt.Errorf("create oauth request: %w", err)
	}
	request.Header.Set("Accept", "application/json")
	return do(request)
}

func do(request *http.Request) (wireResponse, error) {
	return doWith(noRedirectClient(nil, 30*time.Second), request)
}

func doWith(client *http.Client, request *http.Request) (wireResponse, error) {
	response, err := cmp.Or(client, http.DefaultClient).Do(request)
	if err != nil {
		return wireResponse{}, fmt.Errorf("send oauth request: %w", redactRequestQuery(err))
	}
	body, readErr := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	closeErr := response.Body.Close()
	if readErr != nil {
		return wireResponse{}, fmt.Errorf("read oauth response: %w", readErr)
	}
	if closeErr != nil {
		return wireResponse{}, fmt.Errorf("close oauth response: %w", closeErr)
	}
	if len(body) > maxResponseBytes {
		return wireResponse{}, errors.New("oauth response exceeds 1 MiB")
	}
	return wireResponse{status: response.StatusCode, body: body}, nil
}

func redactRequestQuery(err error) error {
	urlError, ok := errors.AsType[*url.Error](err)
	if !ok || urlError.URL == "" {
		return err
	}
	parsed, parseErr := url.Parse(urlError.URL)
	if parseErr != nil || parsed.RawQuery == "" {
		return err
	}
	redacted := *urlError
	parsed.RawQuery = "REDACTED"
	redacted.URL = parsed.String()
	return &redacted
}

func (response wireResponse) requireSuccess() error {
	if response.status < http.StatusOK || response.status >= http.StatusMultipleChoices {
		if code := response.errorCode(); code != "" {
			return fmt.Errorf("oauth endpoint returned HTTP %d: %s", response.status, code)
		}
		return fmt.Errorf("oauth endpoint returned HTTP %d", response.status)
	}
	return nil
}

func (response wireResponse) errorCode() string {
	decoded, err := decodeObject(response.body)
	if err != nil {
		return ""
	}
	code, _ := decoded.string("error")
	return strings.TrimSpace(code)
}

func (response wireResponse) object() (object, error) {
	decoded, err := decodeObject(response.body)
	if err != nil {
		return nil, fmt.Errorf("decode oauth response: %w", err)
	}
	return decoded, nil
}

func encodeObject(values url.Values) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	if err := encoder.WriteToken(json.BeginObject); err != nil {
		return nil, fmt.Errorf("write object start: %w", err)
	}
	for _, key := range slices.Sorted(maps.Keys(values)) {
		if err := encoder.WriteToken(json.String(key)); err != nil {
			return nil, fmt.Errorf("write object key: %w", err)
		}
		if err := encoder.WriteToken(json.String(values.Get(key))); err != nil {
			return nil, fmt.Errorf("write object value: %w", err)
		}
	}
	if err := encoder.WriteToken(json.EndObject); err != nil {
		return nil, fmt.Errorf("write object end: %w", err)
	}
	return buffer.Bytes(), nil
}

func decodeObject(data []byte) (object, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	opening, err := decoder.ReadToken()
	if err != nil {
		return nil, fmt.Errorf("read object start: %w", err)
	}
	if opening.Kind() != '{' {
		return nil, errors.New("oauth response is not a JSON object")
	}
	decoded := make(object)
	for decoder.PeekKind() != '}' {
		name, nameErr := decoder.ReadToken()
		if nameErr != nil {
			return nil, fmt.Errorf("read object key: %w", nameErr)
		}
		key := name.String()
		value, valueErr := decoder.ReadValue()
		if valueErr != nil {
			return nil, fmt.Errorf("read object value: %w", valueErr)
		}
		decoded[key] = value.Clone()
	}
	if _, closeErr := decoder.ReadToken(); closeErr != nil {
		return nil, fmt.Errorf("read object end: %w", closeErr)
	}
	if _, trailingErr := decoder.ReadValue(); !errors.Is(trailingErr, io.EOF) {
		return nil, errors.New("oauth response has trailing JSON")
	}
	return decoded, nil
}

func (decoded object) string(key string) (string, error) {
	value, ok := decoded[key]
	if !ok {
		return "", nil
	}
	if value.Kind() != '"' {
		return "", fmt.Errorf("oauth field %s is not a string", key)
	}
	decoder := json.NewDecoder(bytes.NewReader(value))
	token, err := decoder.ReadToken()
	if err != nil {
		return "", fmt.Errorf("decode oauth field %s: %w", key, err)
	}
	return token.String(), nil
}

func (decoded object) firstString(keys ...string) (string, error) {
	for _, key := range keys {
		value, err := decoded.string(key)
		if err != nil {
			return "", err
		}
		if value != "" {
			return value, nil
		}
	}
	return "", nil
}

func (decoded object) integer(key string) (int64, error) {
	value, ok := decoded[key]
	if !ok || value.Kind() == 'n' {
		return 0, nil
	}
	if value.Kind() == '"' {
		text, err := decoded.string(key)
		if err != nil {
			return 0, err
		}
		number, parseErr := strconv.ParseInt(text, 10, 64)
		if parseErr != nil {
			return 0, fmt.Errorf("decode oauth field %s: %w", key, parseErr)
		}
		return number, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(value))
	token, err := decoder.ReadToken()
	if err != nil {
		return 0, fmt.Errorf("decode oauth field %s: %w", key, err)
	}
	number, numberErr := token.Int()
	if numberErr != nil {
		return 0, fmt.Errorf("decode oauth field %s: %w", key, numberErr)
	}
	return number, nil
}

func (decoded object) boolean(key string) (bool, error) {
	value, ok := decoded[key]
	if !ok {
		return false, nil
	}
	if value.Kind() != 't' && value.Kind() != 'f' {
		return false, fmt.Errorf("oauth field %s is not a boolean", key)
	}
	return value.Kind() == 't', nil
}

type tokenFields struct {
	access    string
	refresh   string
	token     string
	idToken   string
	expiresIn int64
}

func readTokenFields(decoded object) (tokenFields, error) {
	access, err := decoded.firstString("access_token", "accessToken", "token")
	if err != nil {
		return tokenFields{}, fmt.Errorf("decode oauth access token: %w", err)
	}
	refresh, err := decoded.firstString("refresh_token", "refreshToken")
	if err != nil {
		return tokenFields{}, fmt.Errorf("decode oauth refresh token: %w", err)
	}
	tokenValue, err := decoded.string("token")
	if err != nil {
		return tokenFields{}, fmt.Errorf("decode oauth token: %w", err)
	}
	idToken, err := decoded.string("id_token")
	if err != nil {
		return tokenFields{}, fmt.Errorf("decode oauth id token: %w", err)
	}
	expiresIn, err := decoded.integer("expires_in")
	if err != nil {
		return tokenFields{}, fmt.Errorf("decode oauth expiry: %w", err)
	}
	return tokenFields{access: access, refresh: refresh, token: tokenValue, idToken: idToken, expiresIn: expiresIn}, nil
}

func tokenFromObject(decoded object, previousRefresh string) (Token, error) {
	fields, err := readTokenFields(decoded)
	if err != nil {
		return Token{}, err
	}
	if fields.access == "" {
		return Token{}, errors.New("oauth response has no access token")
	}
	identity := extractTokenIdentity(decoded, fields.access, fields.idToken)
	token := Token{
		Access:  fields.access,
		Refresh: cmp.Or(fields.refresh, previousRefresh, fields.token),
		Account: identity.account,
		Email:   identity.email,
		OrgID:   identity.orgID,
		OrgName: identity.orgName,
	}
	if fields.expiresIn > 0 {
		token.Expires = time.Now().Add(time.Duration(fields.expiresIn) * time.Second)
	} else {
		token.Expires = jwtExpiry(fields.access)
	}
	return token, nil
}

type tokenIdentity struct {
	account string
	email   string
	orgID   string
	orgName string
}

func extractTokenIdentity(decoded object, accessToken, idToken string) tokenIdentity {
	jsonIdentity := extractJSONIdentity(decoded)
	accessClaims := jwtClaims(accessToken)
	idClaims := jwtClaims(idToken)
	account := cmp.Or(
		jsonIdentity.account,
		jwtOpenAIAccount(accessClaims),
		jwtOpenAIAccount(idClaims),
		jwtFallbackAccount(idClaims),
		jwtFallbackAccount(accessClaims),
	)
	email := cmp.Or(
		jsonIdentity.email,
		jwtEmailFromClaims(accessClaims),
		jwtEmailFromClaims(idClaims),
	)
	return tokenIdentity{
		account: account,
		email:   email,
		orgID:   jsonIdentity.orgID,
		orgName: jsonIdentity.orgName,
	}
}

func extractJSONIdentity(decoded object) tokenIdentity {
	var identity tokenIdentity
	if accountObj, ok := nestedObject(decoded, "account"); ok {
		uuid, _ := optionalString(accountObj, "uuid")
		email, _ := firstOptionalString(accountObj, "email_address", "email")
		identity.account = strings.TrimSpace(uuid)
		identity.email = strings.ToLower(strings.TrimSpace(email))
	}
	if orgObj, ok := nestedObject(decoded, "organization"); ok {
		orgID, _ := firstOptionalString(orgObj, "uuid", "id")
		orgName, _ := optionalString(orgObj, "name")
		identity.orgID = strings.TrimSpace(orgID)
		identity.orgName = strings.TrimSpace(orgName)
	}
	return identity
}

func nestedObject(decoded object, key string) (object, bool) {
	raw, ok := decoded[key]
	if !ok || raw.Kind() != '{' {
		return nil, false
	}
	nested, err := decodeObject(raw)
	if err != nil {
		return nil, false
	}
	return nested, true
}

func jwtOpenAIAccount(claims object) string {
	authClaims, ok := nestedObject(claims, "https://api.openai.com/auth")
	if !ok {
		return ""
	}
	account, _ := optionalString(authClaims, "chatgpt_account_id")
	return strings.TrimSpace(account)
}

func jwtEmailFromClaims(claims object) string {
	if len(claims) == 0 {
		return ""
	}
	if profileClaims, ok := nestedObject(claims, "https://api.openai.com/profile"); ok {
		email, _ := optionalString(profileClaims, "email")
		if trimmed := strings.ToLower(strings.TrimSpace(email)); trimmed != "" {
			return trimmed
		}
	}
	email, _ := optionalString(claims, "email")
	return strings.ToLower(strings.TrimSpace(email))
}

func jwtFallbackAccount(claims object) string {
	if len(claims) == 0 {
		return ""
	}
	if email := jwtEmailFromClaims(claims); email != "" {
		return email
	}
	account, _ := firstOptionalString(claims, "user_id", "sub")
	return strings.TrimSpace(account)
}

func jwtSubject(raw string) string {
	claims := jwtClaims(raw)
	if len(claims) == 0 {
		return ""
	}
	sub, _ := claims.string("sub")
	return strings.TrimSpace(sub)
}

func jwtExpiry(raw string) time.Time {
	claims := jwtClaims(raw)
	if len(claims) == 0 {
		return time.Time{}
	}
	expires, err := claims.integer("exp")
	if err != nil || expires <= 0 {
		return time.Time{}
	}
	return time.Unix(expires, 0)
}

func jwtClaims(raw string) object {
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return nil
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil
	}
	claims, decodeErr := decodeObject(payload)
	if decodeErr != nil {
		return nil
	}
	return claims
}
