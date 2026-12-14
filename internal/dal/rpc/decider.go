package rpc

import "encoding/json/jsontext"

const (
	MethodDeciderList  = "dalgona/decider/list"
	MethodDeciderSet   = "dalgona/decider/set"
	MethodDeciderCheck = "dalgona/decider/check"
)

type DeciderCandidate struct {
	Spec          string `json:"spec"`
	Label         string `json:"label"`
	Provider      string `json:"provider"`
	Authenticated bool   `json:"authenticated"`
}

type DeciderListResponse struct {
	Selected   string             `json:"selected"`
	Resolved   string             `json:"resolved"`
	Candidates []DeciderCandidate `json:"candidates"`
}

type DeciderSetParams struct {
	Spec string `json:"spec"`
}

type DeciderCheckParams struct {
	Spec string `json:"spec"`
}

type DeciderCheckError struct {
	Kind    string `json:"kind"`
	Message string `json:"message"`
}

type DeciderCheckResponse struct {
	OK        bool               `json:"ok"`
	Model     string             `json:"model"`
	ElapsedMs int64              `json:"elapsedMs"`
	Error     *DeciderCheckError `json:"error"`
}

func (c DeciderCandidate) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, c) }

func (r DeciderListResponse) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, r) }

func (p DeciderSetParams) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, p) }

func (p DeciderCheckParams) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, p) }

func (e DeciderCheckError) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, e) }

func (r DeciderCheckResponse) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, r) }

func (c DeciderCandidate) Encode(o *Writer) {
	o.Open()
	o.Str("spec", c.Spec)
	o.Str("label", c.Label)
	o.Str("provider", c.Provider)
	o.Bool("authenticated", c.Authenticated)
	o.Close()
}

func (r DeciderListResponse) Encode(o *Writer) {
	o.Open()
	o.Str("selected", r.Selected)
	o.Str("resolved", r.Resolved)
	encodeSlice(o, "candidates", r.Candidates)
	o.Close()
}

func (p DeciderSetParams) Encode(o *Writer) {
	o.Open()
	o.Str("spec", p.Spec)
	o.Close()
}

func (p DeciderCheckParams) Encode(o *Writer) {
	DeciderSetParams(p).Encode(o)
}

func (e DeciderCheckError) Encode(o *Writer) {
	o.Open()
	o.Str("kind", e.Kind)
	o.Str("message", e.Message)
	o.Close()
}

func (r DeciderCheckResponse) Encode(o *Writer) {
	o.Open()
	o.Bool("ok", r.OK)
	o.Str("model", r.Model)
	o.Int("elapsedMs", r.ElapsedMs)
	o.Key("error")
	if r.Error == nil {
		o.Null()
	} else {
		r.Error.Encode(o)
	}
	o.Close()
}
