package event

import (
	"encoding/json/jsontext"
	"fmt"
	"maps"
	"slices"
	"time"
)

func eventMembers(e Event) ([]member, error) {
	if m, handled, err := eventMembersCore(e); handled || err != nil {
		return m, err
	}
	return eventMembersRest(e)
}

func eventMembersCore(e Event) ([]member, bool, error) {
	switch e.Type() {
	case TypeSessionCreated, TypeRunnerBound, TypeTurnStarted, TypeTurnEffort, TypeTurnCompleted, TypeTurnRecovery, TypeTurnJudged, TypeUserMessage:
		m, err := sessionMembers(e)
		return m, true, err
	case TypeAssistantMessage, TypeToolStarted, TypeToolProcessBound, TypeToolCompleted, TypeToolJudged, TypeModelRetry, TypeApprovalRequested, TypeApprovalResolved:
		m, err := toolMembers(e)
		return m, true, err
	case TypeCompaction, TypeContextPruned, TypeChildSpawned, TypeBranch:
		m, err := stateMembers(e)
		return m, true, err
	case TypeScriptStarted, TypeScriptEffect, TypeScriptCompleted:
		m, err := scriptMembers(e)
		return m, true, err
	}
	return nil, false, nil
}

func eventMembersRest(e Event) ([]member, error) {
	switch e.Type() {
	case TypeAdvisorNote, TypeThreadNamed, TypeThreadArchived, TypeSandboxChosen, TypeSandboxRootGranted:
		return metadataMembers(e)
	case TypeHashlineInvocationStarted, TypeHashlineInvocationSettled:
		return invocationMembers(e)
	case TypePromptBase, TypeMemoryUpdated, TypePromptBound:
		return promptMembers(e)
	case TypeMailOutgoing, TypeMailReceived, TypeMailConsumed, TypeMailSettled, TypeMailRunSet, TypeMailAutoStarted, TypeMailHumanReset, TypeMailHopAdvanced, TypeMailHeld:
		return mailMembers(e)
	case TypeGuardAction, TypeThreadPresetSet, TypeThreadRoleSet:
		return guardPresetMembers(e)
	default:
		return nil, fmt.Errorf("event: unknown event type %q", e.Type())
	}
}

func sessionMembers(e Event) ([]member, error) {
	switch value := e.(type) {
	case SessionCreated:
		return sessionCreatedMembers(value), nil
	case RunnerBound:
		return []member{
			field("runner", stringValue(value.Runner)), field("service", stringValue(value.Service)),
			field("box_id", stringValue(value.BoxID)), field("baseline", stringValue(value.Baseline)),
		}, nil
	default:
		return turnEventMembers(e)
	}
}

func effortMembers(value TurnEffort) []member {
	fields := []member{field("turn_id", stringValue(value.TurnID)), field("effort", stringValue(value.Effort))}
	if value.Auto {
		fields = append(fields, field("auto", boolValue(true)))
	}
	if value.CacheWarning {
		fields = append(fields, field("cache_warning", boolValue(true)))
	}
	return optionalString(fields, "model", value.Model)
}

func turnEventMembers(e Event) ([]member, error) {
	switch value := e.(type) {
	case TurnStarted:
		fields := []member{field("turn_id", stringValue(value.TurnID))}
		fields = timeField(fields, "started_at", value.StartedAt)
		return optionalUint8Field(fields, "mail_hop", value.MailHop), nil
	case TurnEffort:
		return effortMembers(value), nil
	case TurnCompleted:
		fields := []member{field("turn_id", stringValue(value.TurnID)), field("status", stringValue(value.Status))}
		fields = timeField(optionalString(fields, "error", value.Error), "completed_at", value.CompletedAt)
		return optionalString(fields, "operation_id", value.Operation), nil
	case TurnRecovery:
		return []member{field("turn_id", stringValue(value.TurnID)), field("attempt", intValue(value.Attempt))}, nil
	case TurnJudged:
		return turnJudgedMembers(value), nil
	case UserMessage:
		return userMessageMembers(value), nil
	default:
		return nil, fmt.Errorf("event: %T does not match type %s", e, e.Type())
	}
}

