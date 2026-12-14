package chatgpt

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/dal/model/openai"
	"github.com/gosuda/dalgona/internal/dal/auth/oauth"
)

const (
	DefaultBaseURL      = "https://chatgpt.com/backend-api/codex"
	defaultInstructions = "You are a helpful assistant."
)

type Config struct {
	BaseURL        string
	Token          func(context.Context) (oauth.Token, error)
	Client         *http.Client
	Retry          model.RetryOptions
	ContextWindows map[string]int
	CacheDir       string
	Residency      string
	SessionID      string
	Logger         *slog.Logger
}

type Provider struct {
	responses      *openai.Provider
	contextWindows map[string]int
	token          func(context.Context) (oauth.Token, error)
	baseURL        string
	endpoint       string
	plain          *http.Client
	cacheDir       string
	residency      string
	sessionID      string
	log            *slog.Logger
	now            func() time.Time
	mu             sync.Mutex
	memory         *memoryCatalog
	version        string
	logged         map[identity]time.Time
}

var _ model.ImageSender = (*Provider)(nil)

type staticModel struct {
	id      string
	context int
	efforts []string
	images  bool
}

var (
	fullEfforts  = []string{"low", "medium", "high", "xhigh", "max", "ultra"}
	lunaEfforts  = []string{"low", "medium", "high", "xhigh", "max"}
	legacyEffort = []string{"low", "medium", "high", "xhigh"}
)

var staticModels = []staticModel{
	{id: "gpt-6.1-sol", context: 500000, efforts: fullEfforts, images: true},
	{id: "gpt-6-astra", context: 272000, efforts: fullEfforts, images: true},
	{id: "gpt-6-sol", context: 272000, efforts: fullEfforts, images: true},
	{id: "gpt-6-luna", context: 272000, efforts: lunaEfforts, images: true},
	{id: "gpt-5.6-sol", context: 1000000, efforts: fullEfforts, images: true},
	{id: "gpt-6.1-terra", context: 500000, efforts: fullEfforts, images: true},
	{id: "gpt-5.6-terra", context: 1000000, efforts: fullEfforts, images: true},
	{id: "gpt-5.6-luna", context: 1000000, efforts: lunaEfforts, images: true},
	{id: "gpt-5.5", context: 272000, efforts: legacyEffort, images: true},
}

func New(cfg Config) *Provider {
	client := *model.NewHTTPClient(cfg.Client)
	plain := client
	plain.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	baseURL := cmp.Or(cfg.BaseURL, DefaultBaseURL)
	provider := &Provider{
		contextWindows: cfg.ContextWindows,
		token:          cfg.Token,
		baseURL:        baseURL,
		endpoint:       canonicalEndpoint(baseURL),
		plain:          &plain,
		cacheDir:       cfg.CacheDir,
		residency:      cfg.Residency,
		sessionID:      cmp.Or(strings.TrimSpace(cfg.SessionID), newSessionID()),
		log:            cmp.Or(cfg.Logger, slog.Default()),
		now:            time.Now,
		logged:         make(map[identity]time.Time),
	}
	client.Transport = accountTransport{
		next:      cmp.Or[http.RoundTripper](client.Transport, http.DefaultTransport),
		token:     cfg.Token,
		residency: provider.residency,
		sessionID: provider.sessionID,
		version:   provider.currentVersion,
	}
	provider.responses = openai.New(openai.Config{
		ProviderID:     "chatgpt",
		BaseURL:        baseURL,
		APIKey:         accessToken(cfg.Token),
		Client:         &client,
		Retry:          cfg.Retry,
		ContextWindows: cfg.ContextWindows,
	})
	return provider
}

func accessToken(token func(context.Context) (oauth.Token, error)) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		value, err := loadToken(ctx, token)
		return value.Access, err
	}
}

func loadToken(ctx context.Context, token func(context.Context) (oauth.Token, error)) (oauth.Token, error) {
	if token == nil {
		return oauth.Token{}, errors.New("chatgpt: not logged in; run /login chatgpt")
	}
	value, err := token(ctx)
	if err != nil {
		return oauth.Token{}, fmt.Errorf("chatgpt: token: %w", err)
	}
	if value.Access == "" {
		return oauth.Token{}, errors.New("chatgpt: token has no access token; run /login chatgpt")
	}
	if value.Account == "" {
		return oauth.Token{}, errors.New("chatgpt: token has no account id; run /login chatgpt")
	}
	return value, nil
}

func (p *Provider) WebSearch(ctx context.Context, id, query string) ([]model.WebHit, error) {
	ctx = withRequestMeta(ctx, requestMeta{model: id})
	return p.responses.WebSearch(ctx, id, query)
}

func (p *Provider) SendsImages() bool { return true }

func (p *Provider) Stream(ctx context.Context, req model.Request) (model.Stream, error) {
	if req.System == "" {
		req.System = defaultInstructions
	}
	return p.responses.Stream(withRequestMeta(ctx, requestMeta{model: req.Model}), req)
}
