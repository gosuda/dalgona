package rpc

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"reflect"
	"strings"
	"testing"
)

func TestNativeManageDTOsMatchDalgonaSchemas(t *testing.T) {
	t.Parallel()
	opID := NewOperationID()
	digest := strings.Repeat("a", 64)
	failID := strings.Repeat("b", 32)
	ts := "2026-12-06T09:30:00.000Z"
	exitCode := 0
	meta := WorkspaceFileMetadata{Name: "main.go", Kind: "file", Size: "42", ModifiedAt: ts, Revision: "rev-1", Readable: true, Writable: true}
	termID := TerminalIdentity{TerminalID: "term-1", DaemonInstanceID: "d-1", ThreadID: "t-1", RunnerID: "local", BindingRevision: "b-1", Root: "/work"}
	termAtt := TerminalAttachment{AttachmentID: "att-1", WorkspaceID: "ws-1", WriterLease: "lease-1", AcceptedInputSeq: "0", AcceptedResizeSeq: "0", LeaseExpiresAt: ts}
	termCP := TerminalCheckpoint{CheckpointID: "cp-1", Version: 1, EngineVersion: "vt-1", NextOffset: "0", ResizeOrdinal: "0", Columns: 80, Rows: 24, Total: "12", Digest: digest, ExpiresAt: ts}
	termStatus := TerminalStatus{State: "running", InputState: "ready", ExitCode: &exitCode}

	cases := []struct {
		schema string
		value  any
	}{
		{"dalgona.operation.read.params.json", OperationParams{OperationID: opID}},
		{"dalgona.script.run.result.json", CommandResult{ExitCode: 0, Output: "ok\n"}},
		{"dalgona.workspace.open.params.json", WorkspaceOpenParams{ThreadID: "t-1", Root: "cwd", Rights: []string{"read", "write"}, OperationID: opID}},
		{"dalgona.workspace.open.result.json", WorkspaceGrant{WorkspaceID: "ws-1", ThreadID: "t-1", RunnerID: "local", BindingRevision: "b-1", Root: "/work", PathStyle: "posix", Rights: []string{"read"}, ExpiresAt: ts}},
		{"dalgona.workspace.close.params.json", WorkspaceCloseParams{WorkspaceID: "ws-1"}},
		{"dalgona.workspace.close.result.json", WorkspaceCloseResult{Status: "closed"}},
		{"dalgona.workspace.list.params.json", WorkspaceListParams{WorkspaceID: "ws-1", Path: "src", Limit: 50}},
		{"dalgona.workspace.list.result.json", WorkspaceListResult{Entries: []WorkspaceFileMetadata{meta}, DirectoryRevision: "dir-1"}},
		{"dalgona.workspace.stat.params.json", WorkspacePathParams{WorkspaceID: "ws-1", Path: "main.go"}},
		{"dalgona.workspace.stat.result.json", meta},
		{"dalgona.workspace.read.params.json", WorkspaceReadParams{WorkspaceID: "ws-1", Path: "main.go", Offset: "0", Limit: 1024}},
		{"dalgona.workspace.read.result.json", WorkspaceReadResult{Revision: "rev-1", Total: "4", Offset: "0", Next: "4", DataBase64: "dGVzdA=="}},
		{"dalgona.workspace.write.params.json", WorkspaceWriteBeginParams{Stage: "begin", WorkspaceID: "ws-1", Path: "main.go", ExpectedRevision: "absent", Total: "4", Digest: digest, OperationID: opID}},
		{"dalgona.workspace.write.result.json", WorkspaceWriteBeginResult{UploadID: "up-1", Offset: "0", ExpiresAt: ts}},
		{"dalgona.workspace.write.params.json", WorkspaceWriteChunkParams{Stage: "chunk", UploadID: "up-1", Offset: "0", DataBase64: "dGVzdA=="}},
		{"dalgona.workspace.write.params.json", WorkspaceWriteCommitParams{Stage: "commit", UploadID: "up-1", OperationID: opID}},
		{"dalgona.workspace.write.result.json", WorkspaceMetadataResult{Metadata: meta}},
		{"dalgona.workspace.mkdir.params.json", WorkspaceMkdirParams{WorkspaceID: "ws-1", Path: "docs", Recursive: true, OperationID: opID}},
		{"dalgona.workspace.rename.params.json", WorkspaceRenameParams{WorkspaceID: "ws-1", From: "a.txt", To: "b.txt", ExpectedRevision: "rev-1", Replace: false, OperationID: opID}},
		{"dalgona.workspace.remove.params.json", WorkspaceRemoveParams{WorkspaceID: "ws-1", Path: "b.txt", ExpectedRevision: "rev-1", Recursive: false, OperationID: opID}},
		{"dalgona.workspace.watch.params.json", WorkspaceWatchParams{WorkspaceID: "ws-1", Path: "", Recursive: false}},
		{"dalgona.workspace.watch.result.json", WorkspaceWatchResult{WatchID: "w-1", DirectoryRevision: "dir-1"}},
		{"dalgona.workspace.unwatch.params.json", WorkspaceUnwatchParams{WatchID: "w-1"}},
		{"dalgona.workspace.changed.json", WorkspaceChangedNotification{WatchID: "w-1", DirectoryRevision: "dir-2", Paths: []string{"main.go"}, RescanRequired: false}},
		{"dalgona.terminal.open.params.json", TerminalOpenParams{WorkspaceID: "ws-1", Columns: 80, Rows: 24, OperationID: opID}},
		{"dalgona.terminal.open.result.json", TerminalOpenedResult{Identity: termID, Attachment: termAtt, Checkpoint: termCP, Status: termStatus, Launch: TerminalLaunch{Shell: "/bin/sh", Sandbox: "workspace-write"}}},
		{"dalgona.terminal.list.params.json", TerminalListParams{WorkspaceID: "ws-1"}},
		{"dalgona.terminal.list.result.json", TerminalListResult{Terminals: []TerminalListing{{Identity: termID, Status: termStatus, WriterPresent: true, LeaseExpiresAt: ts}}}},
		{"dalgona.terminal.attach.params.json", TerminalAttachParams{WorkspaceID: "ws-1", TerminalID: "term-1", Access: "read"}},
		{"dalgona.terminal.checkpoint.open.params.json", TerminalAttachmentParams{TerminalID: "term-1", AttachmentID: "att-1"}},
		{"dalgona.terminal.checkpoint.open.result.json", TerminalCheckpointOpenResult{Checkpoint: termCP, Status: termStatus}},
		{"dalgona.terminal.checkpoint.read.params.json", TerminalCheckpointReadParams{TerminalID: "term-1", AttachmentID: "att-1", CheckpointID: "cp-1", Offset: "0", Limit: 512}},
		{"dalgona.terminal.checkpoint.read.result.json", TerminalCheckpointChunk{Offset: "0", Next: "4", Total: "4", Digest: digest, DataBase64: "dGVzdA=="}},
		{"dalgona.terminal.read.params.json", TerminalReadParams{TerminalID: "term-1", AttachmentID: "att-1", Offset: "0", AfterResizeOrdinal: "0", Limit: 1024, WaitMs: 200}},
		{"dalgona.terminal.read.result.json", TerminalReadResult{Offset: "0", Next: "4", DataBase64: "dGVzdA==", Resizes: []TerminalResize{{Ordinal: "1", Offset: "0", Columns: 80, Rows: 24}}, ResizeOrdinal: "1", Status: termStatus, LeaseExpiresAt: ts}},
		{"dalgona.terminal.write.params.json", TerminalWriteParams{TerminalID: "term-1", WriterLease: "lease-1", InputSeq: "1", DataBase64: "aGk="}},
		{"dalgona.terminal.write.result.json", TerminalAcceptedResult{AcceptedSeq: "1"}},
		{"dalgona.terminal.resize.params.json", TerminalResizeParams{TerminalID: "term-1", WriterLease: "lease-1", ResizeSeq: "1", Columns: 100, Rows: 30}},
		{"dalgona.terminal.close.params.json", TerminalCloseParams{TerminalID: "term-1", OperationID: opID}},
		{"dalgona.terminal.close.result.json", TerminalCloseResult{Status: TerminalStatus{State: "closed", InputState: "closed"}}},
		{"dalgona.terminal.detach.params.json", TerminalAttachmentParams{TerminalID: "term-1", AttachmentID: "att-1"}},
		{"dalgona.terminal.detach.result.json", TerminalDetachResult{Status: "detached"}},
		{"dalgona.failures.list.params.json", FailuresListParams{Limit: 50}},
		{"dalgona.failures.list.result.json", FailuresListResult{Records: []FailureSummary{{ID: failID, Time: ts, Product: "dalgona", Version: "1.0", OS: "linux", Arch: "amd64", Class: "tool", Tool: "exec", Fingerprint: "fp", Reportable: true}}}},
		{"dalgona.failures.read.params.json", FailureReadParams{ID: failID}},
		{"dalgona.failures.read.result.json", FailureRecord{SchemaVersion: 1, ID: failID, Time: ts, Product: "dalgona", Version: "1.0", OS: "linux", Arch: "amd64", Class: "tool", Tool: "exec", Error: "boom", Stack: []FailureFrame{{Function: "main.run", File: "main.go", Line: 10}}, Args: "", Output: "", Fingerprint: "fp", Reportable: true}},
		{"dalgona.daltoki.draft.edit.params.json", DaltokiDraftEditParams{DraftID: "d1", ExpectedRevision: "rev-1", Title: "Fix", Body: "body", OperationID: opID}},
		{"dalgona.daltoki.draft.edit.result.json", DaltokiDraft{ID: "d1", JobID: "j1", Kind: "comment", Repository: "gosuda/dalgona", Issue: 7, Title: "", Body: "text", State: "pending", Revision: digest}},
	}
	for _, tc := range cases {
		raw, err := json.Marshal(tc.value)
		if err != nil {
			t.Fatalf("marshal %T for %s: %v", tc.value, tc.schema, err)
		}
		if err := validateDalgona(t, tc.schema, raw); err != nil {
			t.Errorf("%s rejected %T (%s): %v", tc.schema, tc.value, raw, err)
		}
	}
}

