package devin

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/internal/dal/auth/oauth"
	"github.com/gosuda/dalgona/internal/dal/model/devin/wire"
)

const (
	DefaultBaseURL   = "https://server.codeium.com"
	chatPath         = "/exa.api_server_pb.ApiServerService/GetChatMessage"
	assignModelPath  = "/exa.api_server_pb.ApiServerService/AssignModel"
	modelsPath       = "/exa.api_server_pb.ApiServerService/GetCliModelConfigs"
	jwtPath          = "/exa.auth_pb.AuthService/GetUserJwt"
	seatStatusPath   = "/exa.seat_management_pb.SeatManagementService/GetUserStatus"
	defaultMaxTokens = 64000
	jwtMargin        = time.Minute
	discoveryTimeout = 15 * time.Second
)

type Config struct {
	BaseURL        string
	APIKey         func(context.Context) (string, error)
	Client         *http.Client
	Retry          model.RetryOptions
	ContextWindows map[string]int
	ClientName     string
	ClientType     string
	ClientVersion  string
}

type Provider struct {
	cfg        Config
	client     *http.Client
	session    session
	catalog    catalogStore
	signatures signatureCache
}

type session struct {
	turn    chan struct{}
	key     string
	creds   credentials
	expires time.Time
}

func New(cfg Config) *Provider {
	cfg.BaseURL = strings.TrimRight(cmp.Or(cfg.BaseURL, DefaultBaseURL), "/")
	return &Provider{cfg: cfg, client: model.NewHTTPClient(cfg.Client), session: session{turn: make(chan struct{}, 1)}}
}

func APIKeyFromEnv(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	key := os.Getenv("DEVIN_API_KEY")
	if key == "" {
		return "", errors.New("DEVIN_API_KEY is not set")
	}
	return key, nil
}

func (p *Provider) key(ctx context.Context) (string, error) {
	if p.cfg.APIKey != nil {
		return p.cfg.APIKey(ctx)
	}
	return APIKeyFromEnv(ctx)
}

func (p *Provider) Stream(ctx context.Context, req model.Request) (model.Stream, error) {
	cascade, err := randomID()
	if err != nil {
		return nil, err
	}
	return model.LaunchStream(ctx, p.cfg.Retry, func(attemptCtx context.Context, stream *model.EventStream) model.AttemptResult {
		return p.attempt(attemptCtx, stream, req, cascade)
	})
}

func (p *Provider) attempt(ctx context.Context, stream *model.EventStream, req model.Request, cascade string) model.AttemptResult {
	key, err := p.key(ctx)
	if err != nil {
		return model.AttemptResult{Status: http.StatusUnauthorized, Err: err}
	}
	creds, cached, err := p.credentials(ctx, key)
	if err != nil {
		return unaryFailure(err)
	}
	route := p.catalog.resolve(req.Model, req.Reasoning)
	turn := chatTurn{req: req, creds: creds, cascade: cascade, route: route}
	result := p.runChatTurn(ctx, stream, turn)
	if result.Status != http.StatusUnauthorized || result.SawTool || result.SawContent || !cached {
		return result
	}
	if forgetErr := p.forget(ctx, key); forgetErr != nil {
		return model.AttemptResult{Err: forgetErr}
	}
	creds, _, err = p.credentials(ctx, key)
	if err != nil {
		return unaryFailure(err)
	}
	turn.creds = creds
	return p.runChatTurn(ctx, stream, turn)
}

type chatTurn struct {
	req     model.Request
	creds   credentials
	cascade string
	route   modelRoute
}

func (p *Provider) runChatTurn(ctx context.Context, stream *model.EventStream, turn chatTurn) model.AttemptResult {
	input := chatInput{
		credentials:      turn.creds,
		cascade:          turn.cascade,
		chatModelUID:     turn.route.wireUID,
		supportsParallel: turn.route.supportsParallel,
		maxTokens:        turn.route.maxOutput,
		sigCache:         &p.signatures,
	}
	if turn.route.isAssignRouter {
		assignedUID, assignJWT, err := p.assignModel(ctx, turn.creds, turn.route.wireUID, turn.cascade, turn.req.Messages)
		if err != nil {
			return unaryFailure(err)
		}
		input.chatModelUID = assignedUID
		input.assignmentJWT = assignJWT
		assignedRoute := p.catalog.resolve(assignedUID, "")
		if assignedRoute.supportsParallel {
			input.supportsParallel = true
		}
		input.maxTokens = assignedRoute.maxOutput
	}
	return p.chat(ctx, stream, turn.req, input)
}

