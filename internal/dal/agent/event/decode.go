package event

import (
	"encoding/json/jsontext"
	"fmt"
)

func decodeSessionEvent(kind string, r *objectReader) (Event, error) {
	switch kind {
	case TypeSessionCreated:
		return SessionCreated{
			ID: r.str("id"), Parent: r.str("parent"), ForkOf: r.str("fork_of"), Cwd: r.str("cwd"),
			Model: r.str("model"), Approval: r.str("approval"), Sandbox: r.str("sandbox"), Effort: r.str("effort"),
			Runner: r.str("runner"), InstructionsBlob: r.blob("instructions_blob"), Advisor: r.str("advisor"),
			CreatedAt: r.timestamp("created_at"), Operation: r.str("operation_id"),
			ReadOnly: r.boolean("read_only"), UntrustedWorkspace: r.boolean("untrusted_workspace"),
			DisableThreadSearch: r.boolean("disable_thread_search"), Profile: r.str("profile"),
		}, nil
	case TypeRunnerBound:
		return RunnerBound{
			Runner: r.str("runner"), Service: r.str("service"), BoxID: r.str("box_id"), Baseline: r.str("baseline"),
		}, nil
	default:
		return decodeTurnEvent(kind, r)
	}
}

func decodeTurnEvent(kind string, r *objectReader) (Event, error) {
	switch kind {
	case TypeTurnStarted:
		return TurnStarted{TurnID: r.str("turn_id"), StartedAt: r.timestamp("started_at"), MailHop: r.u8("mail_hop")}, nil
	case TypeTurnEffort:
		return TurnEffort{TurnID: r.str("turn_id"), Effort: r.str("effort"), Model: r.str("model"), Auto: r.boolean("auto"), CacheWarning: r.boolean("cache_warning")}, nil
	case TypeTurnCompleted:
		return TurnCompleted{
			TurnID: r.str("turn_id"), Status: r.str("status"), Error: r.str("error"), CompletedAt: r.timestamp("completed_at"),
			Operation: r.str("operation_id"),
		}, nil
	case TypeTurnRecovery:
		return TurnRecovery{TurnID: r.str("turn_id"), Attempt: r.number("attempt")}, nil
	case TypeTurnJudged:
		return decodeTurnJudged(r), nil
	case TypeUserMessage:
		return decodeUserMessage(r), nil
	default:
		return nil, fmt.Errorf("unsupported session event %q", kind)
	}
}

func decodeUserMessage(r *objectReader) UserMessage {
	var notices []Notice
	var mentions []Mention
	var images []Image
	r.array("notices", func(raw jsontext.Value) error {
		value, err := decodeNotice(raw)
		notices = append(notices, value)
		return err
	})
	r.array("mentions", func(raw jsontext.Value) error {
		value, err := decodeMention(raw)
		mentions = append(mentions, value)
		return err
	})
	r.array("images", func(raw jsontext.Value) error {
		value, err := decodeImage(raw)
		images = append(images, value)
		return err
	})
	text, textBlob := r.textPayload("text")
	return UserMessage{
		ItemID: r.str("item_id"), TurnID: r.str("turn_id"), Text: text, TextBlob: textBlob, Kind: r.str("kind"),
		Notices: notices, Mentions: mentions, Images: images, Effort: r.str("effort"), Verbatim: r.boolean("verbatim"),
		Model: r.str("model"), Approval: r.str("approval"), Sandbox: r.str("sandbox"), Operation: r.str("operation_id"),
	}
}

func decodeNotice(raw jsontext.Value) (Notice, error) {
	fields, err := decodeObject(raw)
	if err != nil {
		return Notice{}, err
	}
	r := objectReader{fields: fields}
	word, text, textBlob := r.textItem("word")
	return Notice{Word: word, Text: text, TextBlob: textBlob}, r.err
}