func TestMCPConfigWireEncodingPreservesVariantContract(t *testing.T) {
	t.Parallel()
	stdio := MCPConfig{Kind: MCPKindStdio, Command: "/bin/mcp"}
	rawStdio, err := json.Marshal(stdio)
	if err != nil {
		t.Fatal(err)
	}
	if string(rawStdio) != `{"kind":"stdio","command":"/bin/mcp","args":[],"env":{}}` {
		t.Fatalf("stdio JSON = %s, want explicit args/env and no HTTP fields", rawStdio)
	}

	httpCfg := MCPConfig{Kind: MCPKindHTTP, URL: "https://mcp.example.test/mcp", OAuth: false}
	rawHTTP, err := json.Marshal(httpCfg)
	if err != nil {
		t.Fatal(err)
	}
	if string(rawHTTP) != `{"kind":"http","url":"https://mcp.example.test/mcp","oauth":false}` {
		t.Fatalf("http JSON = %s, want explicit oauth:false and no stdio fields", rawHTTP)
	}

	mixed := MCPConfig{Kind: MCPKindStdio, Command: "/bin/mcp", URL: "https://mcp.example.test/mcp"}
	rawMixed, err := json.Marshal(mixed)
	if err != nil {
		t.Fatal(err)
	}
	var decoded MCPConfig
	if err := json.Unmarshal(rawMixed, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Command != mixed.Command || decoded.URL != mixed.URL {
		t.Fatalf("mixed round-trip = %+v, want both command and url preserved", decoded)
	}
}

func TestNativeManageWireEncodersMatchJSONRoundTrip(t *testing.T) {
	t.Parallel()
	diag := DiagnosticsRunResult{
		Rows:     []DiagnosticRow{{Status: "ok", Check: "config", Detail: "clean"}},
		ExitCode: 0,
	}
	assertEncoderRoundTrip(t, diag)

	stateNil := ReportingState{
		Method: "app", Enabled: false, Available: true, ConsentText: "text", TextHash: "hash",
		Authorization: "missing", QueueCount: 1, UncertainCount: 2,
	}
	rawNil, err := Marshal(stateNil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rawNil), `"consentReceipt":null`) || !strings.Contains(string(rawNil), `"restriction":null`) {
		t.Fatalf("nil reporting state = %s, want explicit null consentReceipt and restriction", rawNil)
	}
	assertEncoderRoundTrip(t, stateNil)

	stateFull := ReportingState{
		Method: "gh", Enabled: true, Available: true, ConsentText: "text", TextHash: "hash",
		ConsentReceipt: &ReportingConsentReceipt{SchemaVersion: 1, Time: "2026-12-06T09:30:00.000Z", Method: "gh", TextHash: "hash"},
		Authorization:  "ready",
		Restriction:    &ReportingRestriction{Kind: "rateLimited", Until: "2026-12-06T10:00:00.000Z", Message: "wait"},
	}
	assertEncoderRoundTrip(t, stateFull)
	assertEncoderRoundTrip(t, ReportingEnableResult{ConsentReceipt: stateFull.ConsentReceipt, Authorization: "ready"})
	assertEncoderRoundTrip(t, ReportingDisableResult{Enabled: false, QueuedReportsDeleted: true, PublishedIssuesDeleted: false})
	assertEncoderRoundTrip(t, CommandResult{ExitCode: 1, Output: "failed"})
	assertEncoderRoundTrip(t, DaltokiResumeResult{PublicationPaused: false})
	assertEncoderRoundTrip(t, DaltokiReadResult{
		Enabled: true, Running: true, PublicationPaused: true, LastError: "paused", OpenDrafts: 1,
		Drafts: []DaltokiDraft{{
			ID: "d1", JobID: "j1", Kind: "pr", Repository: "octo/repo", Issue: 7, Title: "Fix", Body: "body",
			Head: "fix-branch", Base: "main", State: "pending", Reason: "ok", URL: "https://example.test/pr/1", Revision: "rev",
		}},
	})
}

