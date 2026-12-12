//go:build gui

package panel

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"

	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const (
	keyApproval           = "approval"
	keySandboxMode        = "sandbox.mode"
	keySandboxRoots       = "sandbox.writable_roots"
	keySandboxNetwork     = "sandbox.network"
	keySandboxUnavailable = "sandbox.on_unavailable"
	keyToolMode           = "tool_mode"
	keyEditStyle          = "edit_style"
	keyShellEnv           = "shell_env"
	keyUsageReservePct    = "usage_reserve_pct"
	keyVerbosity          = "verbosity"
	keyTheme              = "theme"
	keyIcons              = "icons"
	keyStatusHide         = "statusHide"
	keyEditReview         = "editReview"
	keyMemoryEnabled      = "memory.enabled"
	keyLSPEnabled         = "lsp.enabled"
	keyNotifications      = "notifications"
	hiddenModel           = "model"
	reserveStep           = 5
	reserveMin            = 0
	reserveMax            = 100
)

type settingKind uint8

const (
	kindEnum settingKind = iota
	kindRoots
	kindPercent
	kindStatusHide
	kindBool
)

type settingSpec struct {
	kind        settingKind
	legend      string
	description string
	problem     string
}

var settingWords = map[string]string{
	"ask": "Ask", "auto": "Auto", "yolo": "Yolo",
	"read-only": "Read-only", "workspace-write": "Workspace write", "off": "Off",
	"allow": "Allow", "deny": "Deny",
	"adaptive": "Adaptive", "prompt-each": "Prompt each", "fail": "Fail",
	"normal": "Normal", "eval-first": "Eval first", "eval-only": "Eval only",
	"anchor": "Anchor", "magic": "Magic", "hashline": "Hashline",
	"snapshot": "Snapshot", "inherit": "Inherit",
	"low": "Low", "medium": "Medium", "high": "High",
	"auto-soft": "Auto soft", "day": "Day", "soft-day": "Soft day", "night": "Night", "soft-night": "Soft night",
	"unicode": "Unicode", "nerd": "Nerd",
	"effort": "Effort", "approval": "Approval", "sandbox": "Sandbox", "folder": "Folder", "queue": "Queue", "cost": "Cost",
	"context": "Context", "mark": "Product mark",
}

var settingSpecs = map[string]settingSpec{
	keyApproval:           {kind: kindEnum, legend: "Approval", problem: "Choose a policy for approvals."},
	keySandboxMode:        {kind: kindEnum, legend: "Sandbox mode", problem: "Choose a sandbox mode."},
	keySandboxRoots:       {kind: kindRoots, legend: "Additional writable roots"},
	keySandboxNetwork:     {kind: kindEnum, legend: "Sandbox network", problem: "Choose a sandbox network policy."},
	keySandboxUnavailable: {kind: kindEnum, legend: "When sandbox is unavailable", problem: "Choose how to handle an unavailable sandbox."},
	keyToolMode:           {kind: kindEnum, legend: "Tool mode", problem: "Choose a tool mode."},
	keyEditStyle:          {kind: kindEnum, legend: "Edit style", problem: "Choose an edit style."},
	keyShellEnv:           {kind: kindEnum, legend: "Shell environment", problem: "Choose a shell environment mode."},
	keyUsageReservePct:    {kind: kindPercent, legend: "Usage reserve (%)", description: "Percentage of quota reserved before fallback (0 to 100).", problem: "Usage reserve must be an integer between 0 and 100."},
	keyVerbosity:          {kind: kindEnum, legend: "Verbosity", problem: "Choose a level of detail."},
	keyTheme:              {kind: kindEnum, legend: "Theme", problem: "Choose a theme."},
	keyIcons:              {kind: kindEnum, legend: "Icons", problem: "Choose an icon style."},
	keyStatusHide:         {kind: kindStatusHide, legend: "Hidden status items"},
	keyEditReview:         {kind: kindBool, legend: "Review edits", description: "Sends each edit's masked diff to the decider model."},
	keyMemoryEnabled:      {kind: kindBool, legend: "Memory", description: "Remembers facts and preferences across threads."},
	keyLSPEnabled:         {kind: kindBool, legend: "LSP diagnostics", description: "Collects language server diagnostics for edited files."},
	keyNotifications:      {kind: kindBool, legend: "Notifications", description: "Sends desktop notifications when a turn finishes or needs attention."},
}

