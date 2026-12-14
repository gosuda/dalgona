package rpc

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
)

const (
	MethodOperationRead    = "dalgona/operation/read"
	MethodThreadList       = "thread/list"
	MethodThreadNameSet    = "thread/name/set"
	MethodThreadArchive    = "thread/archive"
	MethodThreadUnarchive  = "thread/unarchive"
	MethodThreadClear      = "thread/clear"
	MethodRemoteStatus     = "dalgona/remote/status"
	MethodRemotePull       = "dalgona/remote/pull"
	MethodRemoteGC         = "dalgona/remote/gc"
	MethodRemoteProgress   = "dalgona/remote/progress"
	MethodMCPConfigRead    = "dalgona/mcp/config/read"
	MethodMCPConfigWrite   = "dalgona/mcp/config/write"
	MethodMCPStatusList    = "mcpServerStatus/list"
	MethodWorkspaceOpen    = "dalgona/workspace/open"
	MethodWorkspaceClose   = "dalgona/workspace/close"
	MethodWorkspaceList    = "dalgona/workspace/list"
	MethodWorkspaceStat    = "dalgona/workspace/stat"
	MethodWorkspaceRead    = "dalgona/workspace/read"
	MethodWorkspaceWrite   = "dalgona/workspace/write"
	MethodWorkspaceMkdir   = "dalgona/workspace/mkdir"
	MethodWorkspaceRename  = "dalgona/workspace/rename"
	MethodWorkspaceRemove  = "dalgona/workspace/remove"
	MethodWorkspaceWatch   = "dalgona/workspace/watch"
	MethodWorkspaceUnwatch = "dalgona/workspace/unwatch"
	MethodWorkspaceChanged = "dalgona/workspace/changed"
	MethodTerminalOpen     = "dalgona/terminal/open"
	MethodTerminalList     = "dalgona/terminal/list"
	MethodTerminalAttach   = "dalgona/terminal/attach"
	MethodCheckpointOpen   = "dalgona/terminal/checkpoint/open"
	MethodCheckpointRead   = "dalgona/terminal/checkpoint/read"
	MethodTerminalRead     = "dalgona/terminal/read"
	MethodTerminalWrite    = "dalgona/terminal/write"
	MethodTerminalResize   = "dalgona/terminal/resize"
	MethodTerminalClose    = "dalgona/terminal/close"
	MethodTerminalDetach   = "dalgona/terminal/detach"
	MethodDiagnosticsRun   = "dalgona/diagnostics/run"
	MethodFailuresList     = "dalgona/failures/list"
	MethodFailuresRead     = "dalgona/failures/read"
	MethodReportingRead    = "dalgona/reporting/read"
	MethodReportingEnable  = "dalgona/reporting/enable"
	MethodReportingDisable = "dalgona/reporting/disable"
	MethodMailStatus       = "dalgona/mail/status"
	MethodMailSet          = "dalgona/mail/set"
	MethodDaltokiRead      = "dalgona/daltoki/read"
	MethodDaltokiDecide    = "dalgona/daltoki/draft/decide"
	MethodDaltokiEdit      = "dalgona/daltoki/draft/edit"
	MethodDaltokiResume    = "dalgona/daltoki/resume"
	MethodScriptRun        = "dalgona/script/run"
)

const (
	FeatureRunnerManagement = "runnerManagement"
	FeatureMCPConfig        = "mcpConfig"
	FeatureAuth             = "auth"
	FeatureWorkspace        = "workspace"
	FeatureTerminal         = "terminal"
	FeatureDiagnostics      = "diagnostics"
	FeatureFailureRecords   = "failureRecords"
	FeatureReporting        = "reporting"
	FeatureMutationReceipts = "mutationReceipts"
)

const (
	MCPKindStdio = "stdio"
	MCPKindHTTP  = "http"
)

type (
	OperationParams struct {
		OperationID string `json:"operationId"`
	}
	ThreadUnarchiveParams = ThreadArchiveParams
	CommandResult         struct {
		ExitCode int    `json:"exitCode"`
		Output   string `json:"output"`
	}
)

