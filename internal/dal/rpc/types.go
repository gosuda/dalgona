package rpc

import "encoding/json/jsontext"

type (
	ThreadCompactStartParams struct {
		ThreadID string `json:"threadId"`
	}
	ModelListParams            struct{}
	ConfigReadParams           struct{}
	DalgonaKeywordsListParams  struct{}
	DalgonaAdvisorStatusParams struct {
		ThreadID string `json:"threadId"`
	}
	DalgonaAdvisorSetParams struct {
		ThreadID string `json:"threadId"`
		Enabled  bool   `json:"enabled"`
	}
	DalgonaMailStatusParams struct {
		ThreadID string `json:"threadId"`
	}
	DalgonaMailSetParams struct {
		ThreadID  string `json:"threadId"`
		RunOnMail bool   `json:"runOnMail"`
	}
	MailStatus struct {
		RunOnMail  bool   `json:"runOnMail"`
		Pending    int    `json:"pending"`
		AutoTurns  int    `json:"autoTurns"`
		HeldReason string `json:"heldReason"`
	}
	ReviewStartParams struct {
		ThreadID string       `json:"threadId"`
		Target   ReviewTarget `json:"target"`
	}
	ReviewTarget struct {
		Type         string `json:"type"`
		Branch       string `json:"branch,omitzero"`
		SHA          string `json:"sha,omitzero"`
		Instructions string `json:"instructions,omitzero"`
	}

	ThreadStatus struct {
		Type        string   `json:"type"`
		ActiveFlags []string `json:"activeFlags,omitzero"`
	}
	Thread struct {
		ID             string       `json:"id"`
		SessionID      string       `json:"sessionId"`
		Name           string       `json:"name,omitzero"`
		Preview        string       `json:"preview"`
		Model          string       `json:"model,omitzero"`
		ModelProvider  string       `json:"modelProvider"`
		CreatedAt      int64        `json:"createdAt"`
		UpdatedAt      int64        `json:"updatedAt"`
		Cwd            string       `json:"cwd"`
		Ephemeral      bool         `json:"ephemeral"`
		CLIVersion     string       `json:"cliVersion"`
		Source         string       `json:"source"`
		Status         ThreadStatus `json:"status"`
		ParentThreadID string       `json:"parentThreadId,omitzero"`
		ForkedFromID   string       `json:"forkedFromId,omitzero"`
		Turns          []Turn       `json:"turns"`
	}
	Turn struct {
		ID          string     `json:"id"`
		Items       []Item     `json:"items"`
		Status      string     `json:"status"`
		Error       *TurnError `json:"error,omitzero"`
		StartedAt   int64      `json:"startedAt,omitzero"`
		CompletedAt int64      `json:"completedAt,omitzero"`
		DurationMs  int64      `json:"durationMs,omitzero"`
	}
	TurnError struct {
		Message string `json:"message"`
	}
	Item struct {
		Type       string
		ID         string
		Text       string
		Command    string
		Cwd        string
		Status     string
		Output     string
		ExitCode   *int
		Changes    []FileChange
		Server     string
		Tool       string
		Arguments  jsontext.Value
		DurationMs *int64
		Spill      *OutputSpill
		Keywords   []KeywordMatch
		Images     []ItemImage
	}
	OutputSpill struct {
		Path   string `json:"path"`
		Bytes  int64  `json:"bytes"`
		SHA256 string `json:"sha256"`
	}
	OutputReadParams struct {
		ThreadID string
		ItemID   string
		Offset   int64
	}
	OutputReadResponse struct {
		Text   string `json:"text"`
		Offset int64  `json:"offset"`
		Next   int64  `json:"next"`
		Total  int64  `json:"total"`
	}
	FileChange struct {
		Path        string          `json:"path"`
		Kind        string          `json:"kind"`
		Diff        string          `json:"diff"`
		Additions   int             `json:"additions"`
		Deletions   int             `json:"deletions"`
		DiffOmitted bool            `json:"-"`
		ASTSummary  *ASTDiffSummary `json:"astSummary,omitzero"`
	}
	ItemImage struct {
		Type    string
		URL     string
		Mime    string
		Bytes   int64
		Path    string
		Name    string
		AltText string
	}
	SandboxPolicy struct {
		Type          string   `json:"type"`
		WritableRoots []string `json:"writableRoots,omitzero"`
		NetworkAccess *bool    `json:"networkAccess,omitzero"`
	}
	SkippedRoot struct {
		Path   string `json:"path"`
		Reason string `json:"reason"`
	}
	EffectiveSandbox struct {
		Mode          string        `json:"mode"`
		Network       string        `json:"network"`
		NetworkDetail string        `json:"networkDetail,omitzero"`
		WritableRoots []string      `json:"writableRoots,omitzero"`
		SkippedRoots  []SkippedRoot `json:"skippedRoots,omitzero"`
		OuterSandbox  bool          `json:"outerSandbox,omitzero"`
	}
	ThreadStartResponse struct {
		ApprovalPolicy    string            `json:"approvalPolicy"`
		ApprovalsReviewer string            `json:"approvalsReviewer"`
		Cwd               string            `json:"cwd"`
		Model             string            `json:"model"`
		ModelProvider     string            `json:"modelProvider"`
		Sandbox           SandboxPolicy     `json:"sandbox"`
		EffectiveSandbox  *EffectiveSandbox `json:"effectiveSandbox,omitzero"`
		ReasoningEffort   string            `json:"reasoningEffort,omitzero"`
		TurnEffort        *string           `json:"turnEffort,omitzero"`
		TurnEffortAuto    bool              `json:"turnEffortAuto,omitzero"`
		TokenUsage        *ThreadTokenUsage `json:"tokenUsage,omitzero"`
		SandboxFallback   *SandboxFallback  `json:"sandboxFallback,omitzero"`
		Thread            Thread            `json:"thread"`
	}
	ThreadResumeResponse = ThreadStartResponse
	ThreadForkResponse   = ThreadStartResponse
	ThreadListResponse   struct {
		Data       []Thread `json:"data"`
		NextCursor string   `json:"nextCursor,omitzero"`
	}
	ThreadReadResponse struct {
		Thread           Thread            `json:"thread"`
		EffectiveSandbox *EffectiveSandbox `json:"effectiveSandbox,omitzero"`
	}
	ThreadTurnsListResponse struct {
		Data            []Turn `json:"data"`
		NextCursor      string `json:"nextCursor,omitzero"`
		BackwardsCursor string `json:"backwardsCursor,omitzero"`
	}
	ThreadRevertResponse    = ThreadReadResponse
	ThreadUnarchiveResponse = ThreadReadResponse
	TurnStartResponse       struct {
		Turn Turn `json:"turn"`
	}
	TurnSteerResponse struct {
		TurnID string `json:"turnId"`
	}
	ModelListResponse struct {
		Data       []Model `json:"data"`
		NextCursor string  `json:"nextCursor,omitzero"`
	}
	Model struct {
		ID                        string                  `json:"id"`
		Model                     string                  `json:"model"`
		DisplayName               string                  `json:"displayName"`
		Description               string                  `json:"description"`
		Hidden                    bool                    `json:"hidden"`
		IsDefault                 bool                    `json:"isDefault"`
		DefaultReasoningEffort    string                  `json:"defaultReasoningEffort"`
		SupportedReasoningEfforts []ReasoningEffortOption `json:"supportedReasoningEfforts"`
		ContextWindow             int                     `json:"contextWindow"`
		Provider                  string                  `json:"provider"`
		Presets                   []string                `json:"presets"`
		InputModalities           []string                `json:"inputModalities"`
	}
	ReasoningEffortOption struct {
		ReasoningEffort string `json:"reasoningEffort"`
		Description     string `json:"description"`
	}
	ConfigValues struct {
		Model                string        `json:"model,omitzero"`
		ModelProvider        string        `json:"model_provider,omitzero"`
		ApprovalPolicy       string        `json:"approval_policy,omitzero"`
		SandboxMode          string        `json:"sandbox_mode,omitzero"`
		SandboxNetwork       string        `json:"sandbox_network,omitzero"`
		SandboxOnUnavailable string        `json:"sandbox_on_unavailable,omitzero"`
		SandboxWritableRoots []string      `json:"sandbox_writable_roots,omitzero"`
		SandboxSkippedRoots  []SkippedRoot `json:"sandbox_skipped_roots,omitzero"`
		SandboxOuter         bool          `json:"sandbox_outer,omitzero"`
		ModelReasoningEffort string        `json:"model_reasoning_effort,omitzero"`
	}
	ConfigReadResponse struct {
		Config  ConfigValues      `json:"config"`
		Origins map[string]string `json:"origins"`
	}
	ConfigWriteResponse struct {
		FilePath string `json:"filePath"`
		Status   string `json:"status"`
		Version  string `json:"version"`
	}
	SkillsListResponse struct {
		Data []SkillsListEntry `json:"data"`
	}
	SkillsListEntry struct {
		Cwd    string          `json:"cwd"`
		Skills []SkillMetadata `json:"skills"`
		Errors []string        `json:"errors"`
	}
	SkillMetadata struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Path        string `json:"path"`
		Scope       string `json:"scope"`
		Enabled     bool   `json:"enabled"`
	}
	Keyword struct {
		Word string `json:"word"`
		Hue  [2]int `json:"hue"`
	}
	KeywordsMatchParams struct {
		ThreadID string
		Text     string
		Kind     string
	}
	KeywordsMatchResponse struct {
		Matches []KeywordMatch
	}
	KeywordMatch struct {
		Word      string
		ByteRange ByteRange
		Hue       [2]int
		Effort    string
		Summary   string
	}
	ByteRange struct {
		Start int
		End   int
	}
	ThreadTreeResponse struct {
		Turns []TreeTurn `json:"turns"`
	}
	TreeTurn struct {
		TurnID       string `json:"turnId"`
		ParentTurnID string `json:"parentTurnId"`
		Preview      string `json:"preview"`
		Active       bool   `json:"active"`
	}
	AdvisorState struct {
		Name   string       `json:"name"`
		Model  string       `json:"model"`
		Status string       `json:"status"`
		Notes  int          `json:"notes"`
		Usage  AdvisorUsage `json:"usage"`
	}
	AdvisorUsage struct {
		InputTokens  int `json:"inputTokens"`
		OutputTokens int `json:"outputTokens"`
	}

	RPCError struct {
		Code    int            `json:"code"`
		Message string         `json:"message"`
		Data    jsontext.Value `json:"data,omitzero"`
	}
	TurnEffortNotification struct {
		ThreadID string `json:"threadId"`
		TurnID   string `json:"turnId"`
		Effort   string `json:"effort"`
		Auto     bool   `json:"auto,omitzero"`
	}
	ErrorNotification struct {
		ThreadID  string    `json:"threadId"`
		TurnID    string    `json:"turnId"`
		WillRetry bool      `json:"willRetry"`
		Error     TurnError `json:"error"`
	}
	ThreadStartedNotification struct {
		Thread Thread `json:"thread"`
	}
	ThreadStatusChangedNotification struct {
		ThreadID string       `json:"threadId"`
		Status   ThreadStatus `json:"status"`
		Seq      uint64       `json:"seq"`
	}
	ThreadNameUpdatedNotification struct {
		ThreadID   string `json:"threadId"`
		ThreadName string `json:"threadName,omitzero"`
	}
	ThreadTokenUsageUpdatedNotification struct {
		ThreadID   string           `json:"threadId"`
		TurnID     string           `json:"turnId"`
		TokenUsage ThreadTokenUsage `json:"tokenUsage"`
	}
	ThreadTokenUsage struct {
		Last                   TokenUsageBreakdown `json:"last"`
		Total                  TokenUsageBreakdown `json:"total"`
		ModelContextWindow     int                 `json:"modelContextWindow,omitzero"`
		EstimatedContextTokens *int                `json:"estimatedContextTokens,omitzero"`
		CostUsdMicros          *int64              `json:"costUsdMicros,omitzero"`
		CostPartial            bool                `json:"costPartial,omitzero"`
	}
	TokenUsageBreakdown struct {
		InputTokens           int `json:"inputTokens"`
		CachedInputTokens     int `json:"cachedInputTokens"`
		CacheWriteInputTokens int `json:"cacheWriteInputTokens"`
		OutputTokens          int `json:"outputTokens"`
		ReasoningOutputTokens int `json:"reasoningOutputTokens"`
		TotalTokens           int `json:"totalTokens"`
	}
	ThreadRevertedNotification struct {
		ThreadID string `json:"threadId"`
	}
	ThreadArchivedNotification   = ThreadRevertedNotification
	ThreadUnarchivedNotification = ThreadRevertedNotification
	TurnStartedNotification      struct {
		ThreadID string `json:"threadId"`
		Turn     Turn   `json:"turn"`
	}
	TurnCompletedNotification   = TurnStartedNotification
	TurnPlanUpdatedNotification struct {
		ThreadID string         `json:"threadId"`
		TurnID   string         `json:"turnId"`
		Plan     []TurnPlanStep `json:"plan"`
	}
	TurnPlanStep struct {
		Step   string `json:"step"`
		Status string `json:"status"`
	}
	ItemStartedNotification struct {
		ThreadID    string `json:"threadId"`
		TurnID      string `json:"turnId"`
		StartedAtMs int64  `json:"startedAtMs"`
		Item        Item   `json:"item"`
	}
	ItemCompletedNotification struct {
		ThreadID      string `json:"threadId"`
		TurnID        string `json:"turnId"`
		CompletedAtMs int64  `json:"completedAtMs"`
		Item          Item   `json:"item"`
	}
	AgentMessageDeltaNotification struct {
		ThreadID string `json:"threadId"`
		TurnID   string `json:"turnId"`
		ItemID   string `json:"itemId"`
		Delta    string `json:"delta"`
	}
	ReasoningTextDeltaNotification struct {
		ThreadID     string `json:"threadId"`
		TurnID       string `json:"turnId"`
		ItemID       string `json:"itemId"`
		Delta        string `json:"delta"`
		ContentIndex int    `json:"contentIndex"`
	}
	CommandExecutionOutputDeltaNotification = AgentMessageDeltaNotification
	ServerRequestResolvedNotification       struct {
		ThreadID   string `json:"threadId"`
		RequestID  string `json:"requestId"`
		Resolution string `json:"resolution,omitzero"`
	}
	ToolRequestUserInputParams struct {
		ThreadID   string                         `json:"threadId"`
		TurnID     string                         `json:"turnId"`
		ItemID     string                         `json:"itemId"`
		IsBlocking bool                           `json:"isBlocking"`
		Questions  []ToolRequestUserInputQuestion `json:"questions"`
		ExpiresAt  int64                          `json:"expiresAt,omitzero"`
		ServerTime int64                          `json:"serverTime,omitzero"`
	}
	ToolRequestUserInputQuestion struct {
		ID          string                       `json:"id"`
		Kind        string                       `json:"kind,omitzero"`
		Header      string                       `json:"header"`
		Question    string                       `json:"question"`
		IsOther     bool                         `json:"isOther"`
		IsSecret    bool                         `json:"isSecret"`
		MultiSelect bool                         `json:"multiSelect"`
		Options     []ToolRequestUserInputOption `json:"options"`
		Input       string                       `json:"input,omitzero"`
		Context     string                       `json:"context,omitzero"`
		Placeholder string                       `json:"placeholder,omitzero"`
		Min         *float64                     `json:"min,omitzero"`
		Max         *float64                     `json:"max,omitzero"`
		Default     *QuestionDefault             `json:"default,omitzero"`
	}
	QuestionDefault struct {
		Picks []string `json:"picks,omitzero"`
		Text  string   `json:"text,omitzero"`
	}
	ToolRequestUserInputOption struct {
		ID          string `json:"id,omitzero"`
		Label       string `json:"label"`
		Description string `json:"description"`
		Preview     string `json:"preview,omitzero"`
	}
	ToolRequestUserInputResponse struct {
		Answers map[string]ToolRequestUserInputAnswer `json:"answers"`
	}
	ToolRequestUserInputAnswer struct {
		Answers []string `json:"answers"`
	}
	ChildSpawnedNotification struct {
		ThreadID string `json:"threadId"`
		ChildID  string `json:"childId"`
		Cwd      string `json:"cwd"`
	}
	AdvisorNoteNotification struct {
		ThreadID string `json:"threadId"`
		Advisor  string `json:"advisor"`
		Severity string `json:"severity"`
		Note     string `json:"note"`
		Delivery string `json:"delivery"`
	}
	JudgeAttribution struct {
		Part     int    `json:"part"`
		By       string `json:"by"`
		Fallback string `json:"fallback,omitzero"`
	}
	ToolJudgedNotification struct {
		ThreadID string             `json:"threadId"`
		TurnID   string             `json:"turnId"`
		ItemID   string             `json:"itemId"`
		Verdict  string             `json:"verdict"`
		Summary  string             `json:"summary"`
		Paths    []string           `json:"paths"`
		By       string             `json:"by"`
		Fallback string             `json:"fallback,omitzero"`
		Judges   []JudgeAttribution `json:"judges,omitzero"`
	}
	TurnJudgedNotification struct {
		ThreadID string             `json:"threadId"`
		TurnID   string             `json:"turnId"`
		Verdict  string             `json:"verdict"`
		Summary  string             `json:"summary"`
		Paths    []string           `json:"paths"`
		By       string             `json:"by"`
		Fallback string             `json:"fallback,omitzero"`
		Judges   []JudgeAttribution `json:"judges,omitzero"`
	}
	RetryWaitNotification struct {
		ThreadID    string `json:"threadId"`
		TurnID      string `json:"turnId"`
		RemainingMS int64  `json:"remainingMs"`
	}
	WarningNotification struct {
		ThreadID  string `json:"threadId"`
		Message   string `json:"message"`
		RequestID string `json:"requestId,omitzero"`
		Reason    string `json:"reason,omitzero"`
		Field     string `json:"field,omitzero"`
	}
	SandboxChosenNotification struct {
		ThreadID string `json:"threadId"`
		Cause    string `json:"cause"`
		Choice   string `json:"choice"`
	}
	SandboxFallback struct {
		Cause  string  `json:"cause"`
		Choice *string `json:"choice"`
	}
	CommandExecutionRequestApprovalParams struct {
		ThreadID    string `json:"threadId"`
		TurnID      string `json:"turnId"`
		ItemID      string `json:"itemId"`
		StartedAtMs int64  `json:"startedAtMs"`
		Command     string `json:"command,omitzero"`
		Cwd         string `json:"cwd,omitzero"`
		Reason      string `json:"reason,omitzero"`
		Escalated   bool   `json:"escalated,omitzero"`
	}
	FileChangeRequestApprovalParams struct {
		ThreadID    string `json:"threadId"`
		TurnID      string `json:"turnId"`
		ItemID      string `json:"itemId"`
		StartedAtMs int64  `json:"startedAtMs"`
		Reason      string `json:"reason,omitzero"`
	}
	CommandExecutionRequestApprovalResponse struct {
		Decision string `json:"decision"`
	}
	FileChangeRequestApprovalResponse  = CommandExecutionRequestApprovalResponse
	FileChangePatchUpdatedNotification struct {
		ThreadID string
		TurnID   string
		ItemID   string
		Changes  []FileChange
	}
)

func (e *RPCError) Error() string { return e.Message }
