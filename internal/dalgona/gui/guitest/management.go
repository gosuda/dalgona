//go:build gui

package guitest

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/manage"
)

func (p *Fixture) Endpoints() []client.EndpointStatus {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.Statuses)
}

func (p *Fixture) Connect(id client.EndpointID) error {
	return p.Phase(id, client.PhaseConnected)
}

func (p *Fixture) Disconnect(id client.EndpointID) error {
	return p.Phase(id, client.PhaseOffline)
}

func (p *Fixture) Phase(id client.EndpointID, phase client.Phase) error {
	if err := p.live(); err != nil {
		return err
	}
	p.mu.Lock()
	i := slices.IndexFunc(p.Statuses, func(s client.EndpointStatus) bool { return s.ID == id })
	if i < 0 {
		p.mu.Unlock()
		return fmt.Errorf("unknown fixture endpoint %q", id)
	}
	if phase == client.PhaseConnected {
		p.generations[id]++
	}
	p.Statuses[i].Phase = phase
	link := client.Link{Endpoint: id, Generation: p.generations[id]}
	p.mu.Unlock()
	p.owner.PhaseChanged(client.PhaseChange{
		Link: link, Phase: phase, Native: rpc.NativeSession{StreamID: StreamID}, Capabilities: p.Capabilities,
	})
	return nil
}

func (p *Fixture) Attach(client.EndpointID) (func(), error) {
	p.mu.Lock()
	p.attachments++
	p.mu.Unlock()
	return func() {
		p.mu.Lock()
		p.attachments--
		p.mu.Unlock()
	}, nil
}

func (p *Fixture) Remote(name string) (client.RemoteSpec, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	spec, ok := p.Remotes[name]
	if !ok {
		return client.RemoteSpec{}, fmt.Errorf("remote %q is not configured", name)
	}
	return spec, nil
}

func (p *Fixture) SaveRemote(name string, spec client.RemoteSpec) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	kind := client.EndpointBox
	if spec.Kind == client.RemoteDaemon {
		kind = client.EndpointDaemon
	}
	id := client.EndpointID(name)
	i := slices.IndexFunc(p.Statuses, func(s client.EndpointStatus) bool { return s.ID == id })
	if i < 0 {
		p.Statuses = append(p.Statuses, client.EndpointStatus{ID: id, Label: name, Kind: kind})
	} else {
		p.Statuses[i].Kind = kind
	}
	p.Remotes[name] = spec
	return nil
}

func (p *Fixture) Daemon(_ context.Context, id client.EndpointID) (client.Info, error) {
	if id != EndpointID {
		return client.Info{}, rpc.NativeKind(rpc.ErrorUnavailable)
	}
	return client.Info{Version: "1.0", Build: "desktop-fixture", PID: 24, StartedAt: time.Unix(BaseUnix-3600, 0).UTC()}, nil
}

func (p *Fixture) Restart(context.Context, client.EndpointID, client.Info) error {
	return rpc.NativeKind(rpc.ErrorUnavailable)
}

func (p *Fixture) CloudUp(context.Context, client.CloudUpRequest) (client.CloudBox, error) {
	return client.CloudBox{}, rpc.NativeKind(rpc.ErrorUnavailable)
}

func (p *Fixture) CloudPull(context.Context, client.CloudPullRequest) (bool, error) {
	return false, rpc.NativeKind(rpc.ErrorUnavailable)
}

func (p *Fixture) CloudDown(context.Context, client.CloudDownRequest) error {
	return rpc.NativeKind(rpc.ErrorUnavailable)
}

func (p *Fixture) Diagnose(_ context.Context, id client.EndpointID, online bool) ([]manage.DiagnosticRow, error) {
	if id != EndpointID {
		return nil, rpc.NativeKind(rpc.ErrorUnavailable)
	}
	rows := []manage.DiagnosticRow{{Status: "ok", Check: "Desktop", Detail: "Bundled fonts loaded"}}
	if online {
		rows = append(rows, manage.DiagnosticRow{Status: "skip", Check: "Network", Detail: "Offline fixture"})
	}
	return rows, nil
}

func managementReply(method string) (any, bool) {
	switch method {
	case rpc.MethodRemoteStatus:
		return rpc.RemoteStatusResult{LedgerRevision: "ledger-1", Runners: []rpc.RemoteRunner{{Name: "builder", Service: "e2b", Available: true}}}, true
	case rpc.MethodMCPConfigRead:
		return rpc.MCPConfigInventory{Version: "v1", Servers: []rpc.MCPServer{{
			Name: "workspace", Source: "user", Editable: true, Effective: true,
			Config: rpc.MCPConfig{Kind: rpc.MCPKindStdio, Command: "workspace-mcp"},
		}}}, true
	case rpc.MethodMCPStatusList:
		return rpc.MCPStatusListResult{ConfigVersion: "v1", Data: []rpc.MCPServerRuntime{{Name: "workspace", Source: "user", RuntimeStatus: "connected"}}}, true
	case rpc.MethodFailuresList:
		return rpc.FailuresListResult{Records: []rpc.FailureSummary{{ID: "failure-1", Time: "2026-09-20T11:00:00Z", Class: "tool_error", Tool: "shell", ContentFree: true}}}, true
	case rpc.MethodReportingRead:
		return rpc.ReportingState{Method: "gh", Available: true, ConsentText: "Send masked failure excerpts.", TextHash: "consent-1", Authorization: "ready"}, true
	}
	return nil, false
}

func workspaceReply(method string) (any, bool) {
	switch method {
	case rpc.MethodWorkspaceClose:
		return rpc.WorkspaceCloseResult{Status: "closed"}, true
	case rpc.MethodWorkspaceList:
		return rpc.WorkspaceListResult{DirectoryRevision: "dir-1", Entries: []rpc.WorkspaceFileMetadata{{Name: "internal", Kind: "directory", Revision: "dir-2", Readable: true}}}, true
	case rpc.MethodWorkspaceStat:
		return rpc.WorkspaceFileMetadata{Kind: "directory", Readable: true, Revision: "dir-1"}, true
	case rpc.MethodWorkspaceWatch:
		return rpc.WorkspaceWatchResult{WatchID: "watch-1"}, true
	case rpc.MethodWorkspaceUnwatch:
		return nil, true
	case rpc.MethodTerminalList:
		return rpc.TerminalListResult{Terminals: []rpc.TerminalListing{{Identity: rpc.TerminalIdentity{TerminalID: "term-1"}, Status: rpc.TerminalStatus{State: "running"}}}}, true
	}
	return nil, false
}