func sessionCreatedMembers(e SessionCreated) []member {
	fields := []member{
		field("id", stringValue(e.ID)), field("cwd", stringValue(e.Cwd)),
		field("model", stringValue(e.Model)), field("approval", stringValue(e.Approval)),
		field("sandbox", stringValue(e.Sandbox)), field("runner", stringValue(e.Runner)),
	}
	fields = optionalString(fields, "parent", e.Parent)
	fields = optionalString(fields, "fork_of", e.ForkOf)
	fields = optionalString(fields, "effort", e.Effort)
	fields = optionalString(fields, "advisor", e.Advisor)
	fields = optionalString(fields, "operation_id", e.Operation)
	fields = optionalString(fields, "profile", e.Profile)
	if e.ReadOnly {
		fields = append(fields, field("read_only", boolValue(true)))
	}
	if e.UntrustedWorkspace {
		fields = append(fields, field("untrusted_workspace", boolValue(true)))
	}
	if e.DisableThreadSearch {
		fields = append(fields, field("disable_thread_search", boolValue(true)))
	}
	if !e.CreatedAt.IsZero() {
		fields = append(fields, field("created_at", stringValue(e.CreatedAt.UTC().Format(time.RFC3339Nano))))
	}
	if e.InstructionsBlob != nil {
		fields = append(fields, field("instructions_blob", blobValue(e.InstructionsBlob)))
	}
	return fields
}

func advisorNoteMembers(e Event) ([]member, error) {
	value, ok := e.(AdvisorNote)
	if !ok {
		return nil, fmt.Errorf("event: %T does not match type %s", e, e.Type())
	}
	return []member{
		field("advisor", stringValue(value.Advisor)), field("severity", stringValue(value.Severity)),
		field("note", stringValue(value.Note)), field("review_seq", uint64Value(value.ReviewSeq)),
		field("delivery", stringValue(value.Delivery)),
	}, nil
}

func metadataMembers(e Event) ([]member, error) {
	switch value := e.(type) {
	case AdvisorNote:
		return advisorNoteMembers(value)
	case ThreadNamed:
		return optionalString([]member{field("name", stringValue(value.Name))}, "operation_id", value.Operation), nil
	case ThreadArchived:
		return optionalString([]member{field("archived", boolValue(value.Archived))}, "operation_id", value.Operation), nil
	case SandboxChosen:
		return []member{field("request_id", stringValue(value.RequestID)), field("choice", stringValue(value.Choice)), field("cause", stringValue(value.Cause))}, nil
	case SandboxRootGranted:
		return optionalString([]member{field("request_id", stringValue(value.RequestID)), field("root", stringValue(value.Root))}, "reason", value.Reason), nil
	default:
		return nil, fmt.Errorf("event: %T does not match type %s", e, e.Type())
	}
}

func invocationMembers(e Event) ([]member, error) {
	switch value := e.(type) {
	case HashlineInvocationStarted:
		return []member{
			field("call_id", stringValue(value.CallID)), field("turn_id", stringValue(value.TurnID)),
			field("identity", stringValue(value.Identity)), field("fingerprint", stringValue(value.Fingerprint)),
			field("style", stringValue(value.Style)), field("contract_version", intValue(value.ContractVersion)),
			field("paths", arrayValue(value.Paths, stringValue)),
		}, nil
	case HashlineInvocationSettled:
		return invocationSettledMembers(value), nil
	default:
		return nil, fmt.Errorf("event: %T does not match type %s", e, e.Type())
	}
}

func invocationSettledMembers(e HashlineInvocationSettled) []member {
	fields := []member{
		field("identity", stringValue(e.Identity)), field("ok", boolValue(e.OK)),
		field("output", stringValue(e.Output)),
	}
	if e.Spill != nil {
		fields = append(fields, field("spill", spillValue(*e.Spill)))
	}
	return optionalRaw(fields, "meta", e.Meta)
}

func userMessageMembers(e UserMessage) []member {
	fields := []member{
		field("item_id", stringValue(e.ItemID)), field("turn_id", stringValue(e.TurnID)),
		field("text", stringValue(e.Text)), field("kind", stringValue(e.Kind)),
	}
	fields = optionalBlobField(fields, "text_blob", e.TextBlob)
	if len(e.Notices) > 0 {
		fields = append(fields, field("notices", arrayValue(e.Notices, noticeValue)))
	}
	if len(e.Mentions) > 0 {
		fields = append(fields, field("mentions", arrayValue(e.Mentions, mentionValue)))
	}
	if len(e.Images) > 0 {
		fields = append(fields, field("images", arrayValue(e.Images, imageValue)))
	}
	if e.Verbatim {
		fields = append(fields, field("verbatim", boolValue(true)))
	}
	fields = optionalString(fields, "model", e.Model)
	fields = optionalString(fields, "approval", e.Approval)
	fields = optionalString(fields, "sandbox", e.Sandbox)
	fields = optionalString(fields, "effort", e.Effort)
	return optionalString(fields, "operation_id", e.Operation)
}