type (
	RemoteStatusParams struct {
		ThreadID string `json:"threadId,omitzero"`
		Cursor   string `json:"cursor,omitzero"`
		Limit    int    `json:"limit,omitzero"`
	}
	RemoteRunner struct {
		Name         string   `json:"name"`
		Service      string   `json:"service"`
		Available    bool     `json:"available"`
		Capabilities []string `json:"capabilities"`
	}
	RemoteBinding struct {
		ThreadID        string   `json:"threadId"`
		RunnerID        string   `json:"runnerId"`
		BoxID           string   `json:"boxId,omitzero"`
		SharedThreadIDs []string `json:"sharedThreadIds"`
		State           string   `json:"state"`
		BindingRevision string   `json:"bindingRevision"`
	}
	RemoteStatusResult struct {
		Runners        []RemoteRunner  `json:"runners"`
		Bindings       []RemoteBinding `json:"bindings"`
		LedgerRevision string          `json:"ledgerRevision"`
		NextCursor     string          `json:"nextCursor,omitzero"`
	}
	RemotePullParams struct {
		ThreadID    string `json:"threadId,omitzero"`
		OperationID string `json:"dalgonaOperationId,omitzero"`
	}
	RemotePullResult struct {
		ExitCode        int      `json:"exitCode"`
		Output          string   `json:"output"`
		ChangedPaths    []string `json:"changedPaths"`
		ConflictPaths   []string `json:"conflictPaths"`
		BindingRevision string   `json:"bindingRevision,omitzero"`
		Truncated       bool     `json:"truncated"`
	}
	RemoteGCParams struct {
		Yes             bool   `json:"yes"`
		PreviewRevision string `json:"previewRevision,omitzero"`
		OperationID     string `json:"dalgonaOperationId,omitzero"`
	}
	RemoteGCCandidate struct {
		BoxID     string   `json:"boxId"`
		Service   string   `json:"service"`
		ThreadIDs []string `json:"threadIds"`
		Reason    string   `json:"reason"`
	}
	RemoteGCFailure struct {
		BoxID string `json:"boxId"`
		Kind  string `json:"kind"`
	}
	RemoteGCResult struct {
		ExitCode        int                 `json:"exitCode"`
		Output          string              `json:"output"`
		Candidates      []RemoteGCCandidate `json:"candidates"`
		Destroyed       []string            `json:"destroyed"`
		Failures        []RemoteGCFailure   `json:"failures"`
		PreviewRevision string              `json:"previewRevision"`
		Truncated       bool                `json:"truncated"`
	}
	RemoteProgressNotification struct {
		OperationID string `json:"operationId"`
		Phase       string `json:"phase"`
		Completed   string `json:"completed"`
		Total       string `json:"total,omitzero"`
	}
)