func (p *Provider) assignModel(ctx context.Context, creds credentials, routerUID, cascade string, messages []model.Message) (string, string, error) {
	body := wire.AppendAssignModelRequest(nil, &wire.AssignModelRequest{
		Metadata:           metadata(p.clientMeta(), creds.wireKey, ""),
		ModelRouterUIDView: []byte(routerUID),
		CascadeIDView:      []byte(cascade),
		ChatMessagePrompt:  buildRouterPrompt(messages),
	})
	payload, err := p.unaryAt(ctx, creds.baseURL, assignModelPath, body)
	if err != nil {
		return "", "", err
	}
	var resp wire.AssignModelResponse
	if err := decodeUnaryMessage(payload, &resp, wire.ConsumeAssignModelResponse); err != nil {
		return "", "", fmt.Errorf("devin: decode assign model: %w", err)
	}
	if resp.Assignment == nil || len(resp.Assignment.AssignmentJWTView) == 0 || len(resp.Assignment.ModelUIDView) == 0 {
		return "", "", errors.New("devin: AssignModel returned incomplete assignment")
	}
	return string(resp.Assignment.ModelUIDView), string(resp.Assignment.AssignmentJWTView), nil
}

func (p *Provider) chat(ctx context.Context, stream *model.EventStream, req model.Request, input chatInput) model.AttemptResult {
	execution, err := randomID()
	if err != nil {
		return model.AttemptResult{Err: err}
	}
	input.execution = execution
	input.client = p.clientMeta()
	body, historyBytes, err := encodeChat(req, input)
	if err != nil {
		return model.AttemptResult{Err: err}
	}
	frame, err := gzipFrame(body)
	if err != nil {
		return model.AttemptResult{Err: fmt.Errorf("devin: %w", err)}
	}
	gateCtx, gate := model.NewStartGate(ctx, p.cfg.Retry.StartTimeout)
	defer gate.Close()
	httpReq, err := p.newChatRequest(gateCtx, input.baseURL, frame)
	if err != nil {
		return model.AttemptResult{Err: err}
	}
	resp, err := p.client.Do(httpReq)
	if err != nil {
		return model.AttemptResult{Err: gate.Error(gateCtx, fmt.Errorf("devin: request: %w", err))}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		failure := model.HTTPFailure("devin", resp)
		if failure.Status == http.StatusBadRequest && isLargeHistoryInvalidArgBody(failure.Body, historyBytes) {
			failure.Status = http.StatusRequestEntityTooLarge
		}
		return failure
	}
	state := newChatState(chatStateConfig{
		stream:       stream,
		tools:        req.Tools,
		sigCache:     input.sigCache,
		reqModel:     req.Model,
		chatModelUID: input.chatModelUID,
		historyBytes: historyBytes,
	})
	return state.consume(gateCtx, gate, model.WatchIdle(resp.Body, p.cfg.Retry.IdleTimeout))
}

func (p *Provider) newChatRequest(ctx context.Context, baseURL string, frame []byte) (*http.Request, error) {
	httpReq, err := p.newRequestAt(ctx, baseURL, chatPath, frame, "application/connect+proto")
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Connect-Content-Encoding", "gzip")
	httpReq.Header.Set("Connect-Accept-Encoding", "gzip")
	httpReq.Header.Set("Accept-Encoding", "identity")
	httpReq.Header.Set("User-Agent", connectUserAgent)
	return httpReq, nil
}

