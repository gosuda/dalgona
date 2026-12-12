//go:build gui

package panel

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

const openTimeout = 30 * time.Second

var openURL = platform.OpenURL

type authGroup struct {
	key   string
	title string
	items []rpc.AuthDescriptor
}

type loginPanel struct {
	endpoint    client.EndpointID
	thread      string
	picker      endpointPicker
	filter      field
	list        pending
	targets     []rpc.AuthDescriptor
	loaded      bool
	listErr     string
	recheck     bool
	rechecked   bool
	retry       Button
	choices     []Choice
	picked      string
	signInBtn   Button
	apiKeyBtn   Button
	flowChoices []Choice
	flowName    string
	key         field
	paste       field
	flow        authFlow
	handled     bool
	begin       Button
	cancel      Button
	send        Button
	copyLink    Button
	copyCode    Button
	openLink    Button
	addSlotBtn  Button
	slotRemoves []Button
	addingSlot  bool
	logout      operation
	done        string
	orphans     []orphan
	opened      chan error
	opening     bool
	openErr     string
}

func targetKey(t rpc.AuthTarget) string {
	return t.Kind + "\x00" + t.ID + "\x00" + t.Name
}

func (l *loginPanel) open(r shell.Route) {
	orphans, picker := l.orphans, l.picker
	*l = loginPanel{endpoint: r.Thread.Endpoint, thread: r.Thread.Thread, orphans: orphans, picker: picker, opened: make(chan error, 1)}
	l.filter = newField("Filter providers", linePolicy)
	l.key = newField("API key", keyPolicy)
	l.key.secret = true
	l.paste = newField("Redirect URL or authorization code", pastePolicy)
	l.paste.secret = true
}

func (l *loginPanel) textInputFocused(gtx layout.Context) bool {
	return l.filter.focused(gtx) || l.key.focused(gtx) || l.paste.focused(gtx)
}

func (l *loginPanel) release(out *[]state.Intent) {
	l.flow.abandon(out, &l.orphans)
	l.list.release(out)
	l.logout.call.release(out)
	l.filter.clear()
	l.key.clear()
	l.paste.clear()
}

func (l *loginPanel) settle(s *scene) {
	l.orphans = settleOrphans(s, l.orphans)
}

func (l *loginPanel) reload(s *scene) {
	l.listErr = ""
	l.list.start(s, request{endpoint: l.endpoint, method: rpc.MethodAuthProviders, params: rpc.AuthProvidersParams{ThreadID: l.thread}})
}

func (l *loginPanel) settleList(s *scene) {
	v, done := l.list.settle(s)
	if !done {
		return
	}
	reply, err := decodeCall[rpc.AuthProvidersResponse](v)
	if err != nil {
		l.listErr = err.Error()
		return
	}
	l.targets, l.loaded, l.recheck = reply.Targets, true, false
}

func (l *loginPanel) chosen() (rpc.AuthDescriptor, bool) {
	at := slices.IndexFunc(l.targets, func(d rpc.AuthDescriptor) bool { return targetKey(d.Target) == l.picked })
	if at < 0 {
		return rpc.AuthDescriptor{}, false
	}
	return l.targets[at], true
}

func (l *loginPanel) local(v *state.View) bool {
	ep, _ := endpointView(v, l.endpoint)
	return ep.Kind == client.EndpointLocal
}

func (l *loginPanel) offered(v *state.View, d rpc.AuthDescriptor) []string {
	local := l.local(v)
	return slices.DeleteFunc(slices.Clone(d.Flows), func(flow string) bool {
		_, known := flowLabels[flow]
		return !known || flow == rpc.AuthFlowBrowserCallback && !local
	})
}

func signInFlowsOf(flows []string) []string {
	var out []string
	for _, flow := range flows {
		if flow != rpc.AuthFlowAPIKey {
			out = append(out, flow)
		}
	}
	return out
}

func (l *loginPanel) currentFlow(v *state.View, d rpc.AuthDescriptor) string {
	flows := l.offered(v, d)
	if slices.Contains(flows, l.flowName) {
		return l.flowName
	}
	if len(flows) > 0 {
		return flows[0]
	}
	return ""
}

