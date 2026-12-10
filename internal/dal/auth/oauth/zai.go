package oauth

import (
	"bytes"
	"cmp"
	"context"
	json "encoding/json/jsontext"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	zaiKeyName        = "dalgona"
	zaiRequestTimeout = 30 * time.Second
)

type zaiCodeGrant struct {
	code        string
	redirectURI string
	state       string
}

type zaiExchangeResult struct {
	accessToken string
	accountID   string
	email       string
}

func ExchangeZAI(ctx context.Context, provider Provider, code, redirectURI, state string) (Token, error) {
	return exchangeZAIWith(ctx, nil, provider, zaiCodeGrant{code: code, redirectURI: redirectURI, state: state})
}

func exchangeZAIWith(ctx context.Context, client *http.Client, provider Provider, grant zaiCodeGrant) (Token, error) {
	values := url.Values{
		"provider":     {"zai"},
		"code":         {grant.code},
		"redirect_uri": {grant.redirectURI},
		"state":        {grant.state},
	}
	body, err := encodeObject(values)
	if err != nil {
		return Token{}, fmt.Errorf("zai encode code exchange: %w", err)
	}
	raw, err := zaiPostJSON(ctx, client, provider.TokenURL, body, "")
	if err != nil {
		return Token{}, fmt.Errorf("zai token exchange: %w", err)
	}
	exchanged, err := decodeZAICodeExchange(raw)
	if err != nil {
		return Token{}, err
	}
	durableKey, err := mintZAIAPIKey(ctx, client, provider, exchanged.accessToken)
	if err != nil {
		return Token{}, err
	}
	return Token{
		Access:  durableKey,
		Account: exchanged.accountID,
		Email:   exchanged.email,
	}, nil
}

func decodeZAICodeExchange(raw []byte) (zaiExchangeResult, error) {
	data, err := unwrapZAIEnvelope(raw, "token exchange")
	if err != nil {
		return zaiExchangeResult{}, err
	}
	root, err := decodeObject(data)
	if err != nil {
		return zaiExchangeResult{}, fmt.Errorf("zai token exchange payload: %w", err)
	}
	access, err := readNestedString(root, "zai", "access_token")
	if err != nil {
		return zaiExchangeResult{}, fmt.Errorf("zai access token: %w", err)
	}
	if access == "" {
		return zaiExchangeResult{}, errors.New("zai token exchange returned no access_token")
	}
	userID, _ := readNestedString(root, "user", "id")
	email, _ := readNestedString(root, "user", "email")
	return zaiExchangeResult{
		accessToken: access,
		accountID:   strings.TrimSpace(userID),
		email:       strings.ToLower(strings.TrimSpace(email)),
	}, nil
}

func mintZAIAPIKey(ctx context.Context, client *http.Client, provider Provider, oauthToken string) (string, error) {
	bizToken, err := zaiBusinessLogin(ctx, client, provider, oauthToken)
	if err != nil {
		return "", err
	}
	bizBase := strings.TrimRight(cmp.Or(provider.BusinessBaseURL, "https://api.z.ai"), "/")
	orgID, projectID, err := zaiDefaultOrgProject(ctx, client, bizBase, bizToken)
	if err != nil {
		return "", err
	}
	keysURL := bizBase + "/api/biz/v1/organization/" + url.PathEscape(orgID) + "/projects/" + url.PathEscape(projectID) + "/api_keys"
	apiKey, err := zaiFindOrCreateKey(ctx, client, keysURL, bizToken)
	if err != nil {
		return "", err
	}
	secretKey, err := zaiCopySecret(ctx, client, keysURL, apiKey, bizToken)
	if err != nil {
		return "", err
	}
	return apiKey + "." + secretKey, nil
}

func zaiBusinessLogin(ctx context.Context, client *http.Client, provider Provider, oauthToken string) (string, error) {
	loginURL := cmp.Or(provider.KeyExchangeURL, "https://api.z.ai/api/auth/z/login")
	body, err := encodeObject(url.Values{"token": {oauthToken}})
	if err != nil {
		return "", fmt.Errorf("zai encode business login: %w", err)
	}
	raw, err := zaiPostJSON(ctx, client, loginURL, body, "")
	if err != nil {
		return "", fmt.Errorf("zai business login: %w", err)
	}
	data, err := unwrapZAIEnvelope(raw, "business login")
	if err != nil {
		return "", err
	}
	obj, err := decodeObject(data)
	if err != nil {
		return "", fmt.Errorf("zai business login payload: %w", err)
	}
	token, err := firstOptionalString(obj, "access_token", "accessToken")
	if err != nil {
		return "", fmt.Errorf("zai business login token: %w", err)
	}
	if token == "" {
		return "", errors.New("zai business login returned no access token")
	}
	return token, nil
}

