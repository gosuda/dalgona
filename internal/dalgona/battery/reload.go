package battery

import (
	"context"
	"errors"
	"maps"
	"slices"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/tool"
	"github.com/gosuda/dalgona/internal/dalgona/discovery"
	"github.com/gosuda/dalgona/internal/dalgona/mcp"
)

var errMCPNotLoaded = errors.New("battery: MCP servers are not loaded")

func (d *Daemon) ReloadUserMCP() ([]string, error) {
	p := d.mcp.Load()
	if p == nil {
		return nil, errMCPNotLoaded
	}
	user, err := config.LoadUserMCPServers(p.home)
	if err != nil {
		return nil, err
	}
	return p.reloadUser(nativeServers(user.Servers)), nil
}

func (d *Daemon) ReconnectUserMCP(ctx context.Context, names []string) ([]string, error) {
	p := d.mcp.Load()
	if p == nil {
		return nil, errMCPNotLoaded
	}
	user, err := config.LoadUserMCPServers(p.home)
	if err != nil {
		return nil, err
	}
	return p.reconnectUser(ctx, nativeServers(user.Servers), names)
}

func (p *projects) userServers() []discovery.MCPServer {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.nativeList
}

func (p *projects) reloadUser(next []discovery.MCPServer) []string {
	cwds, ok := p.swapNativeList(next)
	if !ok {
		return nil
	}
	starts, changed := p.native.retain(next)
	for _, server := range starts {
		p.native.start(server)
	}
	restart, realigned := p.realignAll(cwds)
	if changed || realigned || len(starts) > 0 {
		p.toolEpoch.Add(1)
	}
	return restart
}

func (p *projects) reconnectUser(ctx context.Context, next []discovery.MCPServer, names []string) ([]string, error) {
	cwds, ok := p.swapNativeList(next)
	if !ok {
		return nil, nil
	}
	byName := indexDiscoveryServers(next)
	starts, changed := p.native.retain(next)
	p.startUntargeted(starts, names)
	reconnected, targetChanged, err := p.reconnectTargets(ctx, byName, names)
	if err != nil {
		return reconnected, err
	}
	_, realigned := p.realignAll(cwds)
	if changed || targetChanged || realigned || len(starts) > 0 {
		p.toolEpoch.Add(1)
	}
	return reconnected, nil
}

func indexDiscoveryServers(servers []discovery.MCPServer) map[string]discovery.MCPServer {
	byName := make(map[string]discovery.MCPServer, len(servers))
	for _, server := range servers {
		byName[server.Name] = server
	}
	return byName
}

func (p *projects) startUntargeted(starts []discovery.MCPServer, names []string) {
	for _, server := range starts {
		if !slices.Contains(names, server.Name) {
			p.native.start(server)
		}
	}
}

func (p *projects) reconnectTargets(ctx context.Context, byName map[string]discovery.MCPServer, names []string) ([]string, bool, error) {
	reconnected := make([]string, 0, len(names))
	changed := false
	for _, name := range names {
		spec, exists := byName[name]
		if !exists {
			continue
		}
		if err := ctx.Err(); err != nil {
			return reconnected, changed, err
		}
		if p.native.reconnect(ctx, spec) {
			reconnected = append(reconnected, name)
			changed = true
		}
	}
	return reconnected, changed, nil
}

func (p *projects) swapNativeList(next []discovery.MCPServer) ([]string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, false
	}
	p.nativeList = next
	return slices.Collect(maps.Keys(p.byCwd)), true
}

func (p *projects) realignAll(cwds []string) ([]string, bool) {
	var restart []string
	changed := false
	for _, cwd := range cwds {
		missing, stopped := p.realign(cwd)
		restart = append(restart, missing...)
		changed = changed || stopped
	}
	slices.Sort(restart)
	return slices.Compact(restart), changed
}

func (p *projects) realign(cwd string) ([]string, bool) {
	p.mu.Lock()
	group := p.byCwd[cwd]
	p.mu.Unlock()
	if group == nil {
		return nil, false
	}
	found, err := p.discover(cwd)
	if err != nil {
		p.log.Warn("mcp: discovery failed", "cwd", cwd, "error", err)
		return nil, false
	}
	kept := stripNative(found.MCPServers, p.userServers())
	home, workspace := splitWorkspace(kept)
	allowed := home
	p.mu.Lock()
	if p.workspaceAllowed(cwd, workspace) {
		allowed = kept
	}
	p.mu.Unlock()
	missing, stopped := group.retain(allowed)
	names := make([]string, 0, len(missing))
	for _, server := range missing {
		names = append(names, server.Name)
	}
	return names, stopped
}