type (
	MCPConfigReadParams struct {
		ThreadID string `json:"threadId,omitzero"`
	}
	MCPEnvValue struct {
		Value    *string `json:"value,omitzero"`
		Preserve bool    `json:"preserve,omitzero"`
		Redacted bool    `json:"redacted,omitzero"`
	}
	MCPConfig struct {
		Kind              string                 `json:"kind"`
		Command           string                 `json:"command,omitzero"`
		Args              []string               `json:"args,omitzero"`
		Env               map[string]MCPEnvValue `json:"env,omitzero"`
		URL               string                 `json:"url,omitzero"`
		BearerTokenEnv    string                 `json:"bearerTokenEnv,omitzero"`
		OAuth             bool                   `json:"oauth,omitzero"`
		OAuthScopes       []string               `json:"oauthScopes,omitzero"`
		OAuthClientID     string                 `json:"oauthClientId,omitzero"`
		OAuthCallbackPort int                    `json:"oauthCallbackPort,omitzero"`
	}
	MCPServer struct {
		Name      string    `json:"name"`
		Source    string    `json:"source"`
		Editable  bool      `json:"editable"`
		Config    MCPConfig `json:"config"`
		Effective bool      `json:"effective"`
	}
	MCPConfigInventory struct {
		Version          string      `json:"version"`
		Servers          []MCPServer `json:"servers"`
		TrustedWorkspace bool        `json:"trustedWorkspace"`
	}
	MCPEdit struct {
		Name   string     `json:"name"`
		Action string     `json:"action"`
		Config *MCPConfig `json:"config,omitzero"`
	}
	MCPConfigWriteParams struct {
		ExpectedVersion string    `json:"expectedVersion"`
		Edits           []MCPEdit `json:"edits"`
		OperationID     string    `json:"operationId,omitzero"`
	}
	MCPConfigWriteResult struct {
		Version                string   `json:"version"`
		RestartRequiredServers []string `json:"restartRequiredServers"`
	}
	MCPStatusListParams struct {
		ThreadID      string `json:"threadId,omitzero"`
		Cursor        string `json:"cursor,omitzero"`
		ConfigVersion string `json:"configVersion,omitzero"`
	}
	MCPTool struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	MCPServerRuntime struct {
		Name          string             `json:"name"`
		Source        string             `json:"source"`
		AuthStatus    string             `json:"authStatus"`
		Tools         map[string]MCPTool `json:"tools"`
		RuntimeStatus string             `json:"runtimeStatus"`
		ToolsError    string             `json:"toolsError,omitzero"`
	}
	MCPStatusListResult struct {
		Data          []MCPServerRuntime `json:"data"`
		NextCursor    string             `json:"nextCursor,omitzero"`
		ConfigVersion string             `json:"configVersion"`
	}
)

