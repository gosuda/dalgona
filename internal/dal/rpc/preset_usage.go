package rpc

import (
	"encoding/json/jsontext"
	"maps"
	"slices"
)

const (
	MethodPresetList = "dalgona/preset/list"
	MethodPresetSet  = "dalgona/preset/set"
	MethodRoleSet    = "dalgona/role/set"
	MethodUsageRead  = "dalgona/usage/read"
)

const (
	PresetScopeGlobal = "global"
	PresetScopeThread = "thread"
)

const (
	PresetRoleDefault = "default"
	PresetRoleSlow    = "slow"
	PresetRoleSmol    = "smol"
	PresetRoleAdvisor = "advisor"
)

const (
	QuotaKindWindows     = "windows"
	QuotaKindBalance     = "balance"
	QuotaKindLocalOnly   = "localOnly"
	QuotaKindUnavailable = "unavailable"
)

type (
	PresetRoleSpec struct {
		Model     string   `json:"model"`
		Effort    string   `json:"effort,omitzero"`
		Fallbacks []string `json:"fallbacks,omitzero"`
	}
	RoleOverrideState struct {
		Role      string `json:"role"`
		Model     string `json:"model,omitzero"`
		Effort    string `json:"effort,omitzero"`
		Inherited bool   `json:"inherited"`
		Scope     string `json:"scope,omitzero"`
	}
	PresetItem struct {
		Name    string                    `json:"name"`
		Default string                    `json:"default"`
		Slow    string                    `json:"slow"`
		Smol    string                    `json:"smol"`
		Advisor string                    `json:"advisor,omitzero"`
		Active  bool                      `json:"active"`
		Builtin bool                      `json:"builtin"`
		Roles   map[string]PresetRoleSpec `json:"roles,omitzero"`
	}
	PresetListParams struct {
		ThreadID string `json:"threadId,omitzero"`
	}
	PresetListResult struct {
		Active          string                       `json:"active"`
		Presets         []PresetItem                 `json:"presets"`
		Scope           string                       `json:"scope,omitzero"`
		GlobalActive    string                       `json:"globalActive,omitzero"`
		ThreadPreset    string                       `json:"threadPreset,omitzero"`
		PresetInherited bool                         `json:"presetInherited,omitzero"`
		Advisor         string                       `json:"advisor,omitzero"`
		Roles           map[string]RoleOverrideState `json:"roles,omitzero"`
	}
	PresetSetParams struct {
		ThreadID string `json:"threadId,omitzero"`
		Name     string `json:"name,omitzero"`
		Scope    string `json:"scope,omitzero"`
		Reset    bool   `json:"reset,omitzero"`
	}
	RoleSetParams struct {
		ThreadID string `json:"threadId,omitzero"`
		Scope    string `json:"scope,omitzero"`
		Role     string `json:"role"`
		Model    string `json:"model,omitzero"`
		Effort   string `json:"effort,omitzero"`
		Reset    bool   `json:"reset,omitzero"`
	}
	RoleSetResult struct {
		Scope     string                       `json:"scope"`
		ThreadID  string                       `json:"threadId,omitzero"`
		Role      string                       `json:"role"`
		Model     string                       `json:"model,omitzero"`
		Effort    string                       `json:"effort,omitzero"`
		Inherited bool                         `json:"inherited"`
		Active    string                       `json:"active,omitzero"`
		Roles     map[string]RoleOverrideState `json:"roles,omitzero"`
	}
	QuotaWindow struct {
		ID         string  `json:"id,omitzero"`
		Label      string  `json:"label"`
		UsedPct    float64 `json:"usedPct,omitzero"`
		HasUsedPct bool    `json:"hasUsedPct,omitzero"`
		Used       float64 `json:"used,omitzero"`
		Limit      float64 `json:"limit,omitzero"`
		Remaining  float64 `json:"remaining,omitzero"`
		Unit       string  `json:"unit,omitzero"`
		ResetsAt   string  `json:"resetsAt,omitzero"`
		Exhausted  bool    `json:"exhausted,omitzero"`
	}
	QuotaBalance struct {
		Amount    float64 `json:"amount"`
		Used      float64 `json:"used,omitzero"`
		Limit     float64 `json:"limit,omitzero"`
		HasLimit  bool    `json:"hasLimit,omitzero"`
		Currency  string  `json:"currency,omitzero"`
		Unit      string  `json:"unit,omitzero"`
		Formatted string  `json:"formatted,omitzero"`
	}
	ProviderQuotaSnapshot struct {
		Provider  string        `json:"provider"`
		Account   string        `json:"account,omitzero"`
		Kind      string        `json:"kind,omitzero"`
		Status    string        `json:"status"`
		Plan      string        `json:"plan,omitzero"`
		UsedPct   float64       `json:"usedPct"`
		Remaining string        `json:"remaining,omitzero"`
		ResetsAt  string        `json:"resetsAt,omitzero"`
		CachedAt  string        `json:"cachedAt,omitzero"`
		Windows   []QuotaWindow `json:"windows,omitzero"`
		Balance   *QuotaBalance `json:"balance,omitzero"`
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

func (r RoleOverrideState) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, r) }

func (p PresetItem) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, p) }

func (p PresetListParams) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, p) }

func (r PresetListResult) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, r) }

func (p PresetSetParams) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, p) }