func noticeValue(e Notice) jsontext.Value {
	fields := []member{field("word", stringValue(e.Word)), field("text", stringValue(e.Text))}
	return objectValue(optionalBlobField(fields, "text_blob", e.TextBlob)...)
}

func mentionValue(e Mention) jsontext.Value {
	if e.Model != "" {
		return objectValue(field("model", stringValue(e.Model)))
	}
	fields := []member{field("path", stringValue(e.Path)), field("text", stringValue(e.Text))}
	return objectValue(optionalBlobField(fields, "text_blob", e.TextBlob)...)
}

func imageValue(e Image) jsontext.Value {
	fields := []member{field("mime", stringValue(e.Mime))}
	fields = optionalString(fields, "path", e.Path)
	fields = optionalString(fields, "name", e.Name)
	fields = optionalString(fields, "alt_text", e.AltText)
	return objectValue(optionalBlobField(fields, "image", &e.Blob)...)
}

func turnJudgedMembers(e TurnJudged) []member {
	fields := attributionFields([]member{field("turn_id", stringValue(e.TurnID)), field("by", stringValue(e.By))}, e.Fallback, e.Judges)
	fields = append(fields, field("verdict", stringValue(e.Verdict)), field("paths", arrayValue(e.Paths, stringValue)))
	fields = judgedFields(fields, e.Scores, e.Flags, e.Spoken, e.Feedback)
	if len(e.Skipped) > 0 {
		fields = append(fields, field("skipped", arrayValue(e.Skipped, stringValue)))
	}
	if e.Truncated {
		fields = append(fields, field("truncated", boolValue(true)))
	}
	fields = optionalString(fields, "error", e.Error)
	return append(fields, field("elapsed_ms", int64Value(e.ElapsedMS)))
}

func toolJudgedMembers(e ToolJudged) []member {
	fields := []member{
		field("call_id", stringValue(e.CallID)), field("turn_id", stringValue(e.TurnID)),
		field("by", stringValue(e.By)),
	}
	fields = attributionFields(fields, e.Fallback, e.Judges)
	fields = append(fields, field("verdict", stringValue(e.Verdict)), field("paths", arrayValue(e.Paths, stringValue)))
	fields = judgedFields(fields, e.Scores, e.Flags, e.Spoken, e.Feedback)
	if e.Truncated {
		fields = append(fields, field("truncated", boolValue(true)))
	}
	if e.Parts > 1 {
		fields = append(fields, field("parts", intValue(e.Parts)))
	}
	if e.FailedParts > 0 {
		fields = append(fields, field("failed_parts", intValue(e.FailedParts)))
	}
	fields = optionalString(fields, "error", e.Error)
	return append(fields, field("elapsed_ms", int64Value(e.ElapsedMS)))
}

func attributionFields(fields []member, fallback string, judges []JudgeAttribution) []member {
	fields = optionalString(fields, "fallback", fallback)
	if len(judges) > 0 {
		fields = append(fields, field("judges", arrayValue(judges, judgeValue)))
	}
	return fields
}

func judgeValue(e JudgeAttribution) jsontext.Value {
	fields := []member{field("part", intValue(e.Part)), field("by", stringValue(e.By))}
	return objectValue(optionalString(fields, "fallback", e.Fallback)...)
}

func judgedFields(fields []member, scores map[string]float64, flags, spoken []string, feedback bool) []member {
	if len(scores) > 0 {
		fields = append(fields, field("scores", scoresValue(scores)))
	}
	if len(flags) > 0 {
		fields = append(fields, field("flags", arrayValue(flags, stringValue)))
	}
	if len(spoken) > 0 {
		fields = append(fields, field("spoken", arrayValue(spoken, stringValue)))
	}
	if feedback {
		fields = append(fields, field("feedback", boolValue(true)))
	}
	return fields
}

func toolMembers(e Event) ([]member, error) {
	switch value := e.(type) {
	case AssistantMessage:
		return assistantMessageMembers(value), nil
	case ToolStarted:
		return toolStartedMembers(value), nil
	case ToolProcessBound:
		return []member{
			field("call_id", stringValue(value.CallID)),
			field("process_id", stringValue(value.ProcessID)),
		}, nil
	case ToolCompleted:
		return toolCompletedMembers(value), nil
	case ToolJudged:
		return toolJudgedMembers(value), nil
	case ModelRetry:
		return modelRetryMembers(value), nil
	case ApprovalRequested, ApprovalResolved:
		return approvalMembers(e)
	default:
		return nil, fmt.Errorf("event: %T does not match type %s", e, e.Type())
	}
}

