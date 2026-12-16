package rpcserver

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	"runtime"
	"slices"

	"github.com/gosuda/dalgona/internal/dal/rpc"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dal/textinput"
	model "github.com/gosuda/dalgona/llm"
)

func platform() (family, name string) {
	name = platformOSType(runtime.GOOS)
	if name == "windows" {
		return "windows", name
	}
	return "unix", name
}

func platformOSType(goos string) string {
	switch goos {
	case "darwin":
		return "macos"
	case "windows":
		return "windows"
	}
	return "linux"
}

func (s *server) initialize(context.Context, jsontext.Value) (jsontext.Value, error) {
	cfg := s.host.Config()
	family, name := platform()
	o := rpc.NewWriter()
	o.Open()
	o.Str("userAgent", string(cfg.Product)+"/"+config.Version())
	o.Str("codexHome", cfg.Home)
	o.Str("platformFamily", family)
	o.Str("platformOs", name)
	o.Close()
	return o.Bytes()
}

func (s *server) modelList(ctx context.Context, _ jsontext.Value) (jsontext.Value, error) {
	models, err := s.host.Models(ctx)
	if err != nil {
		return nil, internalError(err)
	}
	current := s.host.Config().Model
	response := rpc.ModelListResponse{Data: make([]rpc.Model, 0, len(models))}
	for _, m := range models {
		efforts := reasoningOptions(m.Efforts)
		response.Data = append(response.Data, rpc.Model{
			ID: m.ID, Model: m.ID, DisplayName: m.ID, IsDefault: m.ID == current,
			DefaultReasoningEffort: model.DefaultEffort(m.Efforts), SupportedReasoningEfforts: efforts,
			ContextWindow: m.Context, Provider: provider(m.ID), Presets: presetRoles(m.ID),
			InputModalities: inputModalities(m.Images),
		})
	}
	return rpc.Marshal(response)
}

func reasoningOptions(levels []string) []rpc.ReasoningEffortOption {
	options := make([]rpc.ReasoningEffortOption, 0, len(levels)+1)
	if slices.ContainsFunc(levels, model.AutoEffortLevel) {
		options = append(options, rpc.ReasoningEffortOption{ReasoningEffort: "auto", Description: "auto"})
	}
	for _, level := range levels {
		options = append(options, rpc.ReasoningEffortOption{ReasoningEffort: level, Description: level})
	}
	return options
}

func presetRoles(id string) []string {
	providerID, modelID, err := model.ParseModelID(id)
	if err != nil {
		return nil
	}
	preset, ok := model.PresetFor(providerID)
	if !ok {
		return nil
	}
	var roles []string
	for _, role := range []struct{ name, id string }{{"default", preset.Default}, {"smol", preset.Smol}, {"slow", preset.Slow}} {
		if role.id == modelID {
			roles = append(roles, role.name)
		}
	}
	return roles
}

func inputModalities(images bool) []string {
	if images {
		return []string{"text", "image"}
	}
	return []string{"text"}
}

func (s *server) configRead(context.Context, jsontext.Value) (jsontext.Value, error) {
	cfg := s.host.Config()
	caps := s.host.SandboxCapabilities()
	roots, skipped := inspectHostSandboxRoots(cfg)
	return rpc.Marshal(rpc.ConfigReadResponse{
		Config: rpc.ConfigValues{
			Model: cfg.Model, ModelProvider: provider(cfg.Model), ApprovalPolicy: policyName(string(cfg.Approval)),
			SandboxMode:          sandboxModeName(string(cfg.Sandbox.Mode)),
			SandboxNetwork:       string(cmp.Or(cfg.Sandbox.Network, config.SandboxNetworkAllow)),
			SandboxOnUnavailable: string(cmp.Or(cfg.Sandbox.OnUnavailable, config.SandboxUnavailableAdaptive)),
			SandboxWritableRoots: roots,
			SandboxSkippedRoots:  skipped,
			SandboxOuter:         caps.OuterSandbox,
			ModelReasoningEffort: effortName(cfg.Reasoning),
		},
		Origins: map[string]string{},
	})
}

func inspectHostSandboxRoots(cfg config.Config) ([]string, []rpc.SkippedRoot) {
	compiled, err := runner.CompilePolicy(runner.PolicyInput{
		Mode:       runnerSandboxMode(cfg.Sandbox.Mode),
		Network:    runnerNetworkMode(cfg.Sandbox.Network),
		Profile:    runner.ProfileWorkspace,
		Cwd:        cfg.Cwd,
		ExtraRoots: cfg.Sandbox.WritableRoots,
	})
	if err != nil {
		return slices.Clone(cfg.Sandbox.WritableRoots), nil
	}
	return compiled.WritableRoots, skippedRootsOf(compiled.SkippedRoots)
}