func (p *Provider) newRequestAt(ctx context.Context, baseURL, path string, body []byte, contentType string) (*http.Request, error) {
	host := cmp.Or(baseURL, p.cfg.BaseURL)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, host+path, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("devin: create request: %w", err)
	}
	httpReq.Header.Set("Content-Type", contentType)
	httpReq.Header.Set("Connect-Protocol-Version", "1")
	return httpReq, nil
}

type unaryError struct {
	status int
	body   []byte
}

func (e *unaryError) Error() string {
	return fmt.Sprintf("http %d: %s", e.status, bytes.TrimSpace(e.body))
}

func (p *Provider) unary(ctx context.Context, path string, body []byte) ([]byte, error) {
	return p.unaryAt(ctx, p.cfg.BaseURL, path, body)
}

func (p *Provider) unaryAt(ctx context.Context, baseURL, path string, body []byte) ([]byte, error) {
	httpReq, err := p.newRequestAt(ctx, baseURL, path, body, "application/proto")
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Accept", "*/*")
	resp, err := p.client.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("devin: %s: %w", path, err)
	}
	defer resp.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(resp.Body, maxFramePayload+1))
	if err != nil {
		return nil, fmt.Errorf("devin: read %s: %w", path, err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("devin: %s: %w", path, &unaryError{status: resp.StatusCode, body: appendJSONBodyError(payload)})
	}
	if len(payload) > maxFramePayload {
		return nil, fmt.Errorf("devin: %s response exceeds 16 MiB", path)
	}
	return payload, nil
}

func unaryFailure(err error) model.AttemptResult {
	if failure, ok := errors.AsType[*unaryError](err); ok {
		return model.AttemptResult{Status: failure.status, Body: failure.body, Err: err}
	}
	return model.AttemptResult{Err: err}
}

func (p *Provider) credentials(ctx context.Context, key string) (credentials, bool, error) {
	select {
	case p.session.turn <- struct{}{}:
	case <-ctx.Done():
		return credentials{}, false, fmt.Errorf("devin: session: %w", ctx.Err())
	}
	defer func() { <-p.session.turn }()
	if p.session.key == key && p.session.creds.jwt != "" && (p.session.expires.IsZero() || time.Until(p.session.expires) > jwtMargin) {
		return p.session.creds, true, nil
	}
	creds, err := p.exchange(ctx, key)
	if err != nil {
		return credentials{}, false, err
	}
	p.session.key, p.session.creds, p.session.expires = key, creds, jwtExpiry(creds.jwt)
	return creds, false, nil
}

func (p *Provider) forget(ctx context.Context, key string) error {
	select {
	case p.session.turn <- struct{}{}:
	case <-ctx.Done():
		return fmt.Errorf("devin: session: %w", ctx.Err())
	}
	defer func() { <-p.session.turn }()
	if p.session.key == key {
		p.session.creds = credentials{}
	}
	return nil
}

func (p *Provider) exchange(ctx context.Context, key string) (credentials, error) {
	wireKey := encodeCredential(key)
	jwt, customURL, err := p.requestJWT(ctx, wireKey)
	if err != nil {
		return credentials{}, err
	}
	baseURL := p.cfg.BaseURL
	if trimmed := strings.TrimRight(strings.TrimSpace(customURL), "/"); trimmed != "" {
		baseURL = trimmed
	}
	return credentials{wireKey: wireKey, jwt: jwt, baseURL: baseURL}, nil
}

func (p *Provider) requestJWT(ctx context.Context, wireKey string) (string, string, error) {
	body := wire.AppendGetUserJWTRequest(nil, &wire.GetUserJWTRequest{Metadata: metadata(p.clientMeta(), wireKey, "")})
	payload, err := p.unary(ctx, jwtPath, body)
	if err != nil {
		return "", "", err
	}
	var response wire.GetUserJWTResponse
	if err := decodeUnaryMessage(payload, &response, wire.ConsumeGetUserJWTResponse); err != nil {
		return "", "", fmt.Errorf("devin: decode user jwt: %w", err)
	}
	if len(response.UserJWTView) == 0 {
		return "", "", errors.New("devin: GetUserJwt returned no token")
	}
	return string(response.UserJWTView), string(response.CustomAPIServerURLView), nil
}

func jwtExpiry(token string) time.Time {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return time.Time{}
	}
	claims, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return time.Time{}
	}
	decoder := jsontext.NewDecoder(bytes.NewReader(claims))
	var expires int
	err = model.ReadObjectFields(decoder, func(key string) error {
		if key != "exp" {
			return decoder.SkipValue()
		}
		var readErr error
		expires, readErr = model.ReadInt(decoder)
		return readErr
	})
	if err != nil || expires <= 0 {
		return time.Time{}
	}
	return time.Unix(int64(expires), 0)
}

func randomID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("devin: random id: %w", err)
	}
	hexed := hex.EncodeToString(raw[:])
	return hexed[0:8] + "-" + hexed[8:12] + "-" + hexed[12:16] + "-" + hexed[16:20] + "-" + hexed[20:32], nil
}

func (p *Provider) Models(ctx context.Context) ([]model.Model, error) {
	key, err := p.key(ctx)
	if err != nil {
		return nil, err
	}
	reqCtx := ctx
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		reqCtx, cancel = context.WithTimeout(ctx, discoveryTimeout)
		defer cancel()
	}
	body := wire.AppendModelConfigRequest(nil, &wire.GetCliModelConfigsRequest{Metadata: discoveryMetadata(key)})
	payload, err := p.unary(reqCtx, modelsPath, body)
	if err != nil {
		return nil, err
	}
	var response wire.GetCliModelConfigsResponse
	if err := decodeUnaryMessage(payload, &response, wire.ConsumeModelConfigResponse); err != nil {
		return nil, fmt.Errorf("devin: decode model configs: %w", err)
	}
	models, entries := buildCatalog(&response, p.cfg.ContextWindows)
	p.catalog.replace(entries)
	return models, nil
}

func (p *Provider) SeatStatus(ctx context.Context) (oauth.DevinIdentity, error) {
	key, err := p.key(ctx)
	if err != nil {
		return oauth.DevinIdentity{}, err
	}
	body := wire.AppendGetUserStatusRequest(nil, &wire.GetUserStatusRequest{Metadata: metadata(p.clientMeta(), encodeCredential(key), "")})
	payload, err := p.unary(ctx, seatStatusPath, body)
	if err != nil {
		return oauth.DevinIdentity{}, err
	}
	var response wire.GetUserStatusResponse
	if err := decodeUnaryMessage(payload, &response, wire.ConsumeGetUserStatusResponse); err != nil {
		return oauth.DevinIdentity{}, fmt.Errorf("devin: decode user status: %w", err)
	}
	return identityFromStatus(&response), nil
}

func identityFromStatus(resp *wire.GetUserStatusResponse) oauth.DevinIdentity {
	var identity oauth.DevinIdentity
	var plan *wire.PlanInfo
	if resp.UserStatus != nil {
		identity.Email = strings.ToLower(strings.TrimSpace(string(resp.UserStatus.EmailView)))
		identity.Account = strings.TrimSpace(string(resp.UserStatus.UserIDView))
		identity.OrgID = strings.TrimSpace(string(resp.UserStatus.TeamIDView))
		if resp.UserStatus.PlanStatus != nil {
			plan = resp.UserStatus.PlanStatus.PlanInfo
		}
	}
	if resp.PlanInfo != nil {
		plan = resp.PlanInfo
	}
	if plan != nil {
		identity.PlanName = strings.TrimSpace(string(plan.PlanNameView))
		if plan.DevinPlanInfo != nil {
			if orgID := strings.TrimSpace(string(plan.DevinPlanInfo.OrgIDView)); orgID != "" {
				identity.OrgID = orgID
			}
			identity.OrgName = strings.TrimSpace(string(plan.DevinPlanInfo.AccountDisplayNameView))
		}
	}
	return identity
}

func (p *Provider) clientMeta() clientInfo {
	return clientInfo{
		name:    cmp.Or(p.cfg.ClientName, defaultClientName),
		kind:    cmp.Or(p.cfg.ClientType, defaultClientType),
		version: cmp.Or(p.cfg.ClientVersion, defaultClientVersion),
	}
}