func approvalMembers(e Event) ([]member, error) {
	switch value := e.(type) {
	case ApprovalRequested:
		fields := []member{
			field("request_id", stringValue(value.RequestID)), field("call_id", stringValue(value.CallID)),
			field("summary", stringValue(value.Summary)),
		}
		return optionalString(optionalString(fields, "class", value.Class), "grant_prefix", value.GrantPrefix), nil
	case ApprovalResolved:
		return approvalResolvedMembers(value), nil
	default:
		return nil, fmt.Errorf("event: %T does not match type %s", e, e.Type())
	}
}

func assistantMessageMembers(e AssistantMessage) []member {
	fields := []member{
		field("item_id", stringValue(e.ItemID)), field("turn_id", stringValue(e.TurnID)),
		field("text", stringValue(e.Text)), field("reasoning", stringValue(e.Reasoning)),
		field("tool_calls", arrayValue(e.ToolCalls, toolCallValue)), field("usage", usageValue(e.Usage)),
		field("stop_reason", stringValue(e.StopReason)),
	}
	fields = optionalString(fields, "model", e.Model)
	fields = optionalBlobField(fields, "text_blob", e.TextBlob)
	fields = optionalBlobField(fields, "reasoning_blob", e.ReasoningBlob)
	if e.ContextSeq != 0 {
		fields = append(fields, field("context_seq", uint64Value(e.ContextSeq)))
	}
	if e.ContextWindow != 0 {
		fields = append(fields, field("context_window", intValue(e.ContextWindow)))
	}
	return fields
}

func toolCallValue(e ToolCall) jsontext.Value {
	fields := []member{
		field("id", stringValue(e.ID)), field("name", stringValue(e.Name)),
		field("freeform", boolValue(e.Freeform)), field("resolved", boolValue(e.Resolved)),
	}
	fields = optionalRaw(fields, "args", e.Args)
	fields = optionalBlobField(fields, "args_blob", e.ArgsBlob)
	fields = optionalString(fields, "signature", e.Signature)
	if len(e.RedactedThinking) > 0 {
		fields = append(fields, field("redacted_thinking", arrayValue(e.RedactedThinking, stringValue)))
	}
	return objectValue(fields...)
}

func usageValue(e Usage) jsontext.Value {
	return objectValue(
		field("input", intValue(e.Input)), field("output", intValue(e.Output)),
		field("cache_read", intValue(e.CacheRead)), field("cache_write", intValue(e.CacheWrite)),
	)
}

func toolStartedMembers(e ToolStarted) []member {
	fields := []member{
		field("call_id", stringValue(e.CallID)), field("turn_id", stringValue(e.TurnID)),
		field("tool", stringValue(e.Tool)), field("class", stringValue(e.Class)),
		field("repairs", intValue(e.Repairs)),
	}
	fields = optionalRaw(fields, "args", e.Args)
	fields = optionalBlobField(fields, "args_blob", e.ArgsBlob)
	if len(e.Files) > 0 {
		fields = append(fields, field("files", arrayValue(e.Files, fileChangeValue)))
	}
	fields = optionalString(fields, "command", e.Command)
	fields = optionalString(fields, "cwd", e.Cwd)
	return timeField(fields, "started_at", e.StartedAt)
}

func fileChangeValue(e FileChange) jsontext.Value {
	fields := []member{
		field("path", stringValue(e.Path)), field("pre_sha", stringValue(e.PreSHA)),
		field("post_sha", stringValue(e.PostSHA)),
	}
	if e.PreBlob != nil {
		fields = append(fields, field("pre_blob", blobValue(e.PreBlob)))
	}
	if e.PostBlob != nil {
		fields = append(fields, field("post_blob", blobValue(e.PostBlob)))
	}
	return objectValue(fields...)
}

func toolCompletedMembers(e ToolCompleted) []member {
	fields := []member{
		field("call_id", stringValue(e.CallID)), field("ok", boolValue(e.OK)),
		field("output", stringValue(e.Output)), field("recovered", stringValue(e.Recovered)),
	}
	fields = optionalString(fields, "failure", e.Failure)
	if e.Spill != nil {
		fields = append(fields, field("spill", spillValue(*e.Spill)))
	}
	if e.ExitCode != nil {
		fields = append(fields, field("exit_code", intValue(*e.ExitCode)))
	}
	return timeField(optionalRaw(fields, "meta", e.Meta), "completed_at", e.CompletedAt)
}

func timeField(fields []member, name string, at time.Time) []member {
	if at.IsZero() {
		return fields
	}
	return append(fields, field(name, stringValue(at.UTC().Format(time.RFC3339Nano))))
}

