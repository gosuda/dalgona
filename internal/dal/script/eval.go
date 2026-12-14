package script

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/tool"
)

const evalSchema = `{"type":"object","properties":{"code":{"type":"string","description":"Cell source. The last expression is the result."},"lang":{"type":"string","enum":["star","js"],"description":"Cell language: star (Starlark, the default) or js (JavaScript via QuickJS)."},"uses":{"type":"array","items":{"type":"string"},"description":"Tool names this cell may call. Each MUST be in the eval allow list. Omit to use the whole allow list."},"data":{"description":"Any JSON value. The cell reads it as data."}},"required":["code"],"additionalProperties":false}`

const evalDescription = "Run one durable cell. Pass `lang` `star` (default) for Starlark or `js` for JavaScript (QuickJS, ES2023). The cell sees `ctx`, `tools` (the same as `ctx.tools`), and `data` (the request `data`, or None). The last expression is the result. In Starlark `print` writes lines, in JavaScript `console.log`; both are captured. Starlark: `tools.websearch(query=\"maple\")` or `tools[\"<name>\"](arg = value)`; JavaScript cells call `tools.<name>({arg: value})`. Only tools in the cell's uses run. A failed call stops the cell; `ctx.try_call(tools.<name>, arg = value)` returns `struct(ok, value, error)` instead. Run calls at the same time with `s = ctx.scope(limit)`, `s.tools.<name>(...)`, and `s.all()`, which returns results in submission order. Start children with `ctx.spawn(prompt)` and join them with `ctx.wait(ids)`. Judge with `ctx.judge(state, questions)` and `ctx.judge_batch(states, questions)`. A recovered cell replays recorded effects; a cell whose effect was interrupted ends with status `indeterminate`."

type EvalOptions struct {
	Mode   config.ToolMode
	Tools  []tool.Spec
	Config config.EvalConfig
}

type Eval struct {
	fx    Effects
	tools []tool.Spec
	spec  tool.Spec
	reach nameSet
	allow nameSet
}

type evalRequest struct {
	code    string
	codeSet bool
	lang    string
	uses    []string
	usesSet bool
	data    jsontext.Value
}

func NewEval(fx Effects, opts EvalOptions) *Eval {
	tools := make([]tool.Spec, 0, len(opts.Tools))
	names := make([]string, 0, len(opts.Tools))
	for _, spec := range opts.Tools {
		if inCells(spec.Name) {
			tools = append(tools, spec)
			names = append(names, spec.Name)
		}
	}
	allow := names
	if opts.Config.Set {
		allow = opts.Config.Uses
	}
	return &Eval{
		fx:    fx,
		tools: tools,
		spec:  tool.Spec{Name: EvalName, Description: describeEval(FoldedTools(opts.Mode, tools)), Schema: jsontext.Value(evalSchema)},
		reach: newNameSet(names),
		allow: newNameSet(allow),
	}
}

func describeEval(folded []tool.Spec) string {
	if len(folded) == 0 {
		return evalDescription
	}
	var b strings.Builder
	b.WriteString(evalDescription)
	b.WriteString("\n\nTools reachable only from cells:")
	for _, spec := range folded {
		line, _, _ := strings.Cut(spec.Description, "\n")
		b.WriteString("\n")
		b.WriteString(spec.Name)
		b.WriteString(": ")
		b.WriteString(strings.TrimSpace(line))
	}
	return b.String()
}

func (e *Eval) Spec() tool.Spec   { return e.spec }
func (e *Eval) Class() tool.Class { return tool.ClassScript }