func decodeMention(raw jsontext.Value) (Mention, error) {
	fields, err := decodeObject(raw)
	if err != nil {
		return Mention{}, err
	}
	r := objectReader{fields: fields}
	path, text, textBlob := r.textItem("path")
	return Mention{Path: path, Text: text, TextBlob: textBlob, Model: r.str("model")}, r.err
}

func decodeImage(raw jsontext.Value) (Image, error) {
	fields, err := decodeObject(raw)
	if err != nil {
		return Image{}, err
	}
	r := objectReader{fields: fields}
	value := Image{Mime: r.str("mime"), Path: r.str("path"), Name: r.str("name"), AltText: r.str("alt_text")}
	if blob := r.blob("image"); blob != nil {
		value.Blob = *blob
	}
	return value, r.err
}

func decodeTurnJudged(r *objectReader) TurnJudged {
	return TurnJudged{
		TurnID: r.str("turn_id"), By: r.str("by"), Fallback: r.str("fallback"), Judges: r.judges("judges"),
		Verdict: r.str("verdict"), Paths: r.stringList("paths"),
		Scores: r.scores("scores"), Flags: r.stringList("flags"), Spoken: r.stringList("spoken"),
		Skipped: r.stringList("skipped"), Feedback: r.boolean("feedback"), Truncated: r.boolean("truncated"),
		Error: r.str("error"), ElapsedMS: r.int64("elapsed_ms"),
	}
}

func decodeToolJudged(r *objectReader) ToolJudged {
	return ToolJudged{
		CallID: r.str("call_id"), TurnID: r.str("turn_id"), By: r.str("by"), Fallback: r.str("fallback"),
		Judges: r.judges("judges"), Verdict: r.str("verdict"),
		Paths: r.stringList("paths"), Scores: r.scores("scores"), Flags: r.stringList("flags"),
		Spoken: r.stringList("spoken"), Feedback: r.boolean("feedback"), Truncated: r.boolean("truncated"),
		Parts: r.count("parts", 2, 1), FailedParts: r.count("failed_parts", 1, 0),
		Error: r.str("error"), ElapsedMS: r.int64("elapsed_ms"),
	}
}

func (r *objectReader) judges(name string) []JudgeAttribution {
	var values []JudgeAttribution
	r.array(name, func(raw jsontext.Value) error {
		value, err := decodeJudgeAttribution(raw)
		values = append(values, value)
		return err
	})
	return values
}

func decodeJudgeAttribution(raw jsontext.Value) (JudgeAttribution, error) {
	fields, err := decodeObject(raw)
	if err != nil {
		return JudgeAttribution{}, err
	}
	r := objectReader{fields: fields}
	r.require("part")
	r.require("by")
	return JudgeAttribution{Part: r.number("part"), By: r.str("by"), Fallback: r.str("fallback")}, r.err
}

func (r *objectReader) stringList(name string) []string {
	var values []string
	r.array(name, func(raw jsontext.Value) error {
		value, err := decodeString(raw)
		values = append(values, value)
		return err
	})
	return values
}

func (r *objectReader) count(name string, minimum, absent int) int {
	if _, ok := r.fields[name]; !ok {
		return absent
	}
	value := r.number(name)
	if r.err == nil && value < minimum {
		r.err = fmt.Errorf("%s must be %d or more when present", name, minimum)
	}
	return value
}

func decodeToolEvent(kind string, r *objectReader) (Event, error) {
	switch kind {
	case TypeAssistantMessage:
		return decodeAssistantMessage(r), nil
	case TypeToolStarted:
		return decodeToolStarted(r), nil
	case TypeToolProcessBound:
		return ToolProcessBound{CallID: r.str("call_id"), ProcessID: r.str("process_id")}, nil
	case TypeToolCompleted:
		return decodeToolCompleted(r), nil
	case TypeToolJudged:
		return decodeToolJudged(r), nil
	case TypeModelRetry:
		return ModelRetry{
			TurnID: r.str("turn_id"), Attempt: r.number("attempt"), Verdict: r.str("verdict"),
			Status: r.number("status"), DelayMS: r.int64("delay_ms"),
		}, nil
	case TypeApprovalRequested, TypeApprovalResolved:
		return decodeApprovalEvent(kind, r), nil
	default:
		return nil, fmt.Errorf("unsupported tool event %q", kind)
	}
}

