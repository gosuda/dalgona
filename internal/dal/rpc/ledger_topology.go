package rpc

import "encoding/json/jsontext"

const (
	MethodBtwAsk          = "dalgona/btw/ask"
	MethodUndoFiles       = "dalgona/thread/undoFiles"
	MethodHandoff         = "dalgona/thread/handoff"
	MethodTopologyRead    = "dalgona/topology/read"
	MethodTopologyUpdated = "dalgona/topology/updated"
	MethodRecipeRun       = "dalgona/recipe/run"
	MethodThreadExport    = "dalgona/thread/export"
	MethodBugBundle       = "dalgona/bug/bundle"
	MethodLSPQuery        = "dalgona/lsp/query"
)

const (
	RecipeRunStatusStarted   = "started"
	RecipeRunStatusRunning   = "running"
	RecipeRunStatusCompleted = "completed"
	RecipeRunStatusFailed    = "failed"
)

type (
	BtwAskParams struct {
		ThreadID string `json:"threadId"`
		Question string `json:"question"`
	}
	BtwAskResult struct {
		Answer string `json:"answer"`
		Model  string `json:"model,omitzero"`
	}
	UndoFilesParams struct {
		ThreadID string `json:"threadId"`
		DryRun   bool   `json:"dryRun,omitzero"`
	}
	UndoFileEntry struct {
		Path        string `json:"path"`
		RestoredSHA string `json:"restoredSha"`
	}
	UndoFilesResult struct {
		TurnID string          `json:"turnId"`
		Files  []UndoFileEntry `json:"files"`
	}
	HandoffParams struct {
		ThreadID string `json:"threadId"`
		Goal     string `json:"goal,omitzero"`
	}
	HandoffResult struct {
		NewThreadID string `json:"newThreadId"`
		Brief       string `json:"brief"`
	}
	TopologyNode struct {
		ID         string   `json:"id"`
		Label      string   `json:"label"`
		Role       string   `json:"role,omitzero"`
		Model      string   `json:"model,omitzero"`
		State      string   `json:"state"`
		Needs      []string `json:"needs,omitzero"`
		Writes     []string `json:"writes,omitzero"`
		Summary    string   `json:"summary,omitzero"`
		DurationMs int64    `json:"durationMs,omitzero"`
	}
	TopologyEdge struct {
		From string `json:"from"`
		To   string `json:"to"`
		Kind string `json:"kind"`
	}
	TopologyReadParams struct {
		ThreadID string `json:"threadId"`
	}
	TopologyReadResult struct {
		Recipe      string         `json:"recipe,omitzero"`
		ActiveCount int            `json:"activeCount"`
		DoneCount   int            `json:"doneCount"`
		FailedCount int            `json:"failedCount"`
		D2Source    string         `json:"d2Source"`
		Nodes       []TopologyNode `json:"nodes"`
		Edges       []TopologyEdge `json:"edges"`
	}
	TopologyUpdatedNotification struct {
		ThreadID    string         `json:"threadId"`
		Recipe      string         `json:"recipe,omitzero"`
		ActiveCount int            `json:"activeCount"`
		DoneCount   int            `json:"doneCount"`
		FailedCount int            `json:"failedCount"`
		D2Source    string         `json:"d2Source"`
		Nodes       []TopologyNode `json:"nodes"`
		Edges       []TopologyEdge `json:"edges"`
	}
	RecipeRunParams struct {
		ThreadID    string         `json:"threadId,omitzero"`
		Target      string         `json:"target"`
		Prompt      string         `json:"prompt,omitzero"`
		Args        jsontext.Value `json:"args,omitzero"`
		Cwd         string         `json:"cwd,omitzero"`
		OperationID string         `json:"operationId,omitzero"`
	}
	RecipeRunResult struct {
		RunID    string `json:"runId"`
		ThreadID string `json:"threadId"`
		Target   string `json:"target"`
		Status   string `json:"status"`
	}
	ThreadExportParams struct {
		ThreadID string `json:"threadId"`
		Format   string `json:"format,omitzero"`
	}
	ThreadExportResult struct {
		Content  string `json:"content"`
		Filename string `json:"filename"`
	}
	BugBundleParams struct {
		ThreadID   string `json:"threadId,omitzero"`
		Submit     bool   `json:"submit,omitzero"`
		Note       string `json:"note,omitzero"`
		BundlePath string `json:"bundlePath,omitzero"`
		Digest     string `json:"digest,omitzero"`
	}
	BugBundleResult struct {
		BundlePath    string `json:"bundlePath"`
		IssueURL      string `json:"issueUrl,omitzero"`
		RedactedCount int    `json:"redactedCount"`
		Digest        string `json:"digest,omitzero"`
	}
	LSPQueryParams struct {
		Cwd  string `json:"cwd,omitzero"`
		Op   string `json:"op"`
		Path string `json:"path"`
		Line int    `json:"line,omitzero"`
		Col  int    `json:"col,omitzero"`
	}
	LSPLocation struct {
		Path string `json:"path"`
		Line int    `json:"line"`
		Col  int    `json:"col"`
		Text string `json:"text,omitzero"`
	}
	LSPQueryResult struct {
		Available   bool          `json:"available"`
		Hover       string        `json:"hover,omitzero"`
		Locations   []LSPLocation `json:"locations,omitzero"`
		Diagnostics []string      `json:"diagnostics,omitzero"`
	}
)