func (e *Eval) Run(ctx context.Context, call tool.Call, _ tool.Env) (tool.Result, error) {
	req, _, outcome := e.request(call.Args)
	if outcome.Status != "" {
		return ReplyResult(call.ID, outcome)
	}
	start, done, err := e.fx.Started(RunStart{ID: call.ID, Entry: EvalName, Source: []byte(req.code), Args: call.Args, Seed: NewSeed()})
	if err != nil {
		return tool.Result{}, fmt.Errorf("eval %s: start run: %w", call.ID, err)
	}
	if done != nil {
		return ReplyResult(call.ID, *done)
	}
	outcome, err = Complete(context.WithoutCancel(ctx), e.fx, start.ID, e.started(ctx, start))
	if err != nil {
		return tool.Result{}, fmt.Errorf("eval %s: %w", call.ID, err)
	}
	return ReplyResult(call.ID, outcome)
}

func (e *Eval) started(ctx context.Context, start RunStart) Outcome {
	req, allow, outcome := e.request(start.Args)
	if outcome.Status != "" {
		return outcome
	}
	return e.execute(ctx, start, req, allow)
}

func (e *Eval) request(args jsontext.Value) (evalRequest, nameSet, Outcome) {
	req, err := parseEvalArgs(args)
	if err != nil {
		return evalRequest{}, nil, stopped(StatusFailed, codeInvalid, "eval: "+err.Error(), stageArgs)
	}
	if !req.usesSet {
		return req, e.allow, Outcome{}
	}
	for _, name := range req.uses {
		if !e.allow.has(name) {
			return evalRequest{}, nil, stopped(StatusDenied, codeScope, fmt.Sprintf("uses entry %s is not in the eval allow list", name), stageUses)
		}
	}
	return req, newNameSet(req.uses), Outcome{}
}

func (e *Eval) execute(ctx context.Context, start RunStart, req evalRequest, allow nameSet) Outcome {
	r := newRun(e.fx, start.ID, runConfig{reach: e.reach, allow: allow})
	if req.lang == "js" {
		return r.executeJS(ctx, start.Source, req.data, start.Seed)
	}
	env, end := r.begin(ctx, start.Seed)
	defer end()
	data, err := FromJSON(req.data)
	if err != nil {
		return stopped(StatusFailed, codeInvalid, "eval: data: "+err.Error(), stageArgs)
	}
	env = r.WithContext(env)
	env["data"] = data
	value, err := r.ExecCell(ctx, EvalName, start.Source, env)
	outcome := r.Finish(ctx, value, err)
	if parse, ok := errors.AsType[*parseError](err); ok && parse.file != nil && outcome.Error.Stage == stageParse {
		outcome.Error.Message += e.callHint(parse)
	}
	return outcome
}

func parseEvalArgs(args jsontext.Value) (evalRequest, error) {
	dec := jsontext.NewDecoder(bytes.NewReader(args))
	if tok, err := dec.ReadToken(); err != nil || tok.Kind() != jsontext.KindBeginObject {
		return evalRequest{}, errors.New("arguments must be a JSON object")
	}
	var req evalRequest
	for dec.PeekKind() == jsontext.KindString {
		key, err := dec.ReadToken()
		if err != nil {
			return evalRequest{}, err
		}
		if err := req.readField(dec, key.String()); err != nil {
			return evalRequest{}, err
		}
	}
	if err := req.endArgs(dec); err != nil {
		return evalRequest{}, err
	}
	return req, nil
}

func (req *evalRequest) endArgs(dec *jsontext.Decoder) error {
	if tok, err := dec.ReadToken(); err != nil || tok.Kind() != jsontext.KindEndObject {
		return errors.New("arguments must be a JSON object")
	}
	if _, err := dec.ReadToken(); err == nil {
		return errors.New("arguments must be a single JSON object")
	}
	if !req.codeSet {
		return errors.New("code is required")
	}
	return nil
}