func settingKey(keyPath string, value any) (string, any, error) {
	switch keyPath {
	case "approval_policy", "sandbox_mode", "model_reasoning_effort":
		return mappedSettingKey(keyPath, value)
	case "model", "approval", "reasoning":
		return directSettingKey(keyPath, value)
	case "tool_mode", "edit_style", "shell_env", "verbosity", "theme", "icons":
		return choiceSettingKey(keyPath, value)
	case "usage_reserve_pct":
		return reservePctSettingKey(value)
	case "statusHide", "status_hide":
		return stringListSettingKey("status_hide", keyPath, value)
	case "editReview", "edit_review.enabled":
		return flagSettingKey("edit_review.enabled", keyPath, value)
	case "memory.enabled", "lsp.enabled", "notifications", "reduce_motion":
		return flagSettingKey(keyPath, keyPath, value)
	default:
		return sandboxSettingKey(keyPath, value)
	}
}

func reservePctSettingKey(value any) (string, any, error) {
	var pct int64
	switch typed := value.(type) {
	case int:
		pct = int64(typed)
	case int64:
		pct = typed
	default:
		return "", nil, invalidParams("usage_reserve_pct must be an integer")
	}
	if pct < 0 || pct > 100 {
		return "", nil, invalidParams("usage_reserve_pct must be between 0 and 100")
	}
	return "usage_reserve_pct", int(pct), nil
}

func sandboxSettingKey(keyPath string, value any) (string, any, error) {
	switch keyPath {
	case "sandbox.mode", "sandbox.network", "sandbox.on_unavailable":
		return sandboxChoiceSettingKey(keyPath, value)
	case "sandbox.writable_roots":
		return stringListSettingKey("sandbox.writable_roots", "sandbox.writable_roots", value)
	case "sandbox":
		return "", nil, invalidParams("top-level key \"sandbox\" was removed; use sandbox.mode")
	case "sandbox_writable_roots":
		return "", nil, invalidParams("top-level key \"sandbox_writable_roots\" was removed; use sandbox.writable_roots")
	}
	return "", nil, invalidParams("unsupported keyPath " + keyPath)
}

func sandboxChoiceSettingKey(keyPath string, value any) (string, any, error) {
	text, ok := value.(string)
	if !ok {
		return "", nil, invalidParams(keyPath + " must be a string")
	}
	switch keyPath {
	case "sandbox.mode":
		mode, err := sandboxMode(text)
		if err != nil || mode == "" {
			return "", nil, invalidParams("unsupported sandbox.mode " + text)
		}
		return "sandbox.mode", string(mode), nil
	case "sandbox.network":
		switch config.SandboxNetwork(text) {
		case config.SandboxNetworkAllow, config.SandboxNetworkDeny:
			return "sandbox.network", text, nil
		}
		return "", nil, invalidParams("unsupported sandbox.network " + text)
	case "sandbox.on_unavailable":
		switch config.SandboxUnavailablePolicy(text) {
		case config.SandboxUnavailableAdaptive, config.SandboxUnavailableAsk, config.SandboxUnavailablePromptEach, config.SandboxUnavailableAllow, config.SandboxUnavailableFail:
			return "sandbox.on_unavailable", text, nil
		}
		return "", nil, invalidParams("unsupported sandbox.on_unavailable " + text)
	}
	return "", nil, invalidParams("unsupported keyPath " + keyPath)
}

func choiceSettingKey(key string, value any) (string, any, error) {
	text, ok := value.(string)
	if !ok {
		return "", nil, invalidParams(key + " must be a string")
	}
	if !interactiveOption(key, text) {
		return "", nil, invalidParams("unsupported " + key + " " + text)
	}
	return key, text, nil
}

func interactiveOption(key, text string) bool {
	for _, spec := range config.InteractiveSettings {
		if spec.Key == key {
			return slices.ContainsFunc(spec.Options, func(option any) bool { return option == any(text) })
		}
	}
	return false
}

func flagSettingKey(key, wire string, value any) (string, any, error) {
	flag, ok := value.(bool)
	if !ok {
		return "", nil, invalidParams(wire + " must be a boolean")
	}
	return key, flag, nil
}

func mappedSettingKey(keyPath string, value any) (string, any, error) {
	text, ok := value.(string)
	if !ok {
		return "", nil, invalidParams(keyPath + " must be a string")
	}
	switch keyPath {
	case "approval_policy":
		mode, err := approvalMode(text)
		return "approval", string(mode), err
	case "sandbox_mode":
		mode, err := sandboxMode(text)
		return "sandbox.mode", string(mode), err
	}
	mode, err := effortMode(text)
	return "reasoning", string(mode), err
}

func directSettingKey(keyPath string, value any) (string, any, error) {
	text, ok := value.(string)
	if !ok {
		return "", nil, invalidParams(keyPath + " must be a string")
	}
	switch keyPath {
	case "approval":
		mode, err := approvalMode(text)
		return "approval", string(mode), err
	case "reasoning":
		mode, err := effortMode(text)
		return "reasoning", string(mode), err
	}
	if _, _, err := model.ParseModelID(text); err != nil {
		return "", nil, invalidParams(err.Error())
	}
	return "model", text, nil
}