func (p BtwAskParams) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, p) }

func (p BtwAskParams) Encode(o *Writer) {
	o.Open()
	o.Str("threadId", p.ThreadID)
	o.Str("question", p.Question)
	o.Close()
}

func (r BtwAskResult) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, r) }

func (r BtwAskResult) Encode(o *Writer) {
	o.Open()
	o.Str("answer", r.Answer)
	o.OptStr("model", r.Model)
	o.Close()
}

func (p UndoFilesParams) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, p) }

func (p UndoFilesParams) Encode(o *Writer) {
	o.Open()
	o.Str("threadId", p.ThreadID)
	encodeOptBool(o, "dryRun", p.DryRun)
	o.Close()
}

func (e UndoFileEntry) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, e) }

func (e UndoFileEntry) Encode(o *Writer) {
	o.Open()
	o.Str("path", e.Path)
	o.Str("restoredSha", e.RestoredSHA)
	o.Close()
}

func (r UndoFilesResult) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, r) }

func (r UndoFilesResult) Encode(o *Writer) {
	o.Open()
	o.Str("turnId", r.TurnID)
	encodeSlice(o, "files", r.Files)
	o.Close()
}

func (p HandoffParams) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, p) }

func (p HandoffParams) Encode(o *Writer) {
	o.Open()
	o.Str("threadId", p.ThreadID)
	o.OptStr("goal", p.Goal)
	o.Close()
}

func (r HandoffResult) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, r) }

func (r HandoffResult) Encode(o *Writer) {
	o.Open()
	o.Str("newThreadId", r.NewThreadID)
	o.Str("brief", r.Brief)
	o.Close()
}

func (n TopologyNode) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, n) }

func (n TopologyNode) Encode(o *Writer) {
	o.Open()
	o.Str("id", n.ID)
	o.Str("label", n.Label)
	o.OptStr("role", n.Role)
	o.OptStr("model", n.Model)
	o.Str("state", n.State)
	encodeOptStrings(o, "needs", n.Needs)
	encodeOptStrings(o, "writes", n.Writes)
	o.OptStr("summary", n.Summary)
	encodeOptInt(o, "durationMs", n.DurationMs)
	o.Close()
}

func (e TopologyEdge) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, e) }

func (e TopologyEdge) Encode(o *Writer) {
	o.Open()
	o.Str("from", e.From)
	o.Str("to", e.To)
	o.Str("kind", e.Kind)
	o.Close()
}

func (p TopologyReadParams) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, p) }