func (req *evalRequest) readField(dec *jsontext.Decoder, key string) error {
	switch key {
	case "code":
		tok, err := dec.ReadToken()
		if err != nil || tok.Kind() != jsontext.KindString {
			return errors.New("code must be a string")
		}
		req.code, req.codeSet = tok.String(), true
		return nil
	case "lang":
		return req.readLang(dec)
	case "uses":
		uses, err := readStrings(dec)
		if err != nil {
			return fmt.Errorf("uses: %w", err)
		}
		req.uses, req.usesSet = uses, true
		return nil
	case "data":
		return req.readData(dec)
	default:
		return fmt.Errorf("unknown field %q", key)
	}
}

func (req *evalRequest) readData(dec *jsontext.Decoder) error {
	value, err := dec.ReadValue()
	if err != nil {
		return fmt.Errorf("data: %w", err)
	}
	req.data = value.Clone()
	return nil
}

func (req *evalRequest) readLang(dec *jsontext.Decoder) error {
	tok, err := dec.ReadToken()
	if err != nil || tok.Kind() != jsontext.KindString {
		return errors.New("lang must be a string")
	}
	if tok.String() != "star" && tok.String() != "js" {
		return errors.New("lang must be star or js")
	}
	req.lang = tok.String()
	return nil
}

func readStrings(dec *jsontext.Decoder) ([]string, error) {
	if tok, err := dec.ReadToken(); err != nil || tok.Kind() != jsontext.KindBeginArray {
		return nil, errors.New("must be an array of strings")
	}
	items := []string{}
	for dec.PeekKind() == jsontext.KindString {
		tok, err := dec.ReadToken()
		if err != nil {
			return nil, err
		}
		items = append(items, tok.String())
	}
	if tok, err := dec.ReadToken(); err != nil || tok.Kind() != jsontext.KindEndArray {
		return nil, errors.New("must be an array of strings")
	}
	return items, nil
}

func ReplyResult(id string, outcome Outcome) (tool.Result, error) {
	reply, err := outcome.Reply(id)
	if err != nil {
		return tool.Result{}, err
	}
	return tool.Result{Output: reply, OK: outcome.Status == StatusCompleted}, nil
}

func (o Outcome) Reply(id string) ([]byte, error) {
	var buf bytes.Buffer
	enc := newEncoder(&buf)
	err := errors.Join(
		enc.WriteToken(jsontext.BeginObject),
		writeString(enc, "invocation_id", id),
		writeString(enc, "status", string(o.Status)),
		o.writeResult(enc),
		o.writePrints(enc),
		enc.WriteToken(jsontext.EndObject),
	)
	if err != nil {
		return nil, fmt.Errorf("encode reply: %w", err)
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

func (o Outcome) writeResult(enc *jsontext.Encoder) error {
	if o.Status == StatusCompleted {
		return errors.Join(enc.WriteToken(jsontext.String("value")), enc.WriteValue(o.Value))
	}
	return errors.Join(
		enc.WriteToken(jsontext.String("error")),
		enc.WriteToken(jsontext.BeginObject),
		writeString(enc, "code", o.Error.Code),
		writeString(enc, "message", o.Error.Message),
		writeString(enc, "stage", o.Error.Stage),
		enc.WriteToken(jsontext.EndObject),
	)
}

func (o Outcome) writePrints(enc *jsontext.Encoder) error {
	err := errors.Join(
		enc.WriteToken(jsontext.String("prints")),
		enc.WriteToken(jsontext.BeginObject),
		enc.WriteToken(jsontext.String("lines")),
		enc.WriteToken(jsontext.BeginArray),
	)
	for _, line := range o.Prints.Lines {
		err = errors.Join(err, enc.WriteToken(jsontext.String(line)))
	}
	return errors.Join(err,
		enc.WriteToken(jsontext.EndArray),
		enc.WriteToken(jsontext.String("truncated")),
		enc.WriteToken(jsontext.Bool(o.Prints.Truncated)),
		enc.WriteToken(jsontext.EndObject),
	)
}

func writeString(enc *jsontext.Encoder, key, value string) error {
	return errors.Join(enc.WriteToken(jsontext.String(key)), enc.WriteToken(jsontext.String(value)))
}
