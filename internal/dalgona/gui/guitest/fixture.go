//go:build gui

package guitest

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/manage"
	"github.com/gosuda/dalgona/internal/dalgona/gui/panel"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

const (
	EndpointID   client.EndpointID = "local"
	ThreadID                       = "thread-gui-polish"
	StreamID                       = "render-stream-1"
	HistoryID                      = "render-history-1"
	pathRevision                   = "render-path-1"
	ApprovalID                     = "req-approve-1"
	BaseUnix     int64             = 1_790_000_000
)

type Fixture struct {
	Threads          []rpc.Thread
	Turns            []rpc.HistoryTurn
	Contents         map[string][]byte
	Capabilities     rpc.Capabilities
	Handlers         map[string]func(context.Context, jsontext.Value) (any, error)
	Statuses         []client.EndpointStatus
	Remotes          map[string]client.RemoteSpec
	Notifications    shell.Widget
	Dialogs          panel.Dialogs
	Choose           func(context.Context, platform.DialogRequest) (platform.DialogResult, error)
	ObserveOperation func(client.Link, rpc.Operation)

	ctx         context.Context
	owner       *state.Owner
	wake        func()
	hub         *manage.Hub
	mu          sync.Mutex
	wg          sync.WaitGroup
	stopped     bool
	holdingList bool
	missing     error
	generations map[client.EndpointID]client.Generation
	ordinal     uint64
	attachments int
	responses   map[string]any
}

func newFixture(ctx context.Context, sc Scene, wake func()) (*Fixture, error) {
	p := &Fixture{
		ctx: ctx, wake: wake, Contents: map[string][]byte{}, responses: map[string]any{},
		generations: map[client.EndpointID]client.Generation{},
		Handlers:    map[string]func(context.Context, jsontext.Value) (any, error){},
		Statuses:    []client.EndpointStatus{{ID: EndpointID, Label: "Local", Kind: client.EndpointLocal}},
		Remotes:     map[string]client.RemoteSpec{},
		Capabilities: rpc.Capabilities{
			Version: 1, Features: map[string]int{
				rpc.FeatureRunnerManagement: 1, rpc.FeatureMCPConfig: 1, rpc.FeatureAuth: 1, rpc.FeatureWorkspace: 1, rpc.FeatureTerminal: 1,
				rpc.FeatureDiagnostics: 1, rpc.FeatureFailureRecords: 1, rpc.FeatureReporting: 1, rpc.FeatureMutationReceipts: 1, "history": 1, "orderedEvents": 1,
			},
			ReceiptMethods: []string{rpc.MethodThreadNameSet, rpc.MethodThreadArchive, rpc.MethodThreadUnarchive, rpc.MethodRemotePull, rpc.MethodRemoteGC},
		},
	}
	if !sc.Empty {
		p.Threads = fixtureThreads()
		turns, err := p.fixtureTurns()
		if err != nil {
			return nil, err
		}
		p.Turns = turns
	}
	if sc.Setup != nil {
		if err := sc.Setup(p); err != nil {
			return nil, err
		}
	}
	return p, nil
}

func (p *Fixture) HoldThreadList(hold func(context.Context, jsontext.Value) (any, error)) {
	p.Handlers["thread/list"] = hold
	p.holdingList = true
}

func (p *Fixture) stop() {
	p.mu.Lock()
	p.stopped = true
	p.mu.Unlock()
	p.wg.Wait()
}

func (p *Fixture) failure() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.missing
}

func (p *Fixture) Respond(_ context.Context, _ client.Link, id string, response any) error {
	p.recordResponse(id, response)
	return nil
}

func (p *Fixture) recordResponse(id string, response any) {
	p.mu.Lock()
	p.responses[id] = response
	p.mu.Unlock()
	p.wake()
}

func (p *Fixture) Response(id string) (any, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	v, ok := p.responses[id]
	return v, ok
}