func assertEncoderRoundTrip[T Encoder](t *testing.T, want T) {
	t.Helper()
	raw, err := Marshal(want)
	if err != nil {
		t.Fatalf("Marshal %T: %v", want, err)
	}
	var got T
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("Unmarshal %T from %s: %v", want, raw, err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%T round-trip:\ngot  %+v\nwant %+v\nraw  %s", want, got, want, raw)
	}
}

func TestRemoteWireDTOsPreserveOmitZeroAndRequiredFields(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		value any
		want  string
	}{
		{
			name:  "gc preview emits explicit yes false",
			value: RemoteGCParams{Yes: false},
			want:  `{"yes":false}`,
		},
		{
			name:  "pull omits empty operation id",
			value: RemotePullParams{ThreadID: "t1"},
			want:  `{"threadId":"t1"}`,
		},
		{
			name:  "progress omits empty total",
			value: RemoteProgressNotification{OperationID: "op-1", Phase: "reading", Completed: "0"},
			want:  `{"operationId":"op-1","phase":"reading","completed":"0"}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			raw, err := json.Marshal(tc.value)
			if err != nil {
				t.Fatal(err)
			}
			if string(raw) != tc.want {
				t.Fatalf("got %s, want %s", raw, tc.want)
			}
		})
	}
}

func TestFailureRecordMinimalUnmarshal(t *testing.T) {
	t.Parallel()
	rawFail := jsontext.Value(`{"id":"f-1","time":"2026-11-20T10:00:00Z","class":"panic","tool":"shell","error":"boom","stack":[],"args":"","output":"","contentFree":false,"reportable":true}`)
	var rec FailureRecord
	if err := json.Unmarshal(rawFail, &rec); err != nil {
		t.Fatalf("unmarshal minimal FailureRecord: %v", err)
	}
	if rec.ID != "f-1" || rec.FailingStep != nil {
		t.Fatalf("decoded FailureRecord = %+v", rec)
	}
}