type (
	WorkspaceOpenParams struct {
		ThreadID    string   `json:"threadId"`
		Root        string   `json:"root"`
		Rights      []string `json:"rights"`
		OperationID string   `json:"operationId"`
	}
	WorkspaceGrant struct {
		WorkspaceID     string   `json:"workspaceId"`
		ThreadID        string   `json:"threadId"`
		RunnerID        string   `json:"runnerId"`
		BindingRevision string   `json:"bindingRevision"`
		Root            string   `json:"root"`
		PathStyle       string   `json:"pathStyle"`
		Rights          []string `json:"rights"`
		ExpiresAt       string   `json:"expiresAt"`
	}
	WorkspaceCloseParams struct {
		WorkspaceID string `json:"workspaceId"`
	}
	WorkspaceCloseResult struct {
		Status string `json:"status"`
	}
	WorkspaceFileMetadata struct {
		Name       string `json:"name"`
		Kind       string `json:"kind"`
		Size       string `json:"size"`
		ModifiedAt string `json:"modifiedAt"`
		Revision   string `json:"revision"`
		Readable   bool   `json:"readable"`
		Writable   bool   `json:"writable"`
	}
	WorkspaceListParams struct {
		WorkspaceID string `json:"workspaceId"`
		Path        string `json:"path"`
		Cursor      string `json:"cursor,omitzero"`
		Limit       int    `json:"limit,omitzero"`
	}
	WorkspaceListResult struct {
		Entries           []WorkspaceFileMetadata `json:"entries"`
		NextCursor        string                  `json:"nextCursor,omitzero"`
		DirectoryRevision string                  `json:"directoryRevision"`
	}
	WorkspacePathParams struct {
		WorkspaceID string `json:"workspaceId"`
		Path        string `json:"path"`
	}
	WorkspaceReadParams struct {
		WorkspaceID      string `json:"workspaceId"`
		Path             string `json:"path"`
		ExpectedRevision string `json:"expectedRevision,omitzero"`
		Offset           string `json:"offset,omitzero"`
		Limit            int    `json:"limit,omitzero"`
	}
	WorkspaceReadResult struct {
		Revision   string `json:"revision"`
		Total      string `json:"total"`
		Offset     string `json:"offset"`
		Next       string `json:"next"`
		DataBase64 string `json:"dataBase64"`
	}
	WorkspaceWriteBeginParams struct {
		Stage            string `json:"stage"`
		WorkspaceID      string `json:"workspaceId"`
		Path             string `json:"path"`
		ExpectedRevision string `json:"expectedRevision"`
		Total            string `json:"total"`
		Digest           string `json:"digest"`
		OperationID      string `json:"operationId"`
	}
	WorkspaceWriteBeginResult struct {
		UploadID  string `json:"uploadId"`
		Offset    string `json:"offset"`
		ExpiresAt string `json:"expiresAt,omitzero"`
	}
	WorkspaceWriteChunkParams struct {
		Stage      string `json:"stage"`
		UploadID   string `json:"uploadId"`
		Offset     string `json:"offset"`
		DataBase64 string `json:"dataBase64"`
	}
	WorkspaceWriteCommitParams struct {
		Stage       string `json:"stage"`
		UploadID    string `json:"uploadId"`
		OperationID string `json:"operationId,omitzero"`
	}
	WorkspaceMetadataResult struct {
		Metadata WorkspaceFileMetadata `json:"metadata"`
	}
	WorkspaceMkdirParams struct {
		WorkspaceID string `json:"workspaceId"`
		Path        string `json:"path"`
		Recursive   bool   `json:"recursive"`
		OperationID string `json:"operationId"`
	}
	WorkspaceRenameParams struct {
		WorkspaceID      string `json:"workspaceId"`
		From             string `json:"from"`
		To               string `json:"to"`
		ExpectedRevision string `json:"expectedRevision"`
		Replace          bool   `json:"replace"`
		OperationID      string `json:"operationId"`
	}
	WorkspaceRemoveParams struct {
		WorkspaceID      string `json:"workspaceId"`
		Path             string `json:"path"`
		ExpectedRevision string `json:"expectedRevision"`
		Recursive        bool   `json:"recursive"`
		OperationID      string `json:"operationId"`
	}
	WorkspaceWatchParams struct {
		WorkspaceID string `json:"workspaceId"`
		Path        string `json:"path"`
		Recursive   bool   `json:"recursive"`
	}
	WorkspaceWatchResult struct {
		WatchID           string `json:"watchId"`
		DirectoryRevision string `json:"directoryRevision"`
	}
	WorkspaceUnwatchParams struct {
		WatchID string `json:"watchId"`
	}
	WorkspaceChangedNotification struct {
		WatchID           string   `json:"watchId"`
		DirectoryRevision string   `json:"directoryRevision"`
		Paths             []string `json:"paths"`
		RescanRequired    bool     `json:"rescanRequired"`
	}
)