func spillValue(e Spill) jsontext.Value {
	return objectValue(
		field("path", stringValue(e.Path)), field("bytes", int64Value(e.Bytes)),
		field("sha256", stringValue(e.SHA256)),
	)
}

func modelRetryMembers(e ModelRetry) []member {
	return []member{
		field("turn_id", stringValue(e.TurnID)), field("attempt", intValue(e.Attempt)),
		field("verdict", stringValue(e.Verdict)), field("status", intValue(e.Status)),
		field("delay_ms", int64Value(e.DelayMS)),
	}
}

func approvalResolvedMembers(e ApprovalResolved) []member {
	fields := []member{
		field("request_id", stringValue(e.RequestID)), field("decision", stringValue(e.Decision)),
		field("by", stringValue(e.By)), field("reason", stringValue(e.Reason)),
	}
	if len(e.Scores) > 0 {
		fields = append(fields, field("scores", scoresValue(e.Scores)))
	}
	return fields
}

func scoresValue(scores map[string]float64) jsontext.Value {
	keys := slices.Sorted(maps.Keys(scores))
	fields := make([]member, 0, len(keys))
	for _, key := range keys {
		fields = append(fields, field(key, floatValue(scores[key])))
	}
	return objectValue(fields...)
}

func stateMembers(e Event) ([]member, error) {
	switch value := e.(type) {
	case Compaction:
		return compactionMembers(value), nil
	case ContextPruned:
		return []member{
			field("turn_id", stringValue(value.TurnID)),
			field("call_ids", arrayValue(value.CallIDs, stringValue)),
		}, nil
	case ChildSpawned:
		return childSpawnedMembers(value), nil
	case Branch:
		return optionalString([]member{field("parent_seq", uint64Value(value.ParentSeq))}, "operation_id", value.Operation), nil
	default:
		return nil, fmt.Errorf("event: %T does not match type %s", e, e.Type())
	}
}

func childSpawnedMembers(e ChildSpawned) []member {
	fields := []member{
		field("call_id", stringValue(e.CallID)), field("child_id", stringValue(e.ChildID)),
		field("runner", stringValue(e.Runner)),
	}
	if len(e.Tools) > 0 {
		fields = append(fields, field("tools", arrayValue(e.Tools, stringValue)))
	}
	return optionalUint8Field(fields, "mail_hop", e.MailHop)
}

func compactionMembers(e Compaction) []member {
	return optionalString([]member{
		field("first_kept_seq", uint64Value(e.FirstKeptSeq)), field("summary", stringValue(e.Summary)),
		field("method", stringValue(e.Method)), field("tokens_before", intValue(e.TokensBefore)),
		field("tokens_after", intValue(e.TokensAfter)),
	}, "operation_id", e.Operation)
}

func scriptMembers(e Event) ([]member, error) {
	switch value := e.(type) {
	case ScriptStarted:
		fields := []member{
			field("run_id", stringValue(value.RunID)), field("source_blob", blobValue(&value.SourceBlob)),
			field("entry", stringValue(value.Entry)), field("seed", uint64Value(value.Seed)),
		}
		fields = optionalRaw(fields, "args", value.Args)
		return optionalBlobField(fields, "args_blob", value.ArgsBlob), nil
	case ScriptEffect:
		fields := []member{
			field("run_id", stringValue(value.RunID)), field("n", uint64Value(value.N)),
			field("op", stringValue(value.Op)), field("args_sha", stringValue(value.ArgsSHA)),
		}
		fields = optionalRaw(fields, "result", value.Result)
		fields = optionalBlobField(fields, "result_blob", value.ResultBlob)
		fields = optionalString(fields, "error", value.Error)
		if value.Denied {
			fields = append(fields, field("denied", boolValue(true)))
		}
		return fields, nil
	case ScriptCompleted:
		fields := []member{field("run_id", stringValue(value.RunID)), field("ok", boolValue(value.OK))}
		fields = optionalRaw(fields, "value", value.Value)
		fields = optionalBlobField(fields, "value_blob", value.ValueBlob)
		fields = optionalString(fields, "error", value.Error)
		fields = optionalString(fields, "status", value.Status)
		fields = optionalString(fields, "code", value.Code)
		fields = optionalString(fields, "stage", value.Stage)
		return fields, nil
	default:
		return nil, fmt.Errorf("event: %T does not match type %s", e, e.Type())
	}
}

func optionalBlobField(fields []member, name string, blob *BlobRef) []member {
	if blob == nil {
		return fields
	}
	return append(fields, field(name, blobValue(blob)))
}