func zaiDefaultOrgProject(ctx context.Context, client *http.Client, bizBase, bizToken string) (string, string, error) {
	raw, err := zaiGetJSON(ctx, client, bizBase+"/api/biz/customer/getCustomerInfo", bizToken)
	if err != nil {
		return "", "", fmt.Errorf("zai customer info: %w", err)
	}
	data, err := unwrapZAIEnvelope(raw, "customer lookup")
	if err != nil {
		return "", "", err
	}
	customer, err := decodeObject(data)
	if err != nil {
		return "", "", fmt.Errorf("zai customer info payload: %w", err)
	}
	return extractZAIOrgProject(customer)
}

func extractZAIOrgProject(customer object) (string, string, error) {
	orgs, err := decodeObjectArray(customer["organizations"])
	if err != nil {
		return "", "", fmt.Errorf("zai organizations: %w", err)
	}
	org, ok := selectDefaultObject(orgs)
	if !ok {
		return "", "", errors.New("zai key provisioning failed: no organization on account")
	}
	projects, err := decodeObjectArray(org["projects"])
	if err != nil {
		return "", "", fmt.Errorf("zai projects: %w", err)
	}
	project, ok := selectDefaultObject(projects)
	if !ok {
		return "", "", errors.New("zai key provisioning failed: no project on account")
	}
	orgID, _ := optionalString(org, "organizationId")
	projectID, _ := optionalString(project, "projectId")
	if strings.TrimSpace(orgID) == "" || strings.TrimSpace(projectID) == "" {
		return "", "", errors.New("zai key provisioning failed: no organization/project on account")
	}
	return strings.TrimSpace(orgID), strings.TrimSpace(projectID), nil
}

func zaiFindOrCreateKey(ctx context.Context, client *http.Client, keysURL, bizToken string) (string, error) {
	raw, err := zaiGetJSON(ctx, client, keysURL, bizToken)
	if err != nil {
		return "", fmt.Errorf("zai list api keys: %w", err)
	}
	data, err := unwrapZAIEnvelope(raw, "api key list")
	if err != nil {
		return "", err
	}
	records, err := decodeZAIKeyList(data)
	if err != nil {
		return "", fmt.Errorf("zai api key list: %w", err)
	}
	for _, record := range records {
		name, _ := optionalString(record, "name")
		if name == zaiKeyName {
			apiKey, _ := optionalString(record, "apiKey")
			if trimmed := strings.TrimSpace(apiKey); trimmed != "" {
				return trimmed, nil
			}
		}
	}
	return zaiCreateKey(ctx, client, keysURL, bizToken)
}

func zaiCreateKey(ctx context.Context, client *http.Client, keysURL, bizToken string) (string, error) {
	body, err := encodeObject(url.Values{"name": {zaiKeyName}})
	if err != nil {
		return "", fmt.Errorf("zai encode api key create: %w", err)
	}
	raw, err := zaiPostJSON(ctx, client, keysURL, body, bizToken)
	if err != nil {
		return "", fmt.Errorf("zai create api key: %w", err)
	}
	data, err := unwrapZAIEnvelope(raw, "api key create")
	if err != nil {
		return "", err
	}
	created, err := decodeObject(data)
	if err != nil {
		return "", fmt.Errorf("zai create api key payload: %w", err)
	}
	apiKey, err := optionalString(created, "apiKey")
	if err != nil {
		return "", fmt.Errorf("zai create api key field: %w", err)
	}
	if strings.TrimSpace(apiKey) == "" {
		return "", errors.New("zai key provisioning returned no apiKey")
	}
	return strings.TrimSpace(apiKey), nil
}

func zaiCopySecret(ctx context.Context, client *http.Client, keysURL, apiKey, bizToken string) (string, error) {
	raw, err := zaiGetJSON(ctx, client, keysURL+"/copy/"+url.PathEscape(apiKey), bizToken)
	if err != nil {
		return "", fmt.Errorf("zai copy api key secret: %w", err)
	}
	data, err := unwrapZAIEnvelope(raw, "api key copy")
	if err != nil {
		return "", err
	}
	copied, err := decodeObject(data)
	if err != nil {
		return "", fmt.Errorf("zai copy api key payload: %w", err)
	}
	secret, err := optionalString(copied, "secretKey")
	if err != nil {
		return "", fmt.Errorf("zai copy secretKey: %w", err)
	}
	if strings.TrimSpace(secret) == "" {
		return "", errors.New("zai key provisioning returned no secretKey")
	}
	return strings.TrimSpace(secret), nil
}