func (l *loginPanel) groupedTargets() []authGroup {
	query := strings.TrimSpace(l.filter.text())
	needle := strings.ToLower(query)
	buckets := map[string][]rpc.AuthDescriptor{}
	for _, d := range l.targets {
		if !matchesAuthFilter(d, needle) {
			continue
		}
		g := descriptorGroup(d)
		buckets[g] = append(buckets[g], d)
	}
	specs := []struct{ key, title string }{
		{rpc.AuthGroupSignedIn, "Signed in"},
		{rpc.AuthGroupProviders, "Providers"},
		{rpc.AuthGroupRunners, "Runners"},
	}
	var out []authGroup
	for _, sp := range specs {
		items := buckets[sp.key]
		if len(items) == 0 {
			continue
		}
		sortAuthDescriptors(items, query)
		out = append(out, authGroup{key: sp.key, title: sp.title, items: items})
	}
	return out
}

func flattenAuthGroups(groups []authGroup) []rpc.AuthDescriptor {
	var out []rpc.AuthDescriptor
	for _, g := range groups {
		out = append(out, g.items...)
	}
	return out
}

func descriptorGroup(d rpc.AuthDescriptor) string {
	switch d.Group {
	case rpc.AuthGroupSignedIn, rpc.AuthGroupProviders, rpc.AuthGroupRunners:
		return d.Group
	}
	if d.SignedIn {
		return rpc.AuthGroupSignedIn
	}
	if d.Target.Kind == rpc.AuthKindMCP || d.Target.Kind == rpc.AuthKindReporter {
		return rpc.AuthGroupRunners
	}
	return rpc.AuthGroupProviders
}

func matchesAuthFilter(d rpc.AuthDescriptor, needle string) bool {
	if needle == "" {
		return true
	}
	if containsFold(d.DisplayName, needle) || containsFold(d.Target.ID, needle) || containsFold(d.Target.Name, needle) {
		return true
	}
	return slices.ContainsFunc(d.Aliases, func(a string) bool { return containsFold(a, needle) })
}

func containsFold(s, needle string) bool {
	return strings.Contains(strings.ToLower(s), needle)
}

func exactAuthMatch(d rpc.AuthDescriptor, query string) bool {
	if query == "" {
		return false
	}
	if strings.EqualFold(d.Target.ID, query) || strings.EqualFold(d.DisplayName, query) {
		return true
	}
	return slices.ContainsFunc(d.Aliases, func(a string) bool { return strings.EqualFold(a, query) })
}

