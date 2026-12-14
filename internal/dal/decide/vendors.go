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
	{"typesafe", "TypeSafe", "Use your API key for the decision model.", "jev-latest", true, systemOne, "https://api.typesafe.ai/v1/systemone", 32},
	{"openrouter", "OpenRouter", "This sign-in enables chat and the decision model.", "typesafe/jev-1.14", false, systemOne, "https://openrouter.ai/api/alpha/decisions", 32},
	{"subq", "SubQ", "Use your API key for the decision model.", "subq-snap-1.3", true, systemOne, "https://api.subq.ai/v1/systemone", 256},
	{"liquid", "Liquid AI", "Use your API key for the decision model.", "d1.3", true, systemOne, "https://api.liquid.ai/decisions/v1/systemone", 128},
	{"baseten", "Baseten (Base Labs)", "Use your API key for the decision model.", "decision-models/baseten-bison-latest", true, systemOne, "https://inference.baseten.co/v1/systemone", 256},
	{"nace", "Nace", "The API key starts with nace_sk_.", "drex-latest", true, systemOne, "https://console.nace.ai/v1/systemone", 512},
	{"perplexity", "Perplexity", "Use your API key for the decision model.", "pplx-decider-latest", true, systemOne, "https://api.perplexity.ai/v1/decisions", 32},
	{"google", "Gemini", "This sign-in enables chat and the decision model.", "gemini-decision-1", false, gemini, "https://generativelanguage.googleapis.com/v1beta/decisions", 1000},
	{"inception", "Inception", "Use your API key for the decision model.", "mercury-decide", true, systemOne, "https://api.inceptionlabs.ai/v1/decisions", 32},
	{"cloudflare-workers-ai", "Cloudflare Workers AI", auth.WorkersAIKeyHint, "@cf/cloudflare/clef", true, systemOne, "https://api.cloudflare.com/client/v4/accounts/{account}/ai/run/{model}", 64},
	{"openai", "OpenAI", "This sign-in enables chat and the decision model.", "gpt-6-luna", false, openAI, "https://api.openai.com/v1/decisions", 400},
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
