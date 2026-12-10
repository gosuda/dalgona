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

func readOptionalASTSummary(d *jsontext.Decoder, dst **ASTDiffSummary) error {
	if d.PeekKind() == 'n' {
		return d.SkipValue()
	}
	summary, err := readASTDiffSummary(d)
	if err != nil {
		return err
	}
	*dst = &summary
	return nil
}

func readASTDiffSummary(d *jsontext.Decoder) (ASTDiffSummary, error) {
	var out ASTDiffSummary
	err := ReadMembers(d, func(name string, d *jsontext.Decoder) error {
		handled, err := readASTSummaryScalar(name, d, &out)
		if handled || err != nil {
			return err
		}
		return readASTSummarySlice(name, d, &out)
	})
	return out, err
}

func readASTSummaryScalar(name string, d *jsontext.Decoder, out *ASTDiffSummary) (bool, error) {
	switch name {
	case "path":
		v, err := ReadString(d)
		out.Path = v
		return true, err
	case "language":
		v, err := ReadString(d)
		out.Language = v
		return true, err
	case "changedLines":
		v, err := ReadInt(d)
		out.ChangedLines = v
		return true, err
	case "collapseBody":
		v, err := ReadBool(d)
		out.CollapseBody = v
		return true, err
	default:
		return false, nil
	}
}

func readASTSummarySlice(name string, d *jsontext.Decoder, out *ASTDiffSummary) error {
	switch name {
	case "symbols":
		return ReadArray(d, func() error {
			sym, err := readASTSymbolDelta(d)
			if err != nil {
				return err
			}
			out.Symbols = append(out.Symbols, sym)
			return nil
		})
	case "importsAdded":
		return readStringSlice(d, &out.ImportsAdded)
	case "importsRemoved":
		return readStringSlice(d, &out.ImportsRemoved)
	case "callsChanged":
		return readStringSlice(d, &out.CallsChanged)
	default:
		return d.SkipValue()
	}
}

func readASTSymbolDelta(d *jsontext.Decoder) (ASTSymbolDelta, error) {
	var out ASTSymbolDelta
	err := ReadMembers(d, func(name string, d *jsontext.Decoder) error {
		switch name {
		case "kind":
			v, err := ReadString(d)
			out.Kind = v
			return err
		case "name":
			v, err := ReadString(d)
			out.Name = v
			return err
		case "change":
			v, err := ReadString(d)
			out.Change = v
			return err
		case "signatureBefore":
			v, err := ReadString(d)
			out.SignatureBefore = v
			return err
		case "signatureAfter":
			v, err := ReadString(d)
			out.SignatureAfter = v
			return err
		case "line":
			v, err := ReadInt(d)
			out.Line = v
			return err
		default:
			return d.SkipValue()
		}
	})
	return out, err
}

func readStringSlice(d *jsontext.Decoder, dst *[]string) error {
	if d.PeekKind() == 'n' {
		return d.SkipValue()
	}
	return ReadArray(d, func() error {
		v, err := ReadString(d)
		if err != nil {
			return err
		}
		*dst = append(*dst, v)
		return nil
	})
}