type (
	TerminalIdentity struct {
		TerminalID       string `json:"terminalId"`
		DaemonInstanceID string `json:"daemonInstanceId"`
		ThreadID         string `json:"threadId"`
		RunnerID         string `json:"runnerId"`
		BindingRevision  string `json:"bindingRevision"`
		Root             string `json:"root"`
	}
	TerminalAttachment struct {
		AttachmentID      string `json:"attachmentId"`
		WorkspaceID       string `json:"workspaceId"`
		WriterLease       string `json:"writerLease,omitzero"`
		AcceptedInputSeq  string `json:"acceptedInputSeq"`
		AcceptedResizeSeq string `json:"acceptedResizeSeq"`
		LeaseExpiresAt    string `json:"leaseExpiresAt"`
	}
	TerminalCheckpoint struct {
		CheckpointID  string `json:"checkpointId"`
		Version       int    `json:"version"`
		EngineVersion string `json:"engineVersion"`
		NextOffset    string `json:"nextOffset"`
		ResizeOrdinal string `json:"resizeOrdinal"`
		Columns       int    `json:"columns"`
		Rows          int    `json:"rows"`
		Total         string `json:"total"`
		Digest        string `json:"digest"`
		ExpiresAt     string `json:"expiresAt"`
	}
	TerminalStatus struct {
		State              string `json:"state"`
		InputState         string `json:"inputState"`
		ExitCode           *int   `json:"exitCode,omitzero"`
		Signal             string `json:"signal,omitzero"`
		FinalOffset        string `json:"finalOffset,omitzero"`
		FinalResizeOrdinal string `json:"finalResizeOrdinal,omitzero"`
		OutputTruncated    bool   `json:"outputTruncated,omitzero"`
		OutputExpiresAt    string `json:"outputExpiresAt,omitzero"`
	}
	TerminalLaunch struct {
		Shell   string `json:"shell"`
		Sandbox string `json:"sandbox"`
	}
	TerminalOpenedResult struct {
		Identity   TerminalIdentity   `json:"identity"`
		Attachment TerminalAttachment `json:"attachment"`
		Checkpoint TerminalCheckpoint `json:"checkpoint"`
		Status     TerminalStatus     `json:"status"`
		Launch     TerminalLaunch     `json:"launch"`
	}
	TerminalOpenParams struct {
		WorkspaceID string `json:"workspaceId"`
		Columns     int    `json:"columns"`
		Rows        int    `json:"rows"`
		OperationID string `json:"operationId"`
	}
	TerminalListParams = WorkspaceCloseParams
	TerminalListing    struct {
		Identity       TerminalIdentity `json:"identity"`
		Status         TerminalStatus   `json:"status"`
		WriterPresent  bool             `json:"writerPresent"`
		LeaseExpiresAt string           `json:"leaseExpiresAt"`
	}
	TerminalListResult struct {
		Terminals []TerminalListing `json:"terminals"`
	}
	TerminalAttachParams struct {
		WorkspaceID string `json:"workspaceId"`
		TerminalID  string `json:"terminalId"`
		Access      string `json:"access"`
		ResumeLease string `json:"resumeLease,omitzero"`
	}
	TerminalAttachmentParams struct {
		TerminalID   string `json:"terminalId"`
		AttachmentID string `json:"attachmentId"`
	}
	TerminalCheckpointOpenResult struct {
		Checkpoint TerminalCheckpoint `json:"checkpoint"`
		Status     TerminalStatus     `json:"status"`
	}
	TerminalCheckpointReadParams struct {
		TerminalID   string `json:"terminalId"`
		AttachmentID string `json:"attachmentId"`
		CheckpointID string `json:"checkpointId"`
		Offset       string `json:"offset,omitzero"`
		Limit        int    `json:"limit,omitzero"`
	}
	TerminalCheckpointChunk struct {
		Offset     string `json:"offset"`
		Next       string `json:"next"`
		Total      string `json:"total"`
		Digest     string `json:"digest"`
		DataBase64 string `json:"dataBase64"`
	}
	TerminalReadParams struct {
		TerminalID         string `json:"terminalId"`
		AttachmentID       string `json:"attachmentId"`
		Offset             string `json:"offset"`
		AfterResizeOrdinal string `json:"afterResizeOrdinal"`
		Limit              int    `json:"limit,omitzero"`
		WaitMs             int    `json:"waitMs,omitzero"`
	}
	TerminalResize struct {
		Ordinal string `json:"ordinal"`
		Offset  string `json:"offset"`
		Columns int    `json:"columns"`
		Rows    int    `json:"rows"`
	}
	TerminalReadResult struct {
		Offset         string           `json:"offset"`
		Next           string           `json:"next"`
		DataBase64     string           `json:"dataBase64"`
		Resizes        []TerminalResize `json:"resizes"`
		ResizeOrdinal  string           `json:"resizeOrdinal"`
		Status         TerminalStatus   `json:"status"`
		LeaseExpiresAt string           `json:"leaseExpiresAt"`
	}
	TerminalWriteParams struct {
		TerminalID  string `json:"terminalId"`
		WriterLease string `json:"writerLease"`
		InputSeq    string `json:"inputSeq"`
		DataBase64  string `json:"dataBase64"`
	}
	TerminalAcceptedResult struct {
		AcceptedSeq string `json:"acceptedSeq"`
	}
	TerminalResizeParams struct {
		TerminalID  string `json:"terminalId"`
		WriterLease string `json:"writerLease"`
		ResizeSeq   string `json:"resizeSeq"`
		Columns     int    `json:"columns"`
		Rows        int    `json:"rows"`
	}
	TerminalCloseParams struct {
		TerminalID  string `json:"terminalId"`
		OperationID string `json:"operationId"`
	}
	TerminalCloseResult struct {
		Status TerminalStatus `json:"status"`
	}
	TerminalDetachResult struct {
		Status string `json:"status"`
	}
)