type wireSetting struct {
	Key     string           `json:"key"`
	Value   jsontext.Value   `json:"value"`
	Options []jsontext.Value `json:"options"`
}

type settingsReply struct {
	Settings []wireSetting `json:"settings"`
}

type settingsDraft struct {
	enums         map[string]string
	writableRoots []string
	reservePct    int
	statusHide    []string
	bools         map[string]bool
}

type settingsPanel struct {
	notifications shell.Widget
	endpoint      client.EndpointID
	picker        endpointPicker
	read          pending
	loaded        bool
	readErr       string
	retry         Button
	order         []string
	options       map[string][]string
	saved         settingsDraft
	draft         settingsDraft
	enumChoices   map[string][]Choice
	roots         field
	reserveField  field
	reserveDec    Button
	reserveInc    Button
	hide          []Check
	bools         map[string]*Check
	links         [3]Button
	op            operation
}

func (p *settingsPanel) open(r shell.Route) {
	*p = settingsPanel{
		notifications: p.notifications,
		picker:        p.picker,
		endpoint:      r.Thread.Endpoint,
		reserveField:  newField(settingSpecs[keyUsageReservePct].legend, linePolicy),
	}
}

func (p *settingsPanel) release(out *[]state.Intent) {
	p.read.release(out)
	p.op.call.release(out)
}

func (p *settingsPanel) textInputFocused(gtx layout.Context) bool {
	return p.roots.focused(gtx) || p.reserveField.focused(gtx)
}

func wordFor(value string) string {
	if w, ok := settingWords[value]; ok {
		return w
	}
	return value
}

func parseReservePct(text string) (int, error) {
	pct, err := strconv.Atoi(strings.TrimSpace(text))
	if err != nil || pct < reserveMin || pct > reserveMax {
		return 0, errors.New(settingSpecs[keyUsageReservePct].problem)
	}
	return pct, nil
}

type parsedSettings struct {
	draft       settingsDraft
	options     map[string][]string
	order       []string
	reserveText string
}

func parseSettings(reply settingsReply) parsedSettings {
	draft := settingsDraft{enums: map[string]string{}, reservePct: -1, bools: map[string]bool{}}
	options := map[string][]string{}
	order := make([]string, 0, len(reply.Settings))
	var reserveText string
	for _, s := range reply.Settings {
		spec, ok := settingSpecs[s.Key]
		if !ok {
			continue
		}
		order = append(order, s.Key)
		if text, hasReserve := parseSetting(s, spec.kind, &draft, options); hasReserve {
			reserveText = text
		}
	}
	return parsedSettings{draft: draft, options: options, order: order, reserveText: reserveText}
}

func parseSetting(s wireSetting, kind settingKind, draft *settingsDraft, options map[string][]string) (string, bool) {
	switch kind {
	case kindEnum:
		var text string
		_ = json.Unmarshal(s.Value, &text)
		draft.enums[s.Key] = text
		options[s.Key] = stringOptions(s.Options)
	case kindRoots:
		_ = json.Unmarshal(s.Value, &draft.writableRoots)
	case kindPercent:
		var pct int
		if json.Unmarshal(s.Value, &pct) == nil && pct >= reserveMin && pct <= reserveMax {
			draft.reservePct = pct
		}
		return strings.TrimSpace(string(s.Value)), true
	case kindStatusHide:
		var list []string
		_ = json.Unmarshal(s.Value, &list)
		draft.statusHide = slices.DeleteFunc(list, func(v string) bool { return v == hiddenModel })
		options[s.Key] = stringOptions(s.Options)
	case kindBool:
		var flag bool
		_ = json.Unmarshal(s.Value, &flag)
		draft.bools[s.Key] = flag
	}
	return "", false
}

func stringOptions(raw []jsontext.Value) []string {
	out := make([]string, 0, len(raw))
	for _, r := range raw {
		var v string
		if json.Unmarshal(r, &v) == nil && v != hiddenModel {
			out = append(out, v)
		}
	}
	return out
}

func (d settingsDraft) clone() settingsDraft {
	return settingsDraft{
		enums:         maps.Clone(d.enums),
		writableRoots: slices.Clone(d.writableRoots),
		reservePct:    d.reservePct,
		statusHide:    slices.Clone(d.statusHide),
		bools:         maps.Clone(d.bools),
	}
}