func (p *Fixture) CallOperation(ctx context.Context, link client.Link, op rpc.Operation, params, result any) error {
	p.mu.Lock()
	if p.stopped {
		p.mu.Unlock()
		return context.Canceled
	}
	p.wg.Add(1)
	p.mu.Unlock()
	defer p.wg.Done()
	if err := ctx.Err(); err != nil {
		return err
	}
	if op.OperationID != "" && p.ObserveOperation != nil {
		p.ObserveOperation(link, op)
	}
	method := op.Method
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	value, err := p.answer(ctx, method, raw)
	if err != nil || result == nil {
		return err
	}
	out, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return json.Unmarshal(out, result)
}

func (p *Fixture) Call(ctx context.Context, link client.Link, method string, params, result any) error {
	return p.CallOperation(ctx, link, rpc.Operation{Method: method}, params, result)
}

func (p *Fixture) answer(ctx context.Context, method string, raw jsontext.Value) (any, error) {
	if handler := p.Handlers[method]; handler != nil {
		return handler(ctx, raw)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, lookup := range [...]func(string) (any, bool){
		catalog,
		panelReply,
		toolReply,
		managementReply,
		workspaceReply,
	} {
		if answer, ok := lookup(method); ok {
			return answer, nil
		}
	}
	switch method {
	case "thread/list", "thread/read", "dalgona/history/open", "dalgona/thread/search":
		return p.threadReply(method, raw)
	case "dalgona/history/page":
		return rpc.HistoryPage{Turns: p.Turns, PathRevision: pathRevision}, nil
	case "dalgona/history/content/read", "dalgona/request/details/read":
		return p.readChunk(raw)
	case "dalgona/history/close", "thread/unsubscribe":
		return struct {
			Status string `json:"status"`
		}{Status: "closed"}, nil
	case rpc.MethodWorkspaceOpen:
		return workspaceGrant(raw)
	}
	err := fmt.Errorf("no fixture for RPC %q", method)
	p.missing = err
	return nil, err
}

func workspaceGrant(raw jsontext.Value) (rpc.WorkspaceGrant, error) {
	var req rpc.WorkspaceOpenParams
	if err := json.Unmarshal(raw, &req); err != nil {
		return rpc.WorkspaceGrant{}, err
	}
	return rpc.WorkspaceGrant{WorkspaceID: "frame-workspace", ThreadID: req.ThreadID, RunnerID: "local", Root: "/workspace/dalgona", PathStyle: "posix", Rights: req.Rights}, nil
}

func (p *Fixture) threadReply(method string, raw jsontext.Value) (any, error) {
	var in struct {
		ThreadID string `json:"threadId"`
		Archived bool   `json:"archived"`
		Query    string `json:"query"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, err
	}
	switch method {
	case "thread/list":
		if in.Archived {
			return rpc.ThreadListResponse{Data: []rpc.Thread{{ID: "archived-1", Name: "Previous release"}}}, nil
		}
		return rpc.ThreadListResponse{Data: p.Threads}, nil
	case "dalgona/thread/search":
		var hits []rpc.ThreadSearchRow
		for _, thread := range p.Threads {
			if strings.Contains(strings.ToLower(thread.Name), strings.ToLower(in.Query)) {
				hits = append(hits, rpc.ThreadSearchRow{ThreadID: thread.ID, Name: thread.Name, Cwd: thread.Cwd, UpdatedAt: thread.UpdatedAt})
			}
		}
		return rpc.ThreadSearchResponse{Data: hits}, nil
	}
	i := slices.IndexFunc(p.Threads, func(t rpc.Thread) bool { return t.ID == in.ThreadID })
	if i < 0 {
		return nil, rpc.NativeKind(rpc.ErrorNotFound)
	}
	if method == "thread/read" {
		return rpc.ThreadReadResponse{Thread: p.Threads[i]}, nil
	}
	return rpc.HistorySnapshot{
		HistoryID: HistoryID, Thread: p.Threads[i], PathRevision: pathRevision,
		StreamID: StreamID, CutOrdinal: rpc.FormatDecimal(p.ordinal),
	}, nil
}

func (p *Fixture) readChunk(raw jsontext.Value) (rpc.ContentChunk, error) {
	var in struct {
		ContentID string `json:"contentId"`
		RequestID string `json:"requestId"`
		Offset    string `json:"offset"`
		Limit     uint64 `json:"limit"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return rpc.ContentChunk{}, err
	}
	offset, err := strconv.ParseUint(cmp.Or(in.Offset, "0"), 10, 64)
	if err != nil {
		return rpc.ContentChunk{}, err
	}
	data, ok := p.Contents[cmp.Or(in.ContentID, in.RequestID)]
	if !ok || offset > uint64(len(data)) {
		return rpc.ContentChunk{}, rpc.NativeKind(rpc.ErrorNotFound)
	}
	end := offset + min(cmp.Or(in.Limit, 256<<10), uint64(len(data))-offset)
	sum := sha256.Sum256(data)
	return rpc.ContentChunk{
		DataBase64: base64.StdEncoding.EncodeToString(data[offset:end]),
		Offset:     rpc.FormatDecimal(offset),
		Next:       rpc.FormatDecimal(end),
		Total:      rpc.FormatDecimal(uint64(len(data))),
		Digest:     hex.EncodeToString(sum[:]),
	}, nil
}

func (p *Fixture) emitAnnotations() error {
	if err := p.Notify("dalgona/sandbox/chosen", rpc.SandboxChosenNotification{
		ThreadID: ThreadID, Cause: "default", Choice: "workspace-write",
	}); err != nil {
		return err
	}
	used := 68_000
	return p.Notify("thread/tokenUsage/updated", rpc.ThreadTokenUsageUpdatedNotification{
		ThreadID: ThreadID,
		TurnID:   "turn-1",
		TokenUsage: rpc.ThreadTokenUsage{
			ModelContextWindow:     200_000,
			EstimatedContextTokens: &used,
		},
	})
}

func (p *Fixture) live() error {
	if p.owner == nil || p.hub == nil {
		return errors.New("deliver fixture events after scene setup")
	}
	return p.ctx.Err()
}

func (p *Fixture) Notify(method string, payload any) error {
	if err := p.live(); err != nil {
		return err
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	p.mu.Lock()
	link := client.Link{Endpoint: EndpointID, Generation: p.generations[EndpointID]}
	if method == rpc.MethodWorkspaceChanged || method == rpc.MethodRemoteProgress {
		p.mu.Unlock()
		p.hub.Notified(link, method, raw)
		return nil
	}
	p.ordinal++
	ord := rpc.FormatDecimal(p.ordinal)
	p.mu.Unlock()
	env, err := json.Marshal(rpc.EventParams{
		StreamID: StreamID, FirstOrdinal: ord, LastOrdinal: ord,
		ThreadID: ThreadID, Method: method, Params: raw,
	})
	if err != nil {
		return err
	}
	p.owner.Notified(link, rpc.MethodEvent, env)
	return nil
}

func (p *Fixture) Request(id, method string, payload any) error {
	if err := p.live(); err != nil {
		return err
	}
	details, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(details)
	p.mu.Lock()
	p.Contents[id] = details
	p.ordinal++
	ord := rpc.FormatDecimal(p.ordinal)
	link := client.Link{Endpoint: EndpointID, Generation: p.generations[EndpointID]}
	p.mu.Unlock()
	reqParams, err := json.Marshal(rpc.RequestParams{
		Method: method,
		Details: rpc.RequestDetails{
			RequestID: id,
			Total:     rpc.FormatDecimal(uint64(len(details))),
			Digest:    hex.EncodeToString(sum[:]),
		},
		DalgonaEvent: rpc.EventPosition{
			StreamID: StreamID,
			Ordinal:  ord,
			ThreadID: ThreadID,
		},
	})
	if err != nil {
		return err
	}
	p.wg.Go(func() {
		result, err := p.owner.Requested(p.ctx, link, rpc.MethodRequest, reqParams)
		if err == nil {
			p.recordResponse(id, result)
		}
	})
	return nil
}