type (
	DiagnosticsRunParams struct {
		Online bool `json:"online"`
	}
	DiagnosticRow struct {
		Status string `json:"status"`
		Check  string `json:"check"`
		Detail string `json:"detail"`
	}
	DiagnosticsRunResult struct {
		Rows     []DiagnosticRow `json:"rows"`
		ExitCode int             `json:"exitCode"`
	}
)

type (
	FailuresListParams struct {
		Cursor string `json:"cursor,omitzero"`
		Limit  int    `json:"limit,omitzero"`
	}
	FailureSummary struct {
		ID          string `json:"id"`
		Time        string `json:"time"`
		Product     string `json:"product"`
		Version     string `json:"version"`
		OS          string `json:"os"`
		Arch        string `json:"arch"`
		Class       string `json:"class"`
		Tool        string `json:"tool"`
		Fingerprint string `json:"fingerprint"`
		ContentFree bool   `json:"contentFree"`
		Reportable  bool   `json:"reportable"`
	}
	FailuresListResult struct {
		Records    []FailureSummary `json:"records"`
		NextCursor string           `json:"nextCursor,omitzero"`
	}
	FailureReadParams struct {
		ID string `json:"id"`
	}
	FailureFrame struct {
		Function string `json:"function"`
		File     string `json:"file"`
		Line     int    `json:"line"`
	}
	FailureRecord struct {
		SchemaVersion int             `json:"schemaVersion,omitzero"`
		ID            string          `json:"id"`
		Time          string          `json:"time"`
		Product       string          `json:"product,omitzero"`
		Version       string          `json:"version,omitzero"`
		OS            string          `json:"os,omitzero"`
		Arch          string          `json:"arch,omitzero"`
		Class         string          `json:"class"`
		Tool          string          `json:"tool"`
		Error         string          `json:"error"`
		Stack         []FailureFrame  `json:"stack"`
		Args          string          `json:"args"`
		Output        string          `json:"output"`
		Fingerprint   string          `json:"fingerprint,omitzero"`
		ContentFree   bool            `json:"contentFree"`
		Reportable    bool            `json:"reportable"`
		FailingStep   *jsontext.Value `json:"failingStep"`
	}
)

type (
	ReportingReadParams struct {
		Method string `json:"method,omitzero"`
	}
	ReportingConsentReceipt struct {
		SchemaVersion int    `json:"schemaVersion"`
		Time          string `json:"time"`
		Method        string `json:"method"`
		TextHash      string `json:"textHash"`
	}
	ReportingRestriction struct {
		Kind    string `json:"kind"`
		Until   string `json:"until,omitzero"`
		Message string `json:"message"`
	}
	ReportingState struct {
		Method         string                   `json:"method"`
		Enabled        bool                     `json:"enabled"`
		Available      bool                     `json:"available"`
		ConsentText    string                   `json:"consentText"`
		TextHash       string                   `json:"textHash"`
		ConsentReceipt *ReportingConsentReceipt `json:"consentReceipt"`
		Authorization  string                   `json:"authorization"`
		Restriction    *ReportingRestriction    `json:"restriction"`
		QueueCount     int                      `json:"queueCount"`
		UncertainCount int                      `json:"uncertainCount"`
	}
	ReportingEnableParams struct {
		Method       string `json:"method"`
		TextHash     string `json:"textHash"`
		Confirmation string `json:"confirmation"`
		OperationID  string `json:"operationId"`
	}
	ReportingEnableResult struct {
		ConsentReceipt *ReportingConsentReceipt `json:"consentReceipt"`
		Authorization  string                   `json:"authorization"`
	}
	ReportingDisableResult struct {
		Enabled                bool `json:"enabled"`
		QueuedReportsDeleted   bool `json:"queuedReportsDeleted"`
		PublishedIssuesDeleted bool `json:"publishedIssuesDeleted"`
	}
)

