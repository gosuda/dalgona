package decide

import (
	"iter"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/auth"
)

type codec uint8

const (
	systemOne codec = iota
	gemini
	openAI
)

type Vendor struct {
	ID            string
	Label         string
	KeyHint       string
	Model         string
	DecisionsOnly bool
	codec         codec
	endpoint      string
	limit         int
}

var vendors = [...]Vendor{
	{"typesafe", "TypeSafe", "Create a key at console.typesafe.ai/keys.", "jev-latest", true, systemOne, "https://api.typesafe.ai/v1/systemone", 32},
	{"openrouter", "OpenRouter", "Use an sk-or-v1- key for chat and the decision model.", "typesafe/jev-1.14", false, systemOne, "https://openrouter.ai/api/alpha/decisions", 32},
	{"subq", "SubQ", "Create a key at console.subq.ai.", "subq-snap-1.3", true, systemOne, "https://api.subq.ai/v1/systemone", 256},
	{"liquid", "Liquid AI", "Create a key at console.liquid.ai/dashboard/api-keys.", "d1.3", true, systemOne, "https://api.liquid.ai/decisions/v1/systemone", 128},
	{"baseten", "Baseten (Base Labs)", "Create a key at app.baseten.co/settings/api_keys.", "decision-models/baseten-bison-latest", true, systemOne, "https://inference.baseten.co/v1/systemone", 256},
	{"nace", "Nace", "The API key starts with nace_sk_.", "drex-latest", true, systemOne, "https://console.nace.ai/v1/systemone", 512},
	{"perplexity", "Perplexity", "Use a pplx- key from console.perplexity.ai/project/keys.", "pplx-decider-latest", true, systemOne, "https://api.perplexity.ai/v1/decisions", 32},
	{"google", "Gemini", "Create a key at aistudio.google.com/apikey for chat and the decision model.", "gemini-decision-1", false, gemini, "https://generativelanguage.googleapis.com/v1beta/decisions", 1000},
	{"inception", "Inception", "Create a key at platform.inceptionlabs.ai/dashboard/api-keys.", "mercury-decide", true, systemOne, "https://api.inceptionlabs.ai/v1/decisions", 32},
	{"cloudflare-workers-ai", "Cloudflare Workers AI", auth.WorkersAIKeyHint, "@cf/cloudflare/clef", true, systemOne, "https://api.cloudflare.com/client/v4/accounts/{account}/ai/run/{model}", 64},
	{"openai", "OpenAI", "Use a key from platform.openai.com/api-keys for chat and the decision model, not ChatGPT sign-in.", "gpt-6-luna", false, openAI, "https://api.openai.com/v1/decisions", 400},
}

func Vendors() iter.Seq[Vendor] {
	return func(yield func(Vendor) bool) {
		for _, vendor := range vendors {
			if !yield(vendor) {
				return
			}
		}
	}
}

func LookupVendor(id string) (Vendor, bool) {
	for _, v := range vendors {
		if v.ID == id {
			return v, true
		}
	}
	return Vendor{}, false
}

func (v Vendor) Spec() string {
	return AdapterDecisions + ":" + v.ID + "/" + v.Model
}

type AlternateRouteError struct {
	Cause     error
	Selection string
}

func (e *AlternateRouteError) Error() string {
	return e.Cause.Error() + " or select " + e.Selection
}

func (e *AlternateRouteError) Unwrap() error {
	return e.Cause
}

func AlternateSelection(modelID string, signedIn func(string) bool) string {
	router, _ := LookupVendor("openrouter")
	direct, _ := LookupVendor("typesafe")
	switch modelID {
	case direct.ID + "/" + direct.Model, router.Model:
		if signedIn(router.ID) {
			return router.Spec()
		}
	case router.ID + "/" + router.Model:
		if signedIn(direct.ID) {
			return AdapterDecisions + ":" + router.Model + " or " + direct.Spec()
		}
	}
	return ""
}

func Resolve(selected string, signedIn func(string) bool) string {
	if selected != "" {
		return selected
	}
	for _, id := range [...]string{"typesafe", "openrouter"} {
		if signedIn(id) {
			v, _ := LookupVendor(id)
			return v.Spec()
		}
	}
	return "llm:smol"
}

func nativeModel(id string) (Vendor, string) {
	provider, model, _ := strings.Cut(id, "/")
	if model == "" || strings.ContainsAny(model, "?#%\\ \t\r\n") {
		return Vendor{}, model
	}
	for part := range strings.SplitSeq(model, "/") {
		if part == "" || part == "." || part == ".." {
			return Vendor{}, model
		}
	}
	vendor, _ := LookupVendor(provider)
	return vendor, model
}
