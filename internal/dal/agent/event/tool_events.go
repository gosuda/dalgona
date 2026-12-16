package event

import (
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"
)

type ToolStarted struct {
	CallID    string
	TurnID    string
	Tool      string
	Args      jsontext.Value
	ArgsBlob  *BlobRef
	Class     string
	Repairs   int
	Files     []FileChange
	Command   string
	Cwd       string
	StartedAt time.Time
}

func (ToolStarted) Type() string { return TypeToolStarted }
func (e ToolStarted) Validate() error {
	if err := required(map[string]string{
		"call_id": e.CallID, "turn_id": e.TurnID, "tool": e.Tool,
	}); err != nil {
		return err
	}
	if err := oneOf("class", e.Class, "read", "edit", "exec", "agent", "script", "remote"); err != nil {
		return err
	}
	if e.Repairs < 0 {
		return errors.New("repairs must not be negative")
	}
	if err := requiredRawPayload("args", e.Args, e.ArgsBlob); err != nil {
		return err
	}
	if err := e.validateCommandLine(); err != nil {
		return err
	}
	return validateFileChanges(e.Files)
}

func (e ToolStarted) validateCommandLine() error {
	if e.Command == "" && e.Cwd == "" {
		return nil
	}
	if e.Class != "exec" {
		return errors.New("command and cwd need class exec")
	}
	for name, value := range map[string]string{"command": e.Command, "cwd": e.Cwd} {
		if len(value) > MaxCommandBytes || !utf8.ValidString(value) {
			return fmt.Errorf("%s must be valid UTF-8 of at most 4 KiB", name)
		}
	}
	return nil
}

func validateFileChanges(files []FileChange) error {
	for i, file := range files {
		if file.Path == "" {
			return fmt.Errorf("files[%d]: path must not be empty", i)
		}
		if err := optionalSHA("pre_sha", file.PreSHA); err != nil {
			return fmt.Errorf("files[%d]: %w", i, err)
		}
		if err := optionalSHA("post_sha", file.PostSHA); err != nil {
			return fmt.Errorf("files[%d]: %w", i, err)
		}
		if err := validateBlob("pre_blob", file.PreBlob); err != nil {
			return fmt.Errorf("files[%d]: %w", i, err)
		}
		if err := validateBlob("post_blob", file.PostBlob); err != nil {
			return fmt.Errorf("files[%d]: %w", i, err)
		}
	}
	return nil
}

type ToolProcessBound struct {
	CallID    string
	ProcessID string
}

func (ToolProcessBound) Type() string { return TypeToolProcessBound }
func (e ToolProcessBound) Validate() error {
	if err := required(map[string]string{"call_id": e.CallID, "process_id": e.ProcessID}); err != nil {
		return err
	}
	if !utf8.ValidString(e.ProcessID) || len(e.ProcessID) > 256 {
		return errors.New("process_id must be valid UTF-8 of at most 256 bytes")
	}
	return nil
}

type ToolCompleted struct {
	CallID      string
	OK          bool
	Output      string
	Spill       *Spill
	ExitCode    *int
	Recovered   string
	Failure     string
	Meta        jsontext.Value
	CompletedAt time.Time
}

func (ToolCompleted) Type() string { return TypeToolCompleted }
func (e ToolCompleted) Validate() error {
	if e.CallID == "" {
		return errors.New("call_id must not be empty")
	}
	if err := validateOutput(e.Output, e.Spill); err != nil {
		return err
	}
	if err := oneOf("recovered", e.Recovered, "none", "replayed", "interrupted", "skipped"); err != nil {
		return err
	}
	if err := oneOf("failure", e.Failure, "", "internal"); err != nil {
		return err
	}
	return optionalRawJSON("meta", e.Meta)
}

func validateOutput(output string, spill *Spill) error {
	if spill == nil {
		if len(output) > MaxInlineBytes {
			return errors.New("output exceeds 64 KiB; use spill")
		}
		return nil
	}
	if len(output) > MaxProjectionBytes {
		return errors.New("output exceeds the 64 KiB projection and its notice")
	}
	if spill.Path == "" || spill.Bytes < 0 {
		return errors.New("spill needs a path and a non-negative byte count")
	}
	return validSHA("spill sha256", spill.SHA256)
}

type ModelRetry struct {
	TurnID  string
	Attempt int
	Verdict string
	Status  int
	DelayMS int64
}

func (ModelRetry) Type() string { return TypeModelRetry }
func (e ModelRetry) Validate() error {
	if e.TurnID == "" || e.Attempt < 1 || e.DelayMS < 0 {
		return errors.New("model.retry needs turn_id, a positive attempt, and a non-negative delay_ms")
	}
	return oneOf("verdict", e.Verdict, "retry", "overflow")
}

type ApprovalRequested struct {
	RequestID   string
	CallID      string
	Summary     string
	Class       string
	GrantPrefix string
}

func (ApprovalRequested) Type() string { return TypeApprovalRequested }
func (e ApprovalRequested) Validate() error {
	if err := required(map[string]string{
		"request_id": e.RequestID, "call_id": e.CallID, "summary": e.Summary,
	}); err != nil {
		return err
	}
	if e.Class == "" {
		return nil
	}
	return oneOf("class", e.Class, "read", "edit", "exec", "agent", "script", "remote")
}

type ApprovalResolved struct {
	RequestID string
	Decision  string
	By        string
	Reason    string
	Scores    map[string]float64
}

func (ApprovalResolved) Type() string { return TypeApprovalResolved }
func (e ApprovalResolved) Validate() error {
	if err := required(map[string]string{"request_id": e.RequestID, "by": e.By}); err != nil {
		return err
	}
	if err := oneOf("decision", e.Decision, "accept", "accept_session", "decline", "cancel"); err != nil {
		return err
	}
	return validateScores(e.Scores)
}