func (p RoleSetParams) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, p) }

func (r RoleSetResult) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, r) }

func (w QuotaWindow) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, w) }

func (b QuotaBalance) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, b) }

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

func (r RoleOverrideState) Encode(o *Writer) {
	o.Open()
	o.Str("role", r.Role)
	o.OptStr("model", r.Model)
	o.OptStr("effort", r.Effort)
	o.Bool("inherited", r.Inherited)
	o.OptStr("scope", r.Scope)
	o.Close()
}

func (p PresetItem) Encode(o *Writer) {
	o.Open()
	o.Str("name", p.Name)
	o.Str("default", p.Default)
	o.Str("slow", p.Slow)
	o.Str("smol", p.Smol)
	o.OptStr("advisor", p.Advisor)
	o.Bool("active", p.Active)
	o.Bool("builtin", p.Builtin)
	encodePresetRoles(o, p.Roles)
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
	o.OptStr("scope", r.Scope)
	o.OptStr("globalActive", r.GlobalActive)
	o.OptStr("threadPreset", r.ThreadPreset)
	encodeOptBool(o, "presetInherited", r.PresetInherited)
	o.OptStr("advisor", r.Advisor)
	encodeRoleOverrides(o, r.Roles)
	o.Close()
}

func (p PresetSetParams) Encode(o *Writer) {
	o.Open()
	o.OptStr("threadId", p.ThreadID)
	o.OptStr("name", p.Name)
	o.OptStr("scope", p.Scope)
	encodeOptBool(o, "reset", p.Reset)
	o.Close()
}

func (p RoleSetParams) Encode(o *Writer) {
	o.Open()
	o.OptStr("threadId", p.ThreadID)
	o.OptStr("scope", p.Scope)
	o.Str("role", p.Role)
	o.OptStr("model", p.Model)
	o.OptStr("effort", p.Effort)
	encodeOptBool(o, "reset", p.Reset)
	o.Close()
}

func (r RoleSetResult) Encode(o *Writer) {
	o.Open()
	o.Str("scope", r.Scope)
	o.OptStr("threadId", r.ThreadID)
	o.Str("role", r.Role)
	o.OptStr("model", r.Model)
	o.OptStr("effort", r.Effort)
	o.Bool("inherited", r.Inherited)
	o.OptStr("active", r.Active)
	encodeRoleOverrides(o, r.Roles)
	o.Close()
}

func (w QuotaWindow) Encode(o *Writer) {
	o.Open()
	o.OptStr("id", w.ID)
	o.Str("label", w.Label)
	if w.HasUsedPct || w.UsedPct != 0 {
		encodeFloat(o, "usedPct", w.UsedPct)
	}
	encodeOptBool(o, "hasUsedPct", w.HasUsedPct)
	encodeOptFloat(o, "used", w.Used)
	encodeOptFloat(o, "limit", w.Limit)
	encodeOptFloat(o, "remaining", w.Remaining)
	o.OptStr("unit", w.Unit)
	o.OptStr("resetsAt", w.ResetsAt)
	encodeOptBool(o, "exhausted", w.Exhausted)
	o.Close()
}

func (b QuotaBalance) Encode(o *Writer) {
	o.Open()
	encodeFloat(o, "amount", b.Amount)
	encodeOptFloat(o, "used", b.Used)
	if b.HasLimit || b.Limit != 0 {
		encodeFloat(o, "limit", b.Limit)
	}
	encodeOptBool(o, "hasLimit", b.HasLimit)
	o.OptStr("currency", b.Currency)
	o.OptStr("unit", b.Unit)
	o.OptStr("formatted", b.Formatted)
	o.Close()
}

func (q ProviderQuotaSnapshot) Encode(o *Writer) {
	o.Open()
	o.Str("provider", q.Provider)
	o.OptStr("account", q.Account)
	o.OptStr("kind", q.Kind)
	o.Str("status", q.Status)
	o.OptStr("plan", q.Plan)
	encodeFloat(o, "usedPct", q.UsedPct)
	o.OptStr("remaining", q.Remaining)
	o.OptStr("resetsAt", q.ResetsAt)
	o.OptStr("cachedAt", q.CachedAt)
	if len(q.Windows) > 0 {
		encodeSlice(o, "windows", q.Windows)
	}
	if q.Balance != nil {
		o.Key("balance")
		q.Balance.Encode(o)
	}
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

func encodePresetRoles(o *Writer, roles map[string]PresetRoleSpec) {
	if len(roles) == 0 {
		return
	}
	o.Key("roles")
	o.Open()
	for _, key := range slices.Sorted(maps.Keys(roles)) {
		o.Key(key)
		roles[key].Encode(o)
	}
	o.Close()
}

func encodeRoleOverrides(o *Writer, roles map[string]RoleOverrideState) {
	if len(roles) == 0 {
		return
	}
	o.Key("roles")
	o.Open()
	for _, key := range slices.Sorted(maps.Keys(roles)) {
		o.Key(key)
		roles[key].Encode(o)
	}
	o.Close()
}

func encodeFloat(o *Writer, name string, value float64) {
	o.Key(name)
	o.Token(jsontext.Float(value))
}

func encodeOptFloat(o *Writer, name string, value float64) {
	if value != 0 {
		encodeFloat(o, name, value)
	}
}