func decodeApprovalEvent(kind string, r *objectReader) Event {
	if kind == TypeApprovalRequested {
		return ApprovalRequested{
			RequestID: r.str("request_id"), CallID: r.str("call_id"), Summary: r.str("summary"), Class: r.str("class"),
			GrantPrefix: r.str("grant_prefix"),
		}
	}
	return ApprovalResolved{
		RequestID: r.str("request_id"), Decision: r.str("decision"), By: r.str("by"),
		Reason: r.str("reason"), Scores: r.scores("scores"),
	}
}

func decodeAssistantMessage(r *objectReader) AssistantMessage {
	var calls []ToolCall
	r.array("tool_calls", func(raw jsontext.Value) error {
		value, err := decodeToolCall(raw)
		calls = append(calls, value)
		return err
	})
	usage, err := decodeUsage(r.raw("usage"))
	if r.err == nil {
		r.err = err
	}
	text, textBlob := r.textPayload("text")
	reasoning, reasoningBlob := r.textPayload("reasoning")
	return AssistantMessage{
		ItemID: r.str("item_id"), TurnID: r.str("turn_id"), Model: r.str("model"), Text: text, TextBlob: textBlob,
		Reasoning: reasoning, ReasoningBlob: reasoningBlob, ToolCalls: calls, Usage: usage, StopReason: r.str("stop_reason"),
		ContextSeq:    r.uint64("context_seq"),
		ContextWindow: r.number("context_window"),
	}
}

func decodeToolCall(raw jsontext.Value) (ToolCall, error) {
	fields, err := decodeObject(raw)
	if err != nil {
		return ToolCall{}, err
	}
	r := objectReader{fields: fields}
	for _, name := range []string{"id", "name", "freeform", "resolved"} {
		r.require(name)
	}
	args, argsBlob := r.rawPayload("args")
	var redacted []string
	r.array("redacted_thinking", func(raw jsontext.Value) error {
		value, err := decodeString(raw)
		redacted = append(redacted, value)
		return err
	})
	value := ToolCall{
		ID: r.str("id"), Name: r.str("name"), Args: args, ArgsBlob: argsBlob,
		Freeform: r.boolean("freeform"), Resolved: r.boolean("resolved"), Signature: r.str("signature"), RedactedThinking: redacted,
	}
	return value, r.err
}

func decodeUsage(raw jsontext.Value) (Usage, error) {
	if len(raw) == 0 {
		return Usage{}, nil
	}
	fields, err := decodeObject(raw)
	if err != nil {
		return Usage{}, err
	}
	r := objectReader{fields: fields}
	value := Usage{
		Input: r.number("input"), Output: r.number("output"),
		CacheRead: r.number("cache_read"), CacheWrite: r.number("cache_write"),
	}
	return value, r.err
}

func decodeToolStarted(r *objectReader) ToolStarted {
	var files []FileChange
	r.array("files", func(raw jsontext.Value) error {
		value, err := decodeFileChange(raw)
		files = append(files, value)
		return err
	})
	args, argsBlob := r.rawPayload("args")
	return ToolStarted{
		CallID: r.str("call_id"), TurnID: r.str("turn_id"), Tool: r.str("tool"), Args: args, ArgsBlob: argsBlob,
		Class: r.str("class"), Repairs: r.number("repairs"), Files: files,
		Command: r.str("command"), Cwd: r.str("cwd"), StartedAt: r.timestamp("started_at"),
	}
}