func (p *settingsPanel) settleRead(s *scene) {
	v, done := p.read.settle(s)
	if !done {
		return
	}
	reply, err := decodeCall[settingsReply](v)
	if err != nil {
		p.readErr = err.Error()
		return
	}
	parsed := parseSettings(reply)
	p.saved, p.options, p.order = parsed.draft, parsed.options, parsed.order
	p.draft, p.loaded = p.saved.clone(), true
	if slices.Contains(p.order, keySandboxRoots) {
		p.roots = newField(settingSpecs[keySandboxRoots].legend, linePolicy)
		if e := p.roots.ensure(); e != nil && len(p.draft.writableRoots) > 0 {
			_ = e.SetDraft(textinput.Draft{Text: strings.Join(p.draft.writableRoots, ", ")})
		}
	}
	if e := p.reserveField.ensure(); e != nil {
		_ = e.SetDraft(textinput.Draft{Text: parsed.reserveText})
	}
	p.reserveField.fault = ""
}

func (p *settingsPanel) problem() string {
	for _, key := range p.order {
		spec := settingSpecs[key]
		switch spec.kind {
		case kindEnum:
			if !slices.Contains(p.options[key], p.draft.enums[key]) {
				return spec.problem
			}
		case kindPercent:
			if _, err := parseReservePct(p.reserveField.text()); err != nil {
				p.reserveField.fault = spec.problem
				return spec.problem
			}
		case kindRoots, kindStatusHide, kindBool:
		}
	}
	return ""
}

func sameItems(a, b []string) bool {
	return slices.Equal(slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b)))
}

