package agent

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/tool"
	model "github.com/gosuda/dalgona/llm"
)

const taskName = "task"

type TaskRequest struct {
	Prompt         string
	Cwd            string
	Runner         string
	Model          string
	Effort         string
	EditStyle      string
	ReadOnly       bool
	Advisor        bool
	OnChildCreated func(childID string)
}

type taskTool struct{ t *Thread }

func (taskTool) Spec() tool.Spec {
	return tool.Spec{
		Name: taskName,
		Description: "Start a subagent in a child thread to work on `prompt`. " +
			"Optional `runner` names a configured runner, `model` names a role (default, slow, smol, advisor) or a listed provider/model with an optional :effort suffix, and `edit_style` overrides the patch edit style. " +
			"Both the optional effort and the model suffix accept auto, low, medium, high, or xhigh. The suffix takes precedence. " +
			"Calls in one message run together. The result is JSON text: {\"data\": <value>} when the subagent succeeded, or {\"error\": \"<text>\"} when it failed.",
		Schema: jsontext.Value(`{"type":"object","properties":{"prompt":{"type":"string"},"runner":{"type":"string"},"model":{"type":"string"},"effort":{"type":"string","enum":["auto","low","medium","high","xhigh"]},"edit_style":{"type":"string"},"advisor":{"type":"boolean"}},"required":["prompt"],"additionalProperties":false}`),
	}
}

func (taskTool) Class() tool.Class { return tool.ClassAgent }

func (tt taskTool) Run(ctx context.Context, call tool.Call, _ tool.Env) (tool.Result, error) {
	req, err := parseTask(call.Args)
	if err != nil {
		return tool.Result{}, err
	}
	if value := req.disallowedEffort(); value != "" {
		v, viewErr := tt.t.view(ctx)
		if viewErr != nil {
			return tool.Result{}, viewErr
		}
		if _, admitted := childOf(v.state, unescapedCall(call.ID)); !admitted {
			const reason = "requests disallowed effort, choose auto, low, medium, high, or xhigh"
			return tool.Result{}, &TaskModelError{Value: value, Reason: reason, Product: tt.t.host.Config().Product}
		}
	}
	return tt.t.spawnChild(ctx, call.ID, req)
}

func (req TaskRequest) disallowedEffort() string {
	if req.Effort == string(config.ReasoningMax) {
		return req.Effort
	}
	if _, suffix, ok := strings.CutLast(strings.TrimSpace(req.Model), ":"); ok && strings.EqualFold(suffix, string(config.ReasoningMax)) {
		return req.Model
	}
	return ""
}

func parseTask(raw jsontext.Value) (TaskRequest, error) {
	var req TaskRequest
	decoder := jsontext.NewDecoder(bytes.NewReader(raw))
	err := model.ReadObjectFields(decoder, func(name string) error {
		return req.readTaskField(decoder, name)
	})
	if err != nil {
		return TaskRequest{}, err
	}
	if err := validateTaskRequest(req); err != nil {
		return TaskRequest{}, err
	}
	return req, nil
}

func (req *TaskRequest) readTaskField(decoder *jsontext.Decoder, name string) error {
	var err error
	switch name {
	case "prompt":
		req.Prompt, err = model.ReadString(decoder)
	case "runner":
		req.Runner, err = model.ReadString(decoder)
	case "model":
		req.Model, err = model.ReadString(decoder)
	case "effort":
		req.Effort, err = model.ReadString(decoder)
	case "edit_style":
		req.EditStyle, err = model.ReadString(decoder)
	case "advisor":
		req.Advisor, err = model.ReadBool(decoder)
	default:
		err = decoder.SkipValue()
	}
	return err
}

func validateTaskRequest(req TaskRequest) error {
	if req.Prompt == "" {
		return errors.New("task needs a prompt")
	}
	if req.Effort != "" && req.Effort != autoEffort && effortRank(req.Effort) < 1 {
		return fmt.Errorf("agent: unknown task effort %q", req.Effort)
	}
	return validateTaskEditStyle(req.EditStyle)
}

func validateTaskEditStyle(style string) error {
	if style != "" && !config.ValidEditStyle(style) {
		return fmt.Errorf("agent: unknown edit style %q", style)
	}
	return nil
}

func taskDataText(data jsontext.Value) string { return `{"data":` + string(data) + `}` }

func taskErrorText(message string) string {
	quoted, _ := jsontext.AppendQuote(nil, strings.ToValidUTF8(message, "\uFFFD"))
	return `{"error":` + string(quoted) + `}`
}

var errYieldShape = errors.New("yield needs exactly one of data or error")

type yieldArgs struct {
	Data    jsontext.Value
	Error   string
	IsError bool
}

type yieldTool struct{}

func (yieldTool) Spec() tool.Spec {
	return tool.Spec{
		Name: tool.YieldName,
		Description: "Return your final result to the parent agent and end your turn. " +
			"Pass exactly one field: `data` (any JSON value) on success, or `error` (a string) on failure. " +
			"The parent receives {\"data\": <value>} or {\"error\": \"<text>\"}.",
		Schema: jsontext.Value(`{"type":"object","properties":{"data":{},"error":{"type":"string"}},"additionalProperties":false}`),
		Serial: true,
	}
}

func (yieldTool) Class() tool.Class { return tool.ClassRead }

func (yieldTool) Run(_ context.Context, call tool.Call, _ tool.Env) (tool.Result, error) {
	if _, err := parseYield(call.Args); err != nil {
		return tool.Result{}, err
	}
	return tool.Result{Output: []byte("yielded"), OK: true}, nil
}

func parseYield(raw jsontext.Value) (yieldArgs, error) {
	var out yieldArgs
	var hasData, hasError bool
	decoder := jsontext.NewDecoder(bytes.NewReader(raw))
	err := model.ReadObjectFields(decoder, func(name string) error {
		var err error
		switch name {
		case "data":
			hasData = true
			out.Data, err = model.ReadValue(decoder)
		case "error":
			hasError = true
			out.Error, err = model.ReadString(decoder)
		default:
			err = decoder.SkipValue()
		}
		return err
	})
	if err != nil || hasData == hasError {
		return yieldArgs{}, errYieldShape
	}
	out.IsError = hasError
	return out, nil
}
