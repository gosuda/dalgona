package rpc

import (
	"encoding/json/jsontext"
	"maps"
	"slices"
)

const (
	MethodPresetList = "dalgona/preset/list"
	MethodPresetSet  = "dalgona/preset/set"
	MethodUsageRead  = "dalgona/usage/read"
)

type (
	PresetRoleSpec struct {
		Model     string   `json:"model"`
		Effort    string   `json:"effort,omitzero"`
		Fallbacks []string `json:"fallbacks,omitzero"`
	}
	PresetItem struct {
		Name    string                    `json:"name"`
		Default string                    `json:"default"`
		Slow    string                    `json:"slow"`
		Smol    string                    `json:"smol"`
		Active  bool                      `json:"active"`
		Builtin bool                      `json:"builtin"`
		Roles   map[string]PresetRoleSpec `json:"roles,omitzero"`
	}
	PresetListParams struct {
		ThreadID string `json:"threadId,omitzero"`
	}
	PresetListResult struct {
		Active  string       `json:"active"`
		Presets []PresetItem `json:"presets"`
	}
	PresetSetParams struct {
		ThreadID string `json:"threadId,omitzero"`
		Name     string `json:"name"`
	}
	ProviderQuotaSnapshot struct {
		Provider  string  `json:"provider"`
		Account   string  `json:"account,omitzero"`
		Status    string  `json:"status"`
		UsedPct   float64 `json:"usedPct"`
		Remaining string  `json:"remaining,omitzero"`
		ResetsAt  string  `json:"resetsAt,omitzero"`
		CachedAt  string  `json:"cachedAt,omitzero"`
	}
	ModelSpendRow struct {
		Provider     string `json:"provider"`
		Model        string `json:"model"`
		InputTokens  int64  `json:"inputTokens"`
		OutputTokens int64  `json:"outputTokens"`
		CachedTokens int64  `json:"cachedTokens"`
		CostUSD      string `json:"costUsd"`
	}
	UsageReadParams struct {
		ThreadID string `json:"threadId,omitzero"`
		Refresh  bool   `json:"refresh,omitzero"`
	}
	UsageReadResult struct {
		ReservePct    int                     `json:"reservePct"`
		TotalCostUSD  string                  `json:"totalCostUsd"`
		ThreadCostUSD string                  `json:"threadCostUsd"`
		Models        []ModelSpendRow         `json:"models"`
		Quotas        []ProviderQuotaSnapshot `json:"quotas"`
	}
)

func (s PresetRoleSpec) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, s) }

func (p PresetItem) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, p) }

func (p PresetListParams) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, p) }

func (r PresetListResult) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, r) }

func (p PresetSetParams) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, p) }

func (q ProviderQuotaSnapshot) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, q) }

func (m ModelSpendRow) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, m) }

func (p UsageReadParams) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, p) }

func (r UsageReadResult) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, r) }

func (s PresetRoleSpec) Encode(o *Writer) {
	o.Open()
	o.Str("model", s.Model)
	o.OptStr("effort", s.Effort)
	encodeOptStrings(o, "fallbacks", s.Fallbacks)
	o.Close()
}

func (p PresetItem) Encode(o *Writer) {
	o.Open()
	o.Str("name", p.Name)
	o.Str("default", p.Default)
	o.Str("slow", p.Slow)
	o.Str("smol", p.Smol)
	o.Bool("active", p.Active)
	o.Bool("builtin", p.Builtin)
	if len(p.Roles) > 0 {
		o.Key("roles")
		o.Open()
		for _, key := range slices.Sorted(maps.Keys(p.Roles)) {
			o.Key(key)
			p.Roles[key].Encode(o)
		}
		o.Close()
	}
	o.Close()
}

func (p PresetListParams) Encode(o *Writer) {
	o.Open()
	o.OptStr("threadId", p.ThreadID)
	o.Close()
}

func (r PresetListResult) Encode(o *Writer) {
	o.Open()
	o.Str("active", r.Active)
	encodeSlice(o, "presets", r.Presets)
	o.Close()
}

func (p PresetSetParams) Encode(o *Writer) {
	o.Open()
	o.OptStr("threadId", p.ThreadID)
	o.Str("name", p.Name)
	o.Close()
}

func (q ProviderQuotaSnapshot) Encode(o *Writer) {
	o.Open()
	o.Str("provider", q.Provider)
	o.OptStr("account", q.Account)
	o.Str("status", q.Status)
	o.Key("usedPct")
	o.Token(jsontext.Float(q.UsedPct))
	o.OptStr("remaining", q.Remaining)
	o.OptStr("resetsAt", q.ResetsAt)
	o.OptStr("cachedAt", q.CachedAt)
	o.Close()
}

func (m ModelSpendRow) Encode(o *Writer) {
	o.Open()
	o.Str("provider", m.Provider)
	o.Str("model", m.Model)
	o.Int("inputTokens", m.InputTokens)
	o.Int("outputTokens", m.OutputTokens)
	o.Int("cachedTokens", m.CachedTokens)
	o.Str("costUsd", m.CostUSD)
	o.Close()
}

func (p UsageReadParams) Encode(o *Writer) {
	o.Open()
	o.OptStr("threadId", p.ThreadID)
	encodeOptBool(o, "refresh", p.Refresh)
	o.Close()
}

func (r UsageReadResult) Encode(o *Writer) {
	o.Open()
	o.Int("reservePct", int64(r.ReservePct))
	o.Str("totalCostUsd", r.TotalCostUSD)
	o.Str("threadCostUsd", r.ThreadCostUSD)
	encodeSlice(o, "models", r.Models)
	encodeSlice(o, "quotas", r.Quotas)
	o.Close()
}
