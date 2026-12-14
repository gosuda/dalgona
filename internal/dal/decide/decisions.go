package decide

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/internal/dal/auth"
)

type TokenFunc func(context.Context) (string, error)

type DecisionsConfig struct {
	BaseURL    string
	Model      string
	Token      TokenFunc
	HTTPClient *http.Client
	Timeout    time.Duration
}

type Decisions struct {
	vendor   Vendor
	endpoint string
	model    string
	token    TokenFunc
	client   *http.Client
	timeout  time.Duration
}

func NewDecisions(config DecisionsConfig) *Decisions {
	vendor, modelID := nativeModel(config.Model)
	if config.HTTPClient == nil {
		config.HTTPClient = &http.Client{
			Timeout: 30 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	if config.Timeout <= 0 {
		config.Timeout = askTimeout
	}
	return &Decisions{vendor: vendor, endpoint: cmp.Or(config.BaseURL, vendor.endpoint), model: modelID, token: config.Token, client: config.HTTPClient, timeout: config.Timeout}
}

func (d *Decisions) Ask(ctx context.Context, state jsontext.Value, questions map[string]Question) (Result, error) {
	if d.model == "" {
		return Result{}, errors.New("decisions: model identifier is required")
	}
	if d.vendor.ID == "" {
		return Result{}, errRequest(errors.New("decisions: invalid vendor or model"))
	}
	requestCtx, cancel := context.WithTimeout(ctx, d.timeout)
	defer cancel()
	batches, err := d.vendor.batches(questions)
	if err != nil {
		return Result{}, errRequest(err)
	}
	var merged map[string]Answer
	for _, batch := range batches {
		answers, err := d.askBatch(requestCtx, state, batch)
		if err != nil {
			return Result{}, err
		}
		if merged == nil {
			merged = answers
		} else {
			maps.Copy(merged, answers)
		}
	}
	return Result{Answers: merged, Model: d.model}, nil
}

func (d *Decisions) askBatch(ctx context.Context, state jsontext.Value, questions map[string]Question) (map[string]Answer, error) {
	var names map[string]string
	if d.vendor.codec == gemini {
		questions, names = googleIDs(questions)
	}
	wireModel := d.model
	if d.vendor.ID == auth.WorkersAI {
		wireModel = path.Base(wireModel)
	}
	payload, err := d.vendor.encode(wireModel, state, questions)
	if err != nil {
		return nil, errRequest(err)
	}
	req, err := d.request(ctx, payload)
	if err != nil {
		return nil, err
	}
	answers, err := d.send(req, questions)
	if err != nil || names == nil {
		return answers, err
	}
	restored := make(map[string]Answer, len(names))
	for key, name := range names {
		restored[name] = answers[key]
	}
	return restored, nil
}

func (d *Decisions) send(req *http.Request, questions map[string]Question) (map[string]Answer, error) {
	resp, err := d.client.Do(req)
	if err != nil {
		if d.vendor.ID == auth.WorkersAI {
			return nil, workersTransportError(req.Context(), err)
		}
		return nil, fmt.Errorf("decisions: request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, d.httpError(resp)
	}
	body := &io.LimitedReader{R: resp.Body, N: (1 << 20) + 1}
	answers, err := d.vendor.decode(body, questions)
	if err != nil {
		if cause := context.Cause(req.Context()); cause != nil {
			return nil, cause
		}
		return nil, errAnswer(fmt.Errorf("decisions: decode response: %w", err))
	}
	if body.N == 0 {
		return nil, errAnswer(errors.New("decisions: response exceeds 1 MiB"))
	}
	return answers, nil
}

func (d *Decisions) request(ctx context.Context, payload []byte) (*http.Request, error) {
	token, err := d.bearerToken(ctx)
	if err != nil {
		return nil, err
	}
	endpoint := d.endpoint
	if d.vendor.ID == auth.WorkersAI {
		account, secret, parseErr := auth.ParseWorkersAIKey(token)
		if parseErr != nil {
			return nil, errors.Join(ErrSignIn, parseErr)
		}
		token = secret
		endpoint = strings.NewReplacer("{account}", account, "{model}", d.model).Replace(endpoint)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, errRequest(errors.New("decisions: invalid endpoint"))
	}
	if d.vendor.codec == gemini {
		req.Header.Set("x-goog-api-key", token)
	} else {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	return req, nil
}

func workersTransportError(ctx context.Context, err error) error {
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return context.DeadlineExceeded
	}
	return errors.New("decisions: Cloudflare Workers AI request failed")
}

func (d *Decisions) bearerToken(ctx context.Context) (string, error) {
	if d.token == nil {
		return "", fmt.Errorf("decisions: token function is required")
	}
	token, err := d.token(ctx)
	if err != nil {
		return "", fmt.Errorf("%w: decisions: token: %w", ErrSignIn, err)
	}
	if token == "" {
		return "", ErrSignIn
	}
	return token, nil
}

func (d *Decisions) httpError(resp *http.Response) error {
	failure := &HTTPError{Status: resp.StatusCode, RetryAfter: model.RetryAfter(resp.Header.Get("Retry-After")), Body: http.StatusText(resp.StatusCode)}
	if resp.StatusCode == http.StatusTooManyRequests {
		failure.Body = "rate limited"
	}
	if d.vendor.ID == auth.WorkersAI {
		return failure
	}
	if _, err := io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20)); err != nil {
		return errors.Join(failure, err)
	}
	return failure
}

type HTTPError struct {
	Status     int
	RetryAfter time.Duration
	Body       string
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("decisions: http %d: %s", e.Status, e.Body)
}

func (e *HTTPError) Is(target error) bool {
	return target == ErrSignIn && (e.Status == http.StatusUnauthorized || e.Status == http.StatusForbidden)
}

type wireAnswer struct {
	typeName      string
	choice        *string
	noul          *float64
	score         *float64
	probabilities map[string]float64
	confidence    float64
}

func (v Vendor) decode(reader io.Reader, questions map[string]Question) (map[string]Answer, error) {
	decoder := jsontext.NewDecoder(reader)
	if v.codec == openAI {
		return decodeOpenAI(decoder, questions)
	}
	if v.ID == auth.WorkersAI {
		answers, err := decodeWorkersAI(decoder, questions)
		if err != nil && !errors.Is(err, ErrRefusal) {
			return nil, errors.New("invalid Workers AI answer")
		}
		return answers, err
	}
	if err := readKind(decoder, jsontext.KindBeginObject); err != nil {
		return nil, err
	}
	wire, err := readDecisionFields(decoder)
	if err != nil {
		return nil, err
	}
	if err := requireEOF(decoder); err != nil {
		return nil, err
	}
	return convertAnswers(wire, questions)
}

func readDecisionFields(decoder *jsontext.Decoder) (map[string]wireAnswer, error) {
	var answers map[string]wireAnswer
	for decoder.PeekKind() != jsontext.KindEndObject {
		name, err := readStringToken(decoder)
		if err != nil {
			return nil, err
		}
		if name != "answers" {
			if skipErr := decoder.SkipValue(); skipErr != nil {
				return nil, skipErr
			}
			continue
		}
		answers, err = readAnswerMap(decoder)
		if err != nil {
			return nil, err
		}
	}
	if err := readKind(decoder, jsontext.KindEndObject); err != nil {
		return nil, err
	}
	if answers == nil {
		return nil, fmt.Errorf("missing answers")
	}
	return answers, nil
}

func readAnswerMap(decoder *jsontext.Decoder) (map[string]wireAnswer, error) {
	if err := readKind(decoder, jsontext.KindBeginObject); err != nil {
		return nil, err
	}
	answers := make(map[string]wireAnswer)
	for decoder.PeekKind() != jsontext.KindEndObject {
		name, err := readStringToken(decoder)
		if err != nil {
			return nil, err
		}
		answer, err := readWireAnswer(decoder)
		if err != nil {
			return nil, fmt.Errorf("answer %q: %w", name, err)
		}
		answers[name] = answer
	}
	if err := readKind(decoder, jsontext.KindEndObject); err != nil {
		return nil, err
	}
	return answers, nil
}

func readWireAnswer(decoder *jsontext.Decoder) (wireAnswer, error) {
	var answer wireAnswer
	if err := readKind(decoder, jsontext.KindBeginObject); err != nil {
		return answer, err
	}
	for decoder.PeekKind() != jsontext.KindEndObject {
		name, err := readStringToken(decoder)
		if err != nil {
			return answer, err
		}
		if err := readAnswerField(decoder, name, &answer); err != nil {
			return answer, err
		}
	}
	if err := readKind(decoder, jsontext.KindEndObject); err != nil {
		return answer, err
	}
	if answer.typeName == "refusal" {
		return answer, ErrRefusal
	}
	return answer, nil
}

func readAnswerField(decoder *jsontext.Decoder, name string, answer *wireAnswer) error {
	switch name {
	case "type":
		val, err := readStringToken(decoder)
		answer.typeName = val
		return err
	case "choice":
		val, err := readStringToken(decoder)
		if err != nil {
			return err
		}
		answer.choice = &val
		return nil
	case "probabilities":
		probs, err := readProbabilities(decoder)
		if err != nil {
			return err
		}
		answer.probabilities = probs
		return nil
	default:
		return readAnswerNumericField(decoder, name, answer)
	}
}

func readAnswerNumericField(decoder *jsontext.Decoder, name string, answer *wireAnswer) error {
	switch name {
	case "noul":
		val, err := readNumberToken(decoder)
		if err != nil {
			return err
		}
		answer.noul = &val
		return nil
	case "score":
		val, err := readNumberToken(decoder)
		if err != nil {
			return err
		}
		answer.score = &val
		return nil
	case "confidence":
		val, err := readNumberToken(decoder)
		if err != nil {
			return err
		}
		answer.confidence = val
		return nil
	default:
		return decoder.SkipValue()
	}
}

func readProbabilities(decoder *jsontext.Decoder) (map[string]float64, error) {
	if err := readKind(decoder, jsontext.KindBeginObject); err != nil {
		return nil, err
	}
	probabilities := make(map[string]float64)
	for decoder.PeekKind() != jsontext.KindEndObject {
		name, err := readStringToken(decoder)
		if err != nil {
			return nil, err
		}
		value, err := readNumberToken(decoder)
		if err != nil {
			return nil, err
		}
		probabilities[name] = value
	}
	if err := readKind(decoder, jsontext.KindEndObject); err != nil {
		return nil, err
	}
	return probabilities, nil
}

func convertAnswers(wire map[string]wireAnswer, questions map[string]Question) (map[string]Answer, error) {
	answers := make(map[string]Answer, len(questions))
	for name, question := range questions {
		encoded, ok := wire[name]
		if !ok {
			return nil, fmt.Errorf("missing answer %q", name)
		}
		answer, err := encoded.convert(question)
		if err != nil {
			return nil, fmt.Errorf("answer %q: %w", name, err)
		}
		answers[name] = answer
	}
	return answers, nil
}

func (w wireAnswer) convert(question Question) (Answer, error) {
	answer := Answer{Probabilities: w.probabilities, Confidence: w.confidence}
	if w.typeName != string(question.Type) {
		return answer, fmt.Errorf("type is %q, want %q", w.typeName, question.Type)
	}
	switch question.Type {
	case TypeChoice:
		if w.choice == nil {
			return answer, fmt.Errorf("missing choice")
		}
		answer.Choice = *w.choice
	case TypeNoul:
		if w.noul == nil || *w.noul < 0 || *w.noul > 1 {
			return answer, fmt.Errorf("invalid noul")
		}
		answer.Noul = w.noul
	case TypeScore:
		return w.convertScore(question, answer)
	}
	return answer, nil
}

func (w wireAnswer) convertScore(question Question, answer Answer) (Answer, error) {
	levels, err := scoreCriteriaLength(question.Criteria)
	if err != nil || w.score == nil || *w.score < 0 || *w.score > float64(levels-1) {
		return answer, fmt.Errorf("invalid score")
	}
	answer.Score = w.score
	return answer, nil
}

var _ Client = (*Decisions)(nil)