type (
	DaltokiDraft struct {
		ID         string `json:"id"`
		JobID      string `json:"jobId"`
		Kind       string `json:"kind"`
		Repository string `json:"repository"`
		Issue      int64  `json:"issue"`
		Title      string `json:"title"`
		Body       string `json:"body"`
		Head       string `json:"head,omitzero"`
		Base       string `json:"base,omitzero"`
		State      string `json:"state"`
		Reason     string `json:"reason,omitzero"`
		URL        string `json:"url,omitzero"`
		Revision   string `json:"revision"`
	}
	DaltokiReadResult struct {
		Enabled           bool           `json:"enabled"`
		Running           bool           `json:"running"`
		PublicationPaused bool           `json:"publicationPaused"`
		LastError         string         `json:"lastError"`
		OpenDrafts        int            `json:"openDrafts"`
		Drafts            []DaltokiDraft `json:"drafts"`
	}
	DaltokiDraftDecideParams struct {
		DraftID          string `json:"draftId"`
		ExpectedRevision string `json:"expectedRevision"`
		Decision         string `json:"decision"`
		OperationID      string `json:"operationId"`
	}
	DaltokiDraftEditParams struct {
		DraftID          string `json:"draftId"`
		ExpectedRevision string `json:"expectedRevision"`
		Title            string `json:"title,omitzero"`
		Body             string `json:"body"`
		OperationID      string `json:"operationId"`
	}
	DaltokiResumeResult struct {
		PublicationPaused bool `json:"publicationPaused"`
	}
)

func (c MCPConfig) HasHTTPFields() bool {
	return c.URL != "" || c.BearerTokenEnv != "" || c.OAuth || len(c.OAuthScopes) > 0 || c.OAuthClientID != "" || c.OAuthCallbackPort != 0
}

func (c MCPConfig) HasStdioFields() bool {
	return c.Command != "" || len(c.Args) > 0 || len(c.Env) > 0
}

func (c MCPConfig) MarshalJSONTo(enc *jsontext.Encoder) error {
	switch {
	case c.Kind == MCPKindStdio && !c.HasHTTPFields():
		args := c.Args
		if args == nil {
			args = []string{}
		}
		env := c.Env
		if env == nil {
			env = map[string]MCPEnvValue{}
		}
		return json.MarshalEncode(enc, struct {
			Kind    string                 `json:"kind"`
			Command string                 `json:"command"`
			Args    []string               `json:"args"`
			Env     map[string]MCPEnvValue `json:"env"`
		}{Kind: c.Kind, Command: c.Command, Args: args, Env: env})
	case c.Kind == MCPKindHTTP && !c.HasStdioFields():
		return json.MarshalEncode(enc, struct {
			Kind              string   `json:"kind"`
			URL               string   `json:"url"`
			BearerTokenEnv    string   `json:"bearerTokenEnv,omitzero"`
			OAuth             bool     `json:"oauth"`
			OAuthScopes       []string `json:"oauthScopes,omitzero"`
			OAuthClientID     string   `json:"oauthClientId,omitzero"`
			OAuthCallbackPort int      `json:"oauthCallbackPort,omitzero"`
		}{
			Kind: c.Kind, URL: c.URL, BearerTokenEnv: c.BearerTokenEnv, OAuth: c.OAuth,
			OAuthScopes: c.OAuthScopes, OAuthClientID: c.OAuthClientID, OAuthCallbackPort: c.OAuthCallbackPort,
		})
	default:
		type raw MCPConfig
		return json.MarshalEncode(enc, raw(c))
	}
}