func (s *server) configValueWrite(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	var keyPath string
	var value any
	err := decodeParams(params, func(name string, d *jsontext.Decoder) error {
		var err error
		switch name {
		case "keyPath":
			keyPath, err = rpc.ReadString(d)
		case "value":
			value, err = readPlain(d)
		default:
			err = d.SkipValue()
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	key, setting, err := settingKey(keyPath, value)
	if err != nil {
		return nil, err
	}
	edit := config.SettingEdit{Key: key, Value: setting}
	version, err := s.writeConfigEdits(ctx, "", []config.SettingEdit{edit})
	if err != nil {
		return nil, err
	}
	cfg := s.host.Config()
	return rpc.Marshal(rpc.ConfigWriteResponse{FilePath: cfg.SettingsPath(), Status: "ok", Version: version})
}

func (s *server) refuseUnsupportedEffort(ctx context.Context, modelID, effort string) error {
	if effort == "" || effort == string(config.ReasoningAuto) {
		return nil
	}
	models, err := s.host.Models(ctx)
	if err != nil {
		s.log.Warn("rpc: effort check skipped a failed model list", "model", modelID, "error", err)
		return nil
	}
	for _, item := range models {
		if item.ID != modelID {
			continue
		}
		if err := agent.ValidateReasoningEffort(effort, item.Efforts); err != nil {
			return invalidParams("unsupported reasoning effort: " + effort)
		}
		return nil
	}
	return nil
}

func (s *server) skillsList(_ context.Context, params jsontext.Value) (jsontext.Value, error) {
	var cwds []string
	err := decodeParams(params, func(name string, d *jsontext.Decoder) error {
		if name != "cwds" {
			return d.SkipValue()
		}
		return rpc.ReadArray(d, func() error {
			cwd, err := rpc.ReadString(d)
			cwds = append(cwds, cwd)
			return err
		})
	})
	if err != nil {
		return nil, err
	}
	if len(cwds) == 0 {
		cwds = []string{s.host.Config().Cwd}
	}
	response := rpc.SkillsListResponse{Data: []rpc.SkillsListEntry{}}
	for _, cwd := range cwds {
		skills, err := s.host.Skills(cwd)
		if err != nil {
			return nil, invalidRequest(err.Error())
		}
		if len(skills) == 0 {
			continue
		}
		entry := rpc.SkillsListEntry{Cwd: cwd, Skills: make([]rpc.SkillMetadata, 0, len(skills))}
		for _, skill := range skills {
			entry.Skills = append(entry.Skills, rpc.SkillMetadata{Name: skill.Name, Description: skill.Description, Path: skill.Path, Scope: "user", Enabled: true})
		}
		response.Data = append(response.Data, entry)
	}
	return rpc.Marshal(response)
}

func (s *server) keywordsList(context.Context, jsontext.Value) (jsontext.Value, error) {
	table := s.host.Keywords()
	list := make(keywordList, 0, len(table))
	for _, keyword := range table {
		if keyword.Enabled {
			list = append(list, rpc.Keyword{Word: keyword.Word, Hue: keyword.Hue})
		}
	}
	return rpc.Marshal(list)
}

func (s *server) keywordsMatch(_ context.Context, params jsontext.Value) (jsontext.Value, error) {
	var p rpc.KeywordsMatchParams
	if err := decodeParams(params, stringMembers(map[string]*string{"threadId": &p.ThreadID, "text": &p.Text, "kind": &p.Kind})); err != nil {
		return nil, err
	}
	if err := (textinput.Field{Name: "text", MaxBytes: maxKeywordText}).Check(p.Text); err != nil {
		return nil, invalidParams(err.Error())
	}
	kind := agent.InputKind(cmp.Or(p.Kind, string(agent.InputPrompt)))
	if kind != agent.InputPrompt && kind != agent.InputSteer {
		return nil, invalidParams("unsupported kind " + string(kind))
	}
	matches := s.host.KeywordMatches(p.ThreadID, p.Text, kind)
	response := rpc.KeywordsMatchResponse{Matches: make([]rpc.KeywordMatch, 0, len(matches))}
	for _, match := range matches {
		response.Matches = append(response.Matches, keywordMatchOf(match))
	}
	return rpc.Marshal(response)
}

func keywordMatchOf(match agent.KeywordMatch) rpc.KeywordMatch {
	return rpc.KeywordMatch{Word: match.Word, ByteRange: rpc.ByteRange{Start: match.Start, End: match.End}, Hue: match.Hue, Effort: match.Effort, Summary: match.Summary}
}

func stringListSettingKey(key, wire string, value any) (string, any, error) {
	items, ok := value.([]any)
	if !ok {
		return key, value, nil
	}
	ids := make([]string, 0, len(items))
	for _, item := range items {
		text, isText := item.(string)
		if !isText {
			return "", nil, invalidParams(wire + " must be a list of strings")
		}
		ids = append(ids, text)
	}
	return key, ids, nil
}