func zaiGetJSON(ctx context.Context, client *http.Client, endpoint, bearer string) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("create zai request: %w", err)
	}
	request.Header.Set("Accept", "application/json")
	if bearer != "" {
		request.Header.Set("Authorization", "Bearer "+bearer)
	}
	return sendZAIRequest(client, request)
}

func zaiPostJSON(ctx context.Context, client *http.Client, endpoint string, body []byte, bearer string) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create zai request: %w", err)
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		request.Header.Set("Authorization", "Bearer "+bearer)
	}
	return sendZAIRequest(client, request)
}

func sendZAIRequest(client *http.Client, request *http.Request) ([]byte, error) {
	response, err := doWith(noRedirectClient(client, zaiRequestTimeout), request)
	if err != nil {
		return nil, err
	}
	if statusErr := response.requireSuccess(); statusErr != nil {
		return nil, statusErr
	}
	return response.body, nil
}

func unwrapZAIEnvelope(raw []byte, operation string) (json.Value, error) {
	obj, err := decodeObject(raw)
	if err != nil {
		return nil, fmt.Errorf("zai %s response: %w", operation, err)
	}
	_, hasCode := obj["code"]
	_, hasSuccess := obj["success"]
	if !hasCode && !hasSuccess {
		return json.Value(raw), nil
	}
	if err := checkZAIEnvelopeStatus(obj, operation); err != nil {
		return nil, err
	}
	if data, ok := obj["data"]; ok {
		return data, nil
	}
	return json.Value(raw), nil
}

func checkZAIEnvelopeStatus(obj object, operation string) error {
	if successVal, ok := obj["success"]; ok && successVal.Kind() == 'f' {
		msg, _ := optionalString(obj, "msg")
		return fmt.Errorf("zai %s failed: %s", operation, cmp.Or(msg, "success=false"))
	}
	codeVal, hasCode := obj["code"]
	if !hasCode || codeVal.Kind() == 'n' {
		return nil
	}
	if isZAISuccessCode(codeVal) {
		return nil
	}
	msg, _ := optionalString(obj, "msg")
	return fmt.Errorf("zai %s failed: %s", operation, cmp.Or(msg, "code "+strings.TrimSpace(string(codeVal))))
}

func isZAISuccessCode(value json.Value) bool {
	trimmed := strings.TrimSpace(string(value))
	return trimmed == "0" || trimmed == "200" || trimmed == `"0"` || trimmed == `"200"`
}

func readNestedString(root object, nestedKey, field string) (string, error) {
	raw, ok := root[nestedKey]
	if !ok || raw.Kind() == 'n' {
		return "", nil
	}
	nested, err := decodeObject(raw)
	if err != nil {
		return "", err
	}
	return optionalString(nested, field)
}

func decodeZAIKeyList(raw json.Value) ([]object, error) {
	if raw.Kind() == '[' {
		return decodeObjectArray(raw)
	}
	if raw.Kind() != '{' {
		return nil, nil
	}
	wrapper, err := decodeObject(raw)
	if err != nil {
		return nil, err
	}
	for _, field := range []string{"list", "keys", "apiKeys", "records"} {
		if value, ok := wrapper[field]; ok && value.Kind() == '[' {
			return decodeObjectArray(value)
		}
	}
	return nil, nil
}

func decodeObjectArray(raw json.Value) ([]object, error) {
	if len(raw) == 0 || raw.Kind() == 'n' {
		return nil, nil
	}
	if raw.Kind() != '[' {
		return nil, errors.New("expected JSON array")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if _, err := decoder.ReadToken(); err != nil {
		return nil, err
	}
	var items []object
	for decoder.PeekKind() != ']' {
		value, err := decoder.ReadValue()
		if err != nil {
			return nil, err
		}
		if value.Kind() != '{' {
			continue
		}
		item, err := decodeObject(value)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, nil
}

func selectDefaultObject(items []object) (object, bool) {
	if len(items) == 0 {
		return nil, false
	}
	for _, item := range items {
		isDefault, _ := optionalBool(item, "isDefault")
		if isDefault {
			return item, true
		}
	}
	return items[0], true
}
