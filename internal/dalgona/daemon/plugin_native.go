package daemon

import (
	"context"
	"encoding/json/jsontext"
	"strconv"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/rpcserver"
	corescript "github.com/gosuda/dalgona/internal/dal/script"
	"github.com/gosuda/dalgona/internal/dalgona/battery"
	"github.com/gosuda/dalgona/internal/dalgona/orchestrate"
)

const (
	methodPluginCommands = "dalgona/plugin/commands"
	methodPluginRun      = "dalgona/plugin/run"
)

type (
	pluginCommandsResult struct {
		Commands []orchestrate.Command
	}
	pluginRunParams struct {
		ThreadID string
		Name     string
		Args     string
	}
	pluginRunResult struct {
		Status string
		Prints []string
		Value  jsontext.Value
		Error  string
	}
)

func (r pluginCommandsResult) Encode(o *rpc.Writer) {
	o.Open()
	o.Key("commands")
	o.OpenArray()
	for _, cmd := range r.Commands {
		o.Open()
		o.Str("name", cmd.Name)
		o.Str("description", cmd.Description)
		o.Close()
	}
	o.CloseArray()
	o.Close()
}

func (r pluginRunResult) Encode(o *rpc.Writer) {
	o.Open()
	o.Str("status", r.Status)
	encodeStringSlice(o, "prints", r.Prints)
	if len(r.Value) > 0 && r.Value.IsValid() {
		o.Raw("value", r.Value)
	}
	o.OptStr("error", r.Error)
	o.Close()
}

func pluginExtensions(host *agent.Host, batteries *battery.Daemon) map[string]rpcserver.Extension {
	return map[string]rpcserver.Extension{
		methodPluginCommands: rpcserver.WithDeadline(rpcserver.MetadataDeadline, func(context.Context, jsontext.Value) (jsontext.Value, error) {
			return rpc.Marshal(pluginCommandsResult{Commands: orchestrate.PluginCommands(batteries.Scripts)})
		}),
		methodPluginRun: func(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
			return runPluginCommandRPC(ctx, host, batteries.Scripts, params)
		},
	}
}

func runPluginCommandRPC(ctx context.Context, host *agent.Host, scripts orchestrate.Config, params jsontext.Value) (jsontext.Value, error) {
	p, err := decodePluginRunParams(params)
	if err != nil {
		return nil, err
	}
	if !threadExists(host, p.ThreadID) {
		return nil, invalidNative("unknown thread " + strconv.Quote(p.ThreadID))
	}
	thread, err := host.Resume(ctx, p.ThreadID)
	if err != nil {
		return nil, err
	}
	outcome, err := orchestrate.RunPluginCommand(ctx, thread, scripts, orchestrate.CommandCall{
		Name: p.Name,
		Args: p.Args,
	})
	if err != nil {
		return nil, invalidNative(err.Error())
	}
	return rpc.Marshal(pluginOutcomeToRPC(outcome))
}

func decodePluginRunParams(params jsontext.Value) (pluginRunParams, error) {
	var p pluginRunParams
	err := decodeMembers(params, func(name string, d *jsontext.Decoder) error {
		var readErr error
		switch name {
		case "threadId":
			p.ThreadID, readErr = rpc.ReadString(d)
		case "name":
			p.Name, readErr = rpc.ReadString(d)
		case "args":
			p.Args, readErr = rpc.ReadString(d)
		default:
			readErr = d.SkipValue()
		}
		return readErr
	})
	if err != nil {
		return p, invalidNative(err.Error())
	}
	p.Name = strings.TrimSpace(p.Name)
	if p.ThreadID == "" {
		return p, invalidNative("threadId is required")
	}
	if p.Name == "" {
		return p, invalidNative("name is required")
	}
	return p, nil
}

func threadExists(host *agent.Host, threadID string) bool {
	for _, info := range host.AllThreads() {
		if info.ID == threadID {
			return true
		}
	}
	return false
}

func pluginOutcomeToRPC(outcome corescript.Outcome) pluginRunResult {
	return pluginRunResult{
		Status: string(outcome.Status),
		Prints: outcome.Prints.Lines,
		Value:  outcome.Value,
		Error:  outcome.Error.Message,
	}
}