func (s *servers) retain(wanted []discovery.MCPServer) ([]discovery.MCPServer, bool) {
	digests := make(map[string]string, len(wanted))
	for _, server := range wanted {
		digests[server.Name] = configDigest(server)
	}
	stopped := false
	for _, run := range s.pending() {
		if digests[run.spec.Name] != configDigest(run.spec) {
			s.stop(run)
			stopped = true
		}
	}
	return slices.DeleteFunc(slices.Clone(wanted), s.running), stopped
}

func (s *servers) running(server discovery.MCPServer) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.runs[server.Name]
	return ok
}

func (s *servers) stop(run *serverRun) {
	s.mu.Lock()
	if s.runs[run.spec.Name] != run {
		s.mu.Unlock()
		return
	}
	delete(s.runs, run.spec.Name)
	s.order = slices.DeleteFunc(s.order, func(name string) bool { return name == run.spec.Name })
	s.mu.Unlock()
	run.cancel()
	<-run.done
	s.discard(s.takeClient(run))
}

type reconnectPlan struct {
	run        *serverRun
	ctx        context.Context
	cancel     context.CancelFunc
	liveClient *mcp.Client
	replaced   *serverRun
}

func (s *servers) reconnect(ctx context.Context, spec discovery.MCPServer) bool {
	if !s.settleExistingForReconnect(ctx, spec.Name) {
		return false
	}
	plan, ok := s.installReconnectRun(spec)
	if !ok {
		return false
	}
	defer close(plan.run.done)
	defer plan.cancel()
	if plan.replaced != nil {
		s.stopDetached(plan.replaced)
	}
	stopWatch := context.AfterFunc(ctx, plan.cancel)
	defer stopWatch()
	var client *mcp.Client
	var tools []tool.Tool
	var err error
	if plan.liveClient != nil {
		client, tools, err = reconnectClient(plan.ctx, plan.liveClient, spec, s.creds)
	} else {
		client, tools, err = connect(plan.ctx, spec, s.creds)
	}
	s.discard(s.settle(plan.run, client, tools, err))
	return true
}

func (s *servers) settleExistingForReconnect(ctx context.Context, name string) bool {
	s.mu.Lock()
	existing := s.runs[name]
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return false
	}
	if existing == nil {
		return true
	}
	select {
	case <-existing.done:
		return true
	default:
		existing.cancel()
	}
	select {
	case <-existing.done:
		return true
	case <-ctx.Done():
		return false
	case <-s.life.Done():
		return false
	}
}

func (s *servers) installReconnectRun(spec discovery.MCPServer) (reconnectPlan, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return reconnectPlan{}, false
	}
	var liveClient *mcp.Client
	var replaced *serverRun
	if existing := s.runs[spec.Name]; existing != nil {
		if configDigest(existing.spec) == configDigest(spec) && existing.client != nil {
			liveClient = existing.client
			existing.client = nil
		} else {
			replaced = existing
		}
	}
	runCtx, cancel := context.WithCancel(s.life)
	run := &serverRun{
		spec:   spec,
		state:  serverState{Status: "starting"},
		cancel: cancel,
		done:   make(chan struct{}),
	}
	if !slices.Contains(s.order, spec.Name) {
		s.order = append(s.order, spec.Name)
	}
	s.runs[spec.Name] = run
	return reconnectPlan{
		run:        run,
		ctx:        runCtx,
		cancel:     cancel,
		liveClient: liveClient,
		replaced:   replaced,
	}, true
}

func (s *servers) stopDetached(run *serverRun) {
	run.cancel()
	<-run.done
	s.discard(s.takeClient(run))
}

func reconnectClient(ctx context.Context, client *mcp.Client, spec discovery.MCPServer, creds mcpAuth) (*mcp.Client, []tool.Tool, error) {
	if spec.OAuth && mcp.AuthStatus(creds.options(spec)) != mcp.AuthOAuth {
		_ = client.Close()
		return nil, nil, &mcp.LoginRequiredError{Name: spec.Name}
	}
	rctx, cancel := context.WithTimeout(ctx, mcpStartTimeout)
	defer cancel()
	if err := client.Reconnect(rctx); err != nil {
		_ = client.Close()
		return nil, nil, err
	}
	tools, err := client.Tools(rctx)
	if err != nil {
		return nil, nil, errors.Join(err, client.Close())
	}
	return client, tools, nil
}
