package rpc

import "encoding/json/jsontext"

const (
	MethodFlowQuery    = "dalgona/flow/query"
	MethodSymbolSearch = "dalgona/symbol/search"
)

type (
	ASTSymbolDelta struct {
		Kind            string `json:"kind"`
		Name            string `json:"name"`
		Change          string `json:"change"`
		SignatureBefore string `json:"signatureBefore,omitzero"`
		SignatureAfter  string `json:"signatureAfter,omitzero"`
		Line            int    `json:"line"`
	}
	ASTDiffSummary struct {
		Path           string           `json:"path"`
		Language       string           `json:"language"`
		ChangedLines   int              `json:"changedLines"`
		CollapseBody   bool             `json:"collapseBody"`
		Symbols        []ASTSymbolDelta `json:"symbols"`
		ImportsAdded   []string         `json:"importsAdded"`
		ImportsRemoved []string         `json:"importsRemoved"`
		CallsChanged   []string         `json:"callsChanged"`
	}
	FlowCaller struct {
		Path    string `json:"path"`
		Line    int    `json:"line"`
		Symbol  string `json:"symbol"`
		Updated bool   `json:"updated"`
		Snippet string `json:"snippet"`
	}
	FlowQueryParams struct {
		ThreadID string `json:"threadId"`
		Symbol   string `json:"symbol,omitzero"`
		Path     string `json:"path,omitzero"`
	}
	FlowQueryResult struct {
		Symbols   []string     `json:"symbols"`
		Updated   []FlowCaller `json:"updated"`
		Untouched []FlowCaller `json:"untouched"`
	}
	SymbolSearchParams struct {
		Cwd   string `json:"cwd,omitzero"`
		Query string `json:"query"`
		Limit int    `json:"limit,omitzero"`
	}
	SymbolMatch struct {
		Name    string `json:"name"`
		Kind    string `json:"kind"`
		Path    string `json:"path"`
		Line    int    `json:"line"`
		EndLine int    `json:"endLine"`
	}
	SymbolSearchResult struct {
		Symbols []SymbolMatch `json:"symbols"`
	}
)

func (d ASTSymbolDelta) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, d) }

func (s ASTDiffSummary) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, s) }

func (c FlowCaller) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, c) }

func (p FlowQueryParams) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, p) }

func (r FlowQueryResult) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, r) }

func (p SymbolSearchParams) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, p) }

func (m SymbolMatch) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, m) }

func (r SymbolSearchResult) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, r) }

func (d ASTSymbolDelta) Encode(o *Writer) {
	o.Open()
	o.Str("kind", d.Kind)
	o.Str("name", d.Name)
	o.Str("change", d.Change)
	o.OptStr("signatureBefore", d.SignatureBefore)
	o.OptStr("signatureAfter", d.SignatureAfter)
	o.Int("line", int64(d.Line))
	o.Close()
}

func (s ASTDiffSummary) Encode(o *Writer) {
	o.Open()
	o.Str("path", s.Path)
	o.Str("language", s.Language)
	o.Int("changedLines", int64(s.ChangedLines))
	o.Bool("collapseBody", s.CollapseBody)
	o.Key("symbols")
	o.OpenArray()
	for _, sym := range s.Symbols {
		sym.Encode(o)
	}
	o.CloseArray()
	encodeStringArray(o, "importsAdded", s.ImportsAdded)
	encodeStringArray(o, "importsRemoved", s.ImportsRemoved)
	encodeStringArray(o, "callsChanged", s.CallsChanged)
	o.Close()
}

func (c FlowCaller) Encode(o *Writer) {
	o.Open()
	o.Str("path", c.Path)
	o.Int("line", int64(c.Line))
	o.Str("symbol", c.Symbol)
	o.Bool("updated", c.Updated)
	o.Str("snippet", c.Snippet)
	o.Close()
}

func (p FlowQueryParams) Encode(o *Writer) {
	o.Open()
	o.Str("threadId", p.ThreadID)
	o.OptStr("symbol", p.Symbol)
	o.OptStr("path", p.Path)
	o.Close()
}

func (r FlowQueryResult) Encode(o *Writer) {
	o.Open()
	encodeStringArray(o, "symbols", r.Symbols)
	encodeFlowCallers(o, "updated", r.Updated)
	encodeFlowCallers(o, "untouched", r.Untouched)
	o.Close()
}

func (p SymbolSearchParams) Encode(o *Writer) {
	o.Open()
	o.OptStr("cwd", p.Cwd)
	o.Str("query", p.Query)
	if p.Limit != 0 {
		o.Int("limit", int64(p.Limit))
	}
	o.Close()
}

func (m SymbolMatch) Encode(o *Writer) {
	o.Open()
	o.Str("name", m.Name)
	o.Str("kind", m.Kind)
	o.Str("path", m.Path)
	o.Int("line", int64(m.Line))
	o.Int("endLine", int64(m.EndLine))
	o.Close()
}

func (r SymbolSearchResult) Encode(o *Writer) {
	o.Open()
	o.Key("symbols")
	o.OpenArray()
	for _, sym := range r.Symbols {
		sym.Encode(o)
	}
	o.CloseArray()
	o.Close()
}

func encodeStringArray(o *Writer, key string, items []string) {
	o.Key(key)
	o.OpenArray()
	for _, item := range items {
		o.Text(item)
	}
	o.CloseArray()
}

func encodeFlowCallers(o *Writer, key string, callers []FlowCaller) {
	o.Key(key)
	o.OpenArray()
	for _, caller := range callers {
		caller.Encode(o)
	}
	o.CloseArray()
}