func (p TopologyReadParams) Encode(o *Writer) {
	o.Open()
	o.Str("threadId", p.ThreadID)
	o.Close()
}

func (r TopologyReadResult) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, r) }

func (r TopologyReadResult) Encode(o *Writer) {
	o.Open()
	o.OptStr("recipe", r.Recipe)
	o.Int("activeCount", int64(r.ActiveCount))
	o.Int("doneCount", int64(r.DoneCount))
	o.Int("failedCount", int64(r.FailedCount))
	o.Str("d2Source", r.D2Source)
	encodeSlice(o, "nodes", r.Nodes)
	encodeSlice(o, "edges", r.Edges)
	o.Close()
}

func (p RecipeRunParams) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, p) }

func (p RecipeRunParams) Encode(o *Writer) {
	o.Open()
	o.OptStr("threadId", p.ThreadID)
	o.Str("target", p.Target)
	o.OptStr("prompt", p.Prompt)
	if len(p.Args) > 0 {
		o.Key("args")
		o.Value(p.Args)
	}
	o.OptStr("cwd", p.Cwd)
	o.OptStr("operationId", p.OperationID)
	o.Close()
}

func (r RecipeRunResult) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, r) }

func (r RecipeRunResult) Encode(o *Writer) {
	o.Open()
	o.Str("runId", r.RunID)
	o.Str("threadId", r.ThreadID)
	o.Str("target", r.Target)
	o.Str("status", r.Status)
	o.Close()
}

func (p ThreadExportParams) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, p) }

func (p ThreadExportParams) Encode(o *Writer) {
	o.Open()
	o.Str("threadId", p.ThreadID)
	o.OptStr("format", p.Format)
	o.Close()
}

func (r ThreadExportResult) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, r) }

func (r ThreadExportResult) Encode(o *Writer) {
	o.Open()
	o.Str("content", r.Content)
	o.Str("filename", r.Filename)
	o.Close()
}

func (p BugBundleParams) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, p) }

func (p BugBundleParams) Encode(o *Writer) {
	o.Open()
	o.OptStr("threadId", p.ThreadID)
	encodeOptBool(o, "submit", p.Submit)
	o.OptStr("note", p.Note)
	o.Close()
}

func (r BugBundleResult) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, r) }

func (r BugBundleResult) Encode(o *Writer) {
	o.Open()
	o.Str("bundlePath", r.BundlePath)
	o.OptStr("issueUrl", r.IssueURL)
	o.Int("redactedCount", int64(r.RedactedCount))
	o.Close()
}

func (p LSPQueryParams) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, p) }

func (p LSPQueryParams) Encode(o *Writer) {
	o.Open()
	o.OptStr("cwd", p.Cwd)
	o.Str("op", p.Op)
	o.Str("path", p.Path)
	encodeOptInt(o, "line", int64(p.Line))
	encodeOptInt(o, "col", int64(p.Col))
	o.Close()
}

func (l LSPLocation) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, l) }

func (l LSPLocation) Encode(o *Writer) {
	o.Open()
	o.Str("path", l.Path)
	o.Int("line", int64(l.Line))
	o.Int("col", int64(l.Col))
	o.OptStr("text", l.Text)
	o.Close()
}

func (r LSPQueryResult) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, r) }

func (r LSPQueryResult) Encode(o *Writer) {
	o.Open()
	o.Bool("available", r.Available)
	o.OptStr("hover", r.Hover)
	if len(r.Locations) > 0 {
		encodeSlice(o, "locations", r.Locations)
	}
	encodeOptStrings(o, "diagnostics", r.Diagnostics)
	o.Close()
}

func encodeOptBool(o *Writer, name string, value bool) {
	if value {
		o.Bool(name, true)
	}
}

func encodeOptInt(o *Writer, name string, value int64) {
	if value != 0 {
		o.Int(name, value)
	}
}

func encodeOptStrings(o *Writer, name string, values []string) {
	if len(values) > 0 {
		encodeStringArray(o, name, values)
	}
}