func decodeFileChange(raw jsontext.Value) (FileChange, error) {
	fields, err := decodeObject(raw)
	if err != nil {
		return FileChange{}, err
	}
	r := objectReader{fields: fields}
	value := FileChange{
		Path: r.str("path"), PreSHA: r.str("pre_sha"), PostSHA: r.str("post_sha"), PreBlob: r.blob("pre_blob"), PostBlob: r.blob("post_blob"),
	}
	return value, r.err
}

func decodeToolCompleted(r *objectReader) ToolCompleted {
	var exitCode *int
	if _, ok := r.fields["exit_code"]; ok {
		value := r.number("exit_code")
		exitCode = &value
	}
	return ToolCompleted{
		CallID: r.str("call_id"), OK: r.boolean("ok"), Output: r.str("output"), Spill: r.spill(),
		ExitCode: exitCode, Recovered: r.str("recovered"), Failure: r.str("failure"), Meta: r.raw("meta"),
		CompletedAt: r.timestamp("completed_at"),
	}
}

func decodeSpill(raw jsontext.Value) (Spill, error) {
	fields, err := decodeObject(raw)
	if err != nil {
		return Spill{}, err
	}
	r := objectReader{fields: fields}
	value := Spill{Path: r.str("path"), Bytes: r.int64("bytes"), SHA256: r.str("sha256")}
	return value, r.err
}

func decodeStateEvent(kind string, r *objectReader) (Event, error) {
	switch kind {
	case TypeCompaction:
		return Compaction{
			FirstKeptSeq: r.uint64("first_kept_seq"), Summary: r.str("summary"), Method: r.str("method"),
			TokensBefore: r.number("tokens_before"), TokensAfter: r.number("tokens_after"), Operation: r.str("operation_id"),
		}, nil
	case TypeContextPruned:
		return decodeContextPruned(r), nil
	case TypeChildSpawned:
		return ChildSpawned{CallID: r.str("call_id"), ChildID: r.str("child_id"), Runner: r.str("runner"), Tools: r.stringList("tools"), MailHop: r.u8("mail_hop")}, nil
	case TypeBranch:
		return Branch{ParentSeq: r.uint64("parent_seq"), Operation: r.str("operation_id")}, nil
	default:
		return nil, fmt.Errorf("unsupported state event %q", kind)
	}
}

func decodeContextPruned(r *objectReader) ContextPruned {
	var ids []string
	r.array("call_ids", func(raw jsontext.Value) error {
		value, err := decodeString(raw)
		ids = append(ids, value)
		return err
	})
	return ContextPruned{TurnID: r.str("turn_id"), CallIDs: ids}
}

func decodeScriptEvent(kind string, r *objectReader) (Event, error) {
	switch kind {
	case TypeScriptStarted:
		return decodeScriptStarted(r), nil
	case TypeScriptEffect:
		result, resultBlob := r.rawPayload("result")
		return ScriptEffect{
			RunID: r.str("run_id"), N: r.uint64("n"), Op: r.str("op"),
			ArgsSHA: r.str("args_sha"), Result: result, ResultBlob: resultBlob, Error: CutText(r.str("error"), MaxInlineBytes),
			Denied: r.boolean("denied"),
		}, nil
	case TypeScriptCompleted:
		value, valueBlob := r.rawPayload("value")
		return ScriptCompleted{
			RunID: r.str("run_id"), OK: r.boolean("ok"), Value: value, ValueBlob: valueBlob, Error: CutText(r.str("error"), MaxInlineBytes),
			Status: r.str("status"), Code: r.str("code"), Stage: r.str("stage"),
		}, nil
	default:
		return nil, fmt.Errorf("unsupported script event %q", kind)
	}
}

func decodeScriptStarted(r *objectReader) ScriptStarted {
	blob := r.blob("source_blob")
	var source BlobRef
	if blob != nil {
		source = *blob
	}
	args, argsBlob := r.rawPayload("args")
	return ScriptStarted{
		RunID: r.str("run_id"), SourceBlob: source, Entry: r.str("entry"),
		Args: args, ArgsBlob: argsBlob, Seed: r.uint64("seed"),
	}
}