func (r CommandResult) Encode(o *Writer) {
	o.Open()
	o.Int("exitCode", int64(r.ExitCode))
	o.Str("output", r.Output)
	o.Close()
}

func (r DiagnosticsRunResult) Encode(o *Writer) {
	o.Open()
	o.Key("rows")
	o.OpenArray()
	for _, row := range r.Rows {
		o.Open()
		o.Str("status", row.Status)
		o.Str("check", row.Check)
		o.Str("detail", row.Detail)
		o.Close()
	}
	o.CloseArray()
	o.Int("exitCode", int64(r.ExitCode))
	o.Close()
}

func (r ReportingState) Encode(o *Writer) {
	o.Open()
	o.Str("method", r.Method)
	o.Bool("enabled", r.Enabled)
	o.Bool("available", r.Available)
	o.Str("consentText", r.ConsentText)
	o.Str("textHash", r.TextHash)
	encodeConsentReceipt(o, r.ConsentReceipt)
	o.Str("authorization", r.Authorization)
	encodeRestriction(o, r.Restriction)
	o.Int("queueCount", int64(r.QueueCount))
	o.Int("uncertainCount", int64(r.UncertainCount))
	o.Close()
}

func (r ReportingEnableResult) Encode(o *Writer) {
	o.Open()
	encodeConsentReceipt(o, r.ConsentReceipt)
	o.Str("authorization", r.Authorization)
	o.Close()
}

func (r ReportingDisableResult) Encode(o *Writer) {
	o.Open()
	o.Bool("enabled", r.Enabled)
	o.Bool("queuedReportsDeleted", r.QueuedReportsDeleted)
	o.Bool("publishedIssuesDeleted", r.PublishedIssuesDeleted)
	o.Close()
}

func encodeConsentReceipt(o *Writer, receipt *ReportingConsentReceipt) {
	o.Key("consentReceipt")
	if receipt == nil {
		o.Null()
		return
	}
	o.Open()
	o.Int("schemaVersion", int64(receipt.SchemaVersion))
	o.Str("time", receipt.Time)
	o.Str("method", receipt.Method)
	o.Str("textHash", receipt.TextHash)
	o.Close()
}

func encodeRestriction(o *Writer, restriction *ReportingRestriction) {
	o.Key("restriction")
	if restriction == nil {
		o.Null()
		return
	}
	o.Open()
	o.Str("kind", restriction.Kind)
	o.OptStr("until", restriction.Until)
	o.Str("message", restriction.Message)
	o.Close()
}

func (v DaltokiReadResult) Encode(o *Writer) {
	o.Open()
	o.Bool("enabled", v.Enabled)
	o.Bool("running", v.Running)
	o.Bool("publicationPaused", v.PublicationPaused)
	o.Str("lastError", v.LastError)
	o.Int("openDrafts", int64(v.OpenDrafts))
	o.Key("drafts")
	o.OpenArray()
	for _, draft := range v.Drafts {
		draft.Encode(o)
	}
	o.CloseArray()
	o.Close()
}

func (d DaltokiDraft) Encode(o *Writer) {
	o.Open()
	o.Str("id", d.ID)
	o.Str("jobId", d.JobID)
	o.Str("kind", d.Kind)
	o.Str("repository", d.Repository)
	o.Int("issue", d.Issue)
	o.Str("title", d.Title)
	o.Str("body", d.Body)
	o.OptStr("head", d.Head)
	o.OptStr("base", d.Base)
	o.Str("state", d.State)
	o.OptStr("reason", d.Reason)
	o.OptStr("url", d.URL)
	o.Str("revision", d.Revision)
	o.Close()
}

func (r DaltokiResumeResult) Encode(o *Writer) {
	o.Open()
	o.Bool("publicationPaused", r.PublicationPaused)
	o.Close()
}