func splitRoots(raw string) []string {
	var out []string
	for part := range strings.SplitSeq(raw, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func (p *settingsPanel) edits() []settingEdit {
	var out []settingEdit
	for _, key := range p.order {
		if edit, changed := p.editFor(key, settingSpecs[key].kind); changed {
			out = append(out, edit)
		}
	}
	return out
}

func scalarEdit[T comparable](key string, saved, draft T) (settingEdit, bool) {
	if draft == saved {
		return settingEdit{}, false
	}
	return replaceEdit(key, draft), true
}

func (p *settingsPanel) editFor(key string, kind settingKind) (settingEdit, bool) {
	switch kind {
	case kindEnum:
		return scalarEdit(key, p.saved.enums[key], p.draft.enums[key])
	case kindRoots:
		if !slices.Equal(p.draft.writableRoots, p.saved.writableRoots) {
			roots := slices.Clone(p.draft.writableRoots)
			if roots == nil {
				roots = []string{}
			}
			return replaceEdit(key, roots), true
		}
	case kindPercent:
		return scalarEdit(key, p.saved.reservePct, p.draft.reservePct)
	case kindStatusHide:
		if !sameItems(p.draft.statusHide, p.saved.statusHide) {
			return replaceEdit(key, slices.Clone(p.draft.statusHide)), true
		}
	case kindBool:
		return scalarEdit(key, p.saved.bools[key], p.draft.bools[key])
	}
	return settingEdit{}, false
}

func (p *settingsPanel) save(s *scene) {
	if problem := p.problem(); problem != "" {
		p.op.err = problem
		return
	}
	edits := p.edits()
	if len(edits) == 0 {
		s.close()
		return
	}
	p.op.failed = "Unable to save the settings: "
	p.op.start(s, request{endpoint: p.endpoint, method: "config/batchWrite", params: batchWrite{Edits: edits}})
}

func (p *settingsPanel) chooseEnum(gtx layout.Context, key string) {
	choices := p.enumChoices[key]
	for i, value := range p.options[key] {
		if i < len(choices) && choices[i].Clicked(gtx) {
			p.draft.enums[key], p.op.err = value, ""
		}
	}
}

func (p *settingsPanel) chooseStatusHide(gtx layout.Context) {
	items := p.options[keyStatusHide]
	for i := range min(len(p.hide), len(items)) {
		if p.hide[i].Clicked(gtx) {
			p.draft.statusHide, p.op.err = toggled(p.draft.statusHide, items[i]), ""
		}
	}
}

func (p *settingsPanel) choose(gtx layout.Context, s *scene) {
	for _, key := range p.order {
		switch settingSpecs[key].kind {
		case kindEnum:
			p.chooseEnum(gtx, key)
		case kindRoots:
			if ev := p.roots.update(gtx, s.frame); ev.changed {
				p.draft.writableRoots, p.op.err = splitRoots(p.roots.text()), ""
			}
		case kindPercent:
			p.chooseReserve(gtx, s)
		case kindStatusHide:
			p.chooseStatusHide(gtx)
		case kindBool:
			p.chooseBool(gtx, key)
		}
	}
	p.follow(gtx, s)
}

func (p *settingsPanel) chooseReserve(gtx layout.Context, s *scene) {
	ev := p.reserveField.update(gtx, s.frame)
	if ev.changed {
		p.op.err = ""
		if pct, err := parseReservePct(p.reserveField.text()); err == nil {
			p.draft.reservePct = pct
		}
	}
	if p.reserveDec.Clicked(gtx) {
		p.stepReserve(-reserveStep)
	}
	if p.reserveInc.Clicked(gtx) {
		p.stepReserve(reserveStep)
	}
}

func (p *settingsPanel) stepReserve(delta int) {
	base, err := parseReservePct(p.reserveField.text())
	if err != nil {
		base = max(reserveMin, p.saved.reservePct)
	}
	next := max(reserveMin, min(reserveMax, base+delta))
	p.draft.reservePct = next
	p.reserveField.fault = ""
	p.op.err = ""
	if e := p.reserveField.ensure(); e != nil {
		_ = e.SetDraft(textinput.Draft{Text: strconv.Itoa(next)})
	}
}

func (p *settingsPanel) chooseBool(gtx layout.Context, key string) {
	if c := p.boolCheck(key); c.Clicked(gtx) {
		p.draft.bools[key], p.op.err = !p.draft.bools[key], ""
	}
}

func (p *settingsPanel) boolCheck(key string) *Check {
	if p.bools == nil {
		p.bools = map[string]*Check{}
	}
	if p.bools[key] == nil {
		p.bools[key] = &Check{}
	}
	return p.bools[key]
}

func (p *settingsPanel) follow(gtx layout.Context, s *scene) {
	panels := [...]string{"remote", "mcp", "failures"}
	for i := range p.links {
		if p.links[i].Clicked(gtx) {
			s.env.Open(shell.Route{Panel: panels[i]})
		}
	}
}

func toggled(items []string, item string) []string {
	if at := slices.Index(items, item); at >= 0 {
		return slices.Delete(slices.Clone(items), at, at+1)
	}
	return append(slices.Clone(items), item)
}

func (p *settingsPanel) update(gtx layout.Context, s *scene) {
	p.endpoint = defaultEndpoint(s.env, p.endpoint)
	if id, changed := p.picker.update(gtx, s.env.View.Endpoints(), p.endpoint); changed {
		p.release(s.out)
		*p = settingsPanel{
			notifications: p.notifications,
			picker:        p.picker,
			endpoint:      id,
			reserveField:  newField(settingSpecs[keyUsageReservePct].legend, linePolicy),
		}
	}
	p.load(gtx, s)
	if p.loaded {
		p.choose(gtx, s)
	}
	if p.op.run.Clicked(gtx) && p.loaded && !p.op.call.running() {
		p.save(s)
	}
	if _, ok := p.op.settle(s); ok {
		s.env.Submit(state.RefreshEndpoint{Endpoint: p.endpoint})
		s.announce(platform.AnnounceCompletion, "Settings saved")
		s.close()
	}
}

func (p *settingsPanel) load(gtx layout.Context, s *scene) {
	if p.retry.Clicked(gtx) || !p.loaded && !p.read.running() && p.readErr == "" {
		p.readErr = ""
		p.read.start(s, request{endpoint: p.endpoint, method: "dalgona/settings/read", params: struct{}{}})
	}
	p.settleRead(s)
}

func (p *settingsPanel) layout(gtx layout.Context, s *scene) layout.Dimensions {
	p.update(gtx, s)
	content := p.picker.rows(s, "Endpoint", p.endpoint)
	content = append(content, p.body(s)...)
	content = append(content, p.op.status(s, "Saving the settings")...)
	content = append(content, p.linkRows(s)...)
	if p.notifications != nil {
		content = append(content, func(gtx layout.Context) layout.Dimensions { return p.notifications.Layout(gtx, s.env) })
	}
	p.op.run.Disabled = !p.loaded
	n, row := rows(content)
	return s.show(gtx, Content{
		Title: titles["settings"], Context: EndpointContext(s.env.View, p.endpoint), Rows: n, Row: row, Dismiss: "Cancel",
		Actions: []layout.Widget{p.op.button(s, "Save", "Saving", Point)},
	})
}

func (p *settingsPanel) body(s *scene) []layout.Widget {
	switch {
	case p.readErr != "":
		return []layout.Widget{
			s.alert("Unable to read the settings: " + p.readErr),
			func(gtx layout.Context) layout.Dimensions {
				return p.retry.Layout(gtx, s.frame, s.env, "Try again", Secondary)
			},
		}
	case !p.loaded:
		return []layout.Widget{s.note("Loading settings…")}
	}
	var out []layout.Widget
	featuresLegend := false
	policyNoted := false
	for _, key := range p.order {
		spec := settingSpecs[key]
		if spec.kind == kindBool && !featuresLegend {
			out = append(out, s.legend("Features"))
			featuresLegend = true
		}
		out = append(out, p.settingRows(s, key, spec)...)
		if !policyNoted && p.threadPolicyChanged(key) {
			out = append(out, s.note("Open threads keep their existing approval and sandbox."))
			policyNoted = true
		}
	}
	return out
}

func (p *settingsPanel) threadPolicyChanged(key string) bool {
	switch key {
	case keyApproval, keySandboxMode, keySandboxNetwork, keySandboxUnavailable:
		return p.draft.enums[key] != p.saved.enums[key]
	case keySandboxRoots:
		return !slices.Equal(p.draft.writableRoots, p.saved.writableRoots)
	}
	return false
}

func (p *settingsPanel) settingRows(s *scene, key string, spec settingSpec) []layout.Widget {
	switch spec.kind {
	case kindEnum:
		return p.enumRows(s, key, spec.legend)
	case kindRoots:
		return []layout.Widget{func(gtx layout.Context) layout.Dimensions { return p.roots.layout(gtx, s) }}
	case kindPercent:
		return p.reserveRows(s, spec)
	case kindStatusHide:
		return p.hideRows(s)
	case kindBool:
		check := p.boolCheck(key)
		opt := Option{Label: spec.legend, Selected: p.draft.bools[key], Description: spec.description}
		return []layout.Widget{func(gtx layout.Context) layout.Dimensions { return check.Layout(gtx, s.frame, s.env, opt) }}
	}
	return nil
}

func (p *settingsPanel) reserveRows(s *scene, spec settingSpec) []layout.Widget {
	return []layout.Widget{
		func(gtx layout.Context) layout.Dimensions { return p.reserveField.layout(gtx, s) },
		func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return p.reserveDec.Layout(gtx, s.frame, s.env, "-", Secondary)
				}),
				layout.Rigid(layout.Spacer{Width: dpUnit(theme.Space2)}.Layout),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return p.reserveInc.Layout(gtx, s.frame, s.env, "+", Secondary)
				}),
				layout.Rigid(layout.Spacer{Width: dpUnit(theme.Space3)}.Layout),
				layout.Flexed(1, s.note(spec.description)),
			)
		},
	}
}