func sortAuthDescriptors(items []rpc.AuthDescriptor, query string) {
	slices.SortStableFunc(items, func(a, b rpc.AuthDescriptor) int {
		aExact, bExact := exactAuthMatch(a, query), exactAuthMatch(b, query)
		if aExact != bExact {
			if aExact {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.Order, b.Order)
	})
}

func (l *loginPanel) layout(gtx layout.Context, s *scene) layout.Dimensions {
	l.update(gtx, s)
	groups := l.groupedTargets()
	content := l.picker.rows(s, "Endpoint", l.endpoint)
	content = append(content, l.bodyRows(gtx, s, groups)...)
	n, row := rows(content)
	return s.show(gtx, Content{Title: titles["login"], Context: EndpointContext(s.env.View, l.endpoint), Rows: n, Row: row, Wide: true})
}

func (l *loginPanel) update(gtx layout.Context, s *scene) {
	l.settle(s)
	l.endpoint = defaultEndpoint(s.env, l.endpoint)
	if id, changed := l.picker.update(gtx, s.env.View.Endpoints(), l.endpoint); changed {
		l.release(s.out)
		l.open(shell.Route{Thread: state.ThreadKey{Endpoint: id}})
	}
	if l.retry.Clicked(gtx) || !l.loaded && !l.list.running() && l.listErr == "" {
		l.reload(s)
	}
	l.settleList(s)
	l.flow.update(gtx, s)
	l.finish(s)
	l.filter.update(gtx, s.frame)
	l.pick(gtx, s, flattenAuthGroups(l.groupedTargets()))
	l.fields(gtx, s)
	l.buttons(gtx, s)
	l.links(gtx)
}

func (l *loginPanel) finish(s *scene) {
	if l.flow.uncertain && !l.rechecked {
		l.recheck, l.rechecked = true, true
		l.reload(s)
	}
	if !l.flow.ended || l.handled {
		return
	}
	l.handled = true
	d, _ := l.chosen()
	switch l.flow.status.State {
	case rpc.AuthStateSucceeded:
		l.done = "Logged in to " + d.DisplayName + "."
		l.addingSlot = false
		l.key.clear()
		l.paste.clear()
		s.announce(platform.AnnounceCompletion, l.done)
		s.env.Submit(state.RefreshEndpoint{Endpoint: l.endpoint})
		l.reload(s)
	case rpc.AuthStateCancelled, rpc.AuthStateExpired:
		l.key.clear()
		l.paste.clear()
	}
}

func (l *loginPanel) pick(gtx layout.Context, s *scene, visible []rpc.AuthDescriptor) {
	for i := range min(len(l.choices), len(visible)) {
		key := targetKey(visible[i].Target)
		if l.choices[i].Clicked(gtx) && key != l.picked {
			l.flow.abandon(s.out, &l.orphans)
			l.picked, l.flowName, l.done, l.logout.err, l.addingSlot = key, "", "", "", false
			l.key.clear()
			l.paste.clear()
		}
	}
	d, ok := l.chosen()
	if !ok {
		return
	}
	l.pickFlow(gtx, s, d)
}

func (l *loginPanel) pickFlow(gtx layout.Context, s *scene, d rpc.AuthDescriptor) {
	if l.flow.live() {
		return
	}
	offered := l.offered(s.env.View, d)
	signInFlows := signInFlowsOf(offered)
	if l.signInBtn.Clicked(gtx) && len(signInFlows) > 0 {
		l.flowName, l.key.fault = signInFlows[0], ""
	}
	if l.apiKeyBtn.Clicked(gtx) && slices.Contains(offered, rpc.AuthFlowAPIKey) {
		l.flowName = rpc.AuthFlowAPIKey
	}
	l.pickSignInSubFlow(gtx, signInFlows)
}

func (l *loginPanel) pickSignInSubFlow(gtx layout.Context, signInFlows []string) {
	for i := range min(len(l.flowChoices), len(signInFlows)) {
		if l.flowChoices[i].Clicked(gtx) {
			l.flowName = signInFlows[i]
		}
	}
}

func (l *loginPanel) fields(gtx layout.Context, s *scene) {
	key := l.key.update(gtx, s.frame)
	paste := l.paste.update(gtx, s.frame)
	if key.submit {
		l.login(s)
	}
	if paste.submit {
		l.sendPaste(s)
	}
}

func (l *loginPanel) buttons(gtx layout.Context, s *scene) {
	if l.begin.Clicked(gtx) {
		l.login(s)
	}
	if l.send.Clicked(gtx) {
		l.sendPaste(s)
	}
	if l.cancel.Clicked(gtx) && l.flow.live() {
		l.flow.abandon(s.out, &l.orphans)
		l.flow.status.State, l.handled = rpc.AuthStateCancelled, false
	}
	l.slotButtons(gtx, s)
	if l.logout.run.Clicked(gtx) && !l.logout.call.running() {
		l.signOut(s)
	}
	if _, ok := l.logout.settle(s); ok {
		d, _ := l.chosen()
		l.done = "Logged out of " + d.DisplayName + ". Models from it are no longer available; your drafts are kept."
		s.announce(platform.AnnounceCompletion, l.done)
		s.env.Submit(state.RefreshEndpoint{Endpoint: l.endpoint})
		l.reload(s)
	}
}

func (l *loginPanel) slotButtons(gtx layout.Context, s *scene) {
	d, ok := l.chosen()
	if !ok {
		return
	}
	if l.addSlotBtn.Clicked(gtx) {
		l.addingSlot = true
		l.done = ""
	}
	for i := range min(len(l.slotRemoves), len(d.Slots)) {
		if l.slotRemoves[i].Clicked(gtx) && !l.logout.call.running() {
			l.removeSlot(s, d.Slots[i])
			return
		}
	}
}

func (l *loginPanel) blocked() bool {
	return l.recheck || l.flow.start.running() || l.flow.submit.running()
}

func (l *loginPanel) login(s *scene) {
	d, ok := l.chosen()
	if !ok || l.blocked() {
		return
	}
	flow := l.currentFlow(s.env.View, d)
	if flow != rpc.AuthFlowAPIKey {
		if !l.flow.live() {
			l.start(s, d, flow)
		}
		return
	}
	key := l.key.text()
	if problem := keyProblem(key); problem != "" {
		l.key.fault = problem
		return
	}
	if l.flow.live() && l.flow.flow == rpc.AuthFlowAPIKey && l.flow.status.State == rpc.AuthStateAwaitingInput {
		l.flow.send(s, rpc.AuthResponse{Kind: rpc.AuthResponseAPIKey, Value: key})
		return
	}
	l.start(s, d, rpc.AuthFlowAPIKey)
	l.flow.key = key
}

func keyProblem(key string) string {
	if err := keyPolicy.Check(key); err != nil {
		return faultNotice(err, keyPolicy)
	}
	if textinput.VisuallyBlank(key) {
		return "Enter the API key."
	}
	return ""
}

func (l *loginPanel) start(s *scene, d rpc.AuthDescriptor, flow string) {
	l.done, l.handled, l.openErr, l.rechecked = "", false, "", false
	l.flow.begin(s, l.endpoint, d.Target, flow)
}

func (l *loginPanel) sendPaste(s *scene) {
	value := l.paste.text()
	if !l.flow.live() || l.flow.flow != rpc.AuthFlowManualCode || l.flow.id == "" || l.blocked() {
		return
	}
	if err := pastePolicy.Check(value); err != nil {
		l.paste.fault = faultNotice(err, pastePolicy)
		return
	}
	if textinput.VisuallyBlank(value) {
		l.paste.fault = "Paste the redirect URL or the authorization code."
		return
	}
	l.flow.send(s, rpc.AuthResponse{Kind: pasteKind(value), Value: value})
}

func (l *loginPanel) removeSlot(s *scene, slot rpc.AuthSlotSummary) {
	d, ok := l.chosen()
	if !ok {
		return
	}
	target := d.Target
	target.Name = cmp.Or(slot.ID, slot.Label)
	l.logoutTarget(s, target)
}

func (l *loginPanel) signOut(s *scene) {
	d, ok := l.chosen()
	if !ok {
		return
	}
	l.logoutTarget(s, d.Target)
}

func (l *loginPanel) logoutTarget(s *scene, target rpc.AuthTarget) {
	l.done = ""
	l.logout.failed = "Unable to log out: "
	l.logout.start(s, request{endpoint: l.endpoint, method: rpc.MethodAuthLogout, params: rpc.AuthTargetParams{Target: target}})
}

func (l *loginPanel) links(gtx layout.Context) {
	c := l.flow.status.Challenge
	if c == nil {
		return
	}
	link := c.AuthorizationURL
	if link == "" {
		link = c.VerificationURL
	}
	if l.copyLink.Clicked(gtx) {
		l.copied(platform.WriteText(gtx.Source, link))
	}
	if l.copyCode.Clicked(gtx) {
		l.copied(platform.WriteText(gtx.Source, c.UserCode))
	}
	if l.openLink.Clicked(gtx) && !l.opening {
		l.launch(link)
	}
	l.settleOpen()
}

func (l *loginPanel) settleOpen() {
	select {
	case err := <-l.opened:
		l.opening = false
		if err != nil {
			l.openErr = "Unable to open the link: " + err.Error() + ". Copy it into a browser instead."
		}
	default:
	}
}

func (l *loginPanel) copied(err error) {
	l.openErr = ""
	if err != nil {
		l.openErr = "Unable to copy: " + err.Error()
	}
}

func (l *loginPanel) launch(link string) {
	l.opening, l.openErr = true, ""
	results := l.opened
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), openTimeout)
		defer cancel()
		results <- openURL(ctx, link, "https", "cursor")
	}()
}
