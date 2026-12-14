package decide

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"strings"
	"time"

	model "github.com/gosuda/dalgona/llm"
)

const askTimeout = 8 * time.Second

const (
	AdapterDecisions = "decisions"
	AdapterLLM       = "llm"
)

type Result struct {
	Answers  map[string]Answer
	Model    string
	Fallback string
}

type Client interface {
	Ask(context.Context, jsontext.Value, map[string]Question) (Result, error)
}

type QuestionType string

const (
	TypeChoice QuestionType = "choice"
	TypeNoul   QuestionType = "noul"
	TypeScore  QuestionType = "score"
)

type Question struct {
	Type         QuestionType
	Instructions string
	Criteria     any
}

type Answer struct {
	Choice        string
	Noul          *float64
	Score         *float64
	Probabilities map[string]float64
	Confidence    float64
}

type Spec struct {
	Adapter string
	Model   string
}

func Parse(value string) (Spec, error) {
	adapter, modelID, _ := strings.Cut(value, ":")
	if modelID == "" || strings.ContainsAny(modelID, " \t\r\n") {
		return Spec{}, errors.New("decide: spec must be decisions:<vendor>/<model> or llm:<role or id>")
	}
	switch adapter {
	case AdapterDecisions:
		if vendor, _ := nativeModel(modelID); vendor.ID == "" {
			return Spec{}, errors.New("decide: expected a known decision vendor and a model")
		}
	case AdapterLLM:
		if strings.Contains(modelID, "/") {
			if _, _, err := model.ParseModelID(modelID); err != nil {
				return Spec{}, err
			}
		}
	default:
		return Spec{}, errors.New("decide: unknown adapter")
	}
	return Spec{Adapter: adapter, Model: modelID}, nil
}

var (
	ErrAnswer          = errors.New("decide: invalid answer")
	ErrRequest         = errors.New("decide: invalid request")
	ErrRefusal         = errors.New("decide: model refused the question")
	ErrSignIn          = errors.New("decide: sign in required")
	ErrMissingSmolHead = errors.New("decide: missing smol head")
)

type categoryError struct {
	cause    error
	category error
}

func (e *categoryError) Error() string {
	return e.cause.Error()
}

func (e *categoryError) Unwrap() []error {
	return []error{e.category, e.cause}
}

func errAnswer(cause error) error {
	return &categoryError{cause: cause, category: ErrAnswer}
}

func errRequest(cause error) error {
	return &categoryError{cause: cause, category: ErrRequest}
}