func (p *settingsPanel) enumRows(s *scene, key, legend string) []layout.Widget {
	if p.enumChoices == nil {
		p.enumChoices = map[string][]Choice{}
	}
	values := p.options[key]
	for len(p.enumChoices[key]) < len(values) {
		p.enumChoices[key] = append(p.enumChoices[key], Choice{})
	}
	choices := p.enumChoices[key]
	out := []layout.Widget{s.legend(legend)}
	for i, value := range values {
		o := Option{Label: wordFor(value), Selected: p.draft.enums[key] == value}
		out = append(out, func(gtx layout.Context) layout.Dimensions { return choices[i].Layout(gtx, s.frame, s.env, o) })
	}
	return out
}

func (p *settingsPanel) hideRows(s *scene) []layout.Widget {
	items := p.options[keyStatusHide]
	for len(p.hide) < len(items) {
		p.hide = append(p.hide, Check{})
	}
	out := []layout.Widget{s.legend("Hidden status items")}
	for i, item := range items {
		o := Option{Label: wordFor(item), Selected: slices.Contains(p.draft.statusHide, item)}
		out = append(out, func(gtx layout.Context) layout.Dimensions { return p.hide[i].Layout(gtx, s.frame, s.env, o) })
	}
	return out
}

func (p *settingsPanel) linkRows(s *scene) []layout.Widget {
	labels := [...]string{"Endpoints", "MCP servers", "Failure reporting"}
	out := []layout.Widget{s.legend("More settings")}
	for i, label := range labels {
		out = append(out, func(gtx layout.Context) layout.Dimensions {
			return p.links[i].Layout(gtx, s.frame, s.env, label, Secondary)
		})
	}
	return out
}
