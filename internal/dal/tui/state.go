package tui

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	"image"
	"time"

	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
	"github.com/yuin/goldmark"

	"github.com/gosuda/dalgona/internal/dal/diagram"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

const (
	stateIdle             = "idle"
	stateRunning          = "running"
	stateAwaitingApproval = "awaiting approval"
	stateInterrupted      = "interrupted"
	stateFailed           = "failed"
	stateDisconnected     = "disconnected"
)

type hintState struct {
	text    string
	id      int
	pending string
}

type hintExpiredMsg struct {
	id int
}

func (m *model) setHint(text, pending string) tea.Cmd {
	m.hint.id++
	m.hint.text, m.hint.pending = text, pending
	id := m.hint.id
	return m.conn.link.scope(tea.Tick(hintWindow, func(time.Time) tea.Msg { return hintExpiredMsg{id: id} }))
}

func (m *model) clearHint() {
	m.hint.id++
	m.hint.text, m.hint.pending = "", ""
}

type caller interface {
	Call(context.Context, string, any, any) error
}

type model struct {
	mouseEnabled   bool
	mousePending   mouseChoice
	pendingDecider *deciderState
	conn           connInfo
	thread         threadInfo
	live           liveState
	input          inputState
	screen         screenState
	out            outState
	watchdog       uiWatchdog
	notice         string
	noticeAction   string
	noticeError    bool
	noticeRetry    bool
	noticePrinted  bool
	noticeN        int
	hint           hintState
	queue          []followup
	leaving        bool
	quitting       bool
	suspending     bool
	approvals      []approval
	list           *listPanel
	confirm        *confirmation
	login          *loginPanel
	deciderLogin   string
	help           *helpPanel
	info           *infoPanel
	machines       *machinePanel
	matchSeq       int
	listSeq        int
	review         *reviewState
	settings       *settingsPanel
	saving         *settingsPanel
	prefs          map[string]string
	prefsSeq       uint64
	pending        *pendingResume
}

const pendingResumeLimit = 4096

type pendingResume struct {
	target string
	seq    int
	failed bool
	held   []notificationMsg
}

type connInfo struct {
	client         caller
	link           Link
	machine        string
	machinePhase   string
	threadOpen     bool
	startup        startupPhase
	loginHandled   bool
	foreground     bool
	remote         string
	opts           Options
	done           <-chan struct{}
	resumeSlot     chan struct{}
	clock          func() time.Time
	product        string
	version        string
	platformFamily string
	lost           string
	sandboxCaps    *rpc.SandboxCapabilities
}

type threadInfo struct {
	id               string
	parentID         string
	parentTitle      string
	titles           map[string]string
	cwd              string
	turnID           string
	state            string
	seq              uint64
	completedTurns   map[string]struct{}
	title            string
	modelName        string
	approvalMode     string
	sandbox          string
	sandboxMasked    bool
	sandboxForcedOff bool
	effectiveSandbox *rpc.EffectiveSandbox
	sandboxFallback  *rpc.SandboxFallback
	turnStartedAt    time.Time
	turnSent         bool
	interruptPending bool
	lastTurnStatus   string
	effort           string
	turnEffort       *string
	turnEffortAuto   bool
	turnRevision     uint64
	usage            rpc.ThreadTokenUsage
	levels           map[string][]string
	inputModalities  map[string][]string
	models           []rpc.Model
	candy            candyState
	candyFails       int
	candyLastTurn    string
	turnHasVerify    bool
	turnFailed       bool
	compacted        bool
}

type liveState struct {
	items      []liveItem
	byID       map[string]int
	deltas     *deltaDecoder
	plan       []rpc.TurnPlanStep
	retryUntil time.Time
	asks       map[string]askRecord
	planN      int
	planTurn   string
	patches    map[patchKey][]rpc.FileChange
	subagents  subagentDock
	agentsTab  agentsViewTab
	topology   *rpc.TopologyReadResult
	resolved   map[requestKey]struct{}
	caughtUp   string
}

type suspendedDraft struct {
	editor
	list *listPanel
}

type inputState struct {
	composer      editor
	panelDraft    *suspendedDraft
	exitPrefix    string
	history       history
	keywords      []keyword
	marks         []keywordSpan
	marksFor      string
	field         textField
	mode          inputMode
	popup         *completion
	fileSeq       int
	fileMissing   bool
	shells        int
	shellExcluded bool
	draftRestored string
	draftFailure  string
	pasting       bool
}

func (s *inputState) draft() *editor {
	if s.panelDraft != nil {
		return &s.panelDraft.editor
	}
	return &s.composer
}

type screenState struct {
	hits          *dockHits
	width         int
	height        int
	focused       bool
	method        ansi.Method
	themeSetting  string
	theme         theme
	color         bool
	profile       colorprofile.Profile
	reported      colorprofile.Profile
	dark          bool
	hasDark       bool
	background    uint32
	motion        bool
	reduceMotion  bool
	envNoMotion   bool
	spin          spinner.Model
	ticking       bool
	iconsSetting  string
	asciiOnly     bool
	statusHide    []string
	kittyAsked    bool
	kittyWindow   bool
	kittyNerd     bool
	imgProto      string
	imageSupport  tea.ImageSupportMsg
	verbosity     string
	env           tea.EnvMsg
	notifications bool
}

type outState struct {
	markdown      map[mdKey]goldmark.Markdown
	printed       map[string]struct{}
	entries       []entry
	dropped       int
	pending       []pendingRow
	printing      bool
	frozen        tea.View
	geometry      frameGeometry
	started       bool
	settling      bool
	settleN       int
	anchor        *dockAnchor
	seq           int
	loads         int
	draw          drawFunc
	diagrams      *diagram.Renderer
	kittyIDs      []uint32
	kittyGen      uint64
	kittyUploaded map[kittyUploadKey]struct{}
	welcomeMark   image.Image
	held          []heldCommit
	launch        []tea.Cmd
}

type kittyUploadKey struct {
	id  uint32
	gen uint64
}

type notificationMsg struct {
	method    string
	params    jsontext.Value
	threadID  string
	completed *itemCompletion
}

type itemCompletion struct {
	event rpc.ItemCompletedNotification
	final rpc.Item
	err   error
}

type serverRequestMsg struct {
	method     string
	requestID  string
	receivedAt time.Time
	params     jsontext.Value
	answer     chan requestAnswer
}

type requestAnswer struct {
	value any
	err   error
}

type debounceMsg struct {
	seq int
}

type searchResultMsg struct {
	seq     int
	files   []fileHit
	dirs    []string
	symbols []rpc.SymbolMatch
	suffix  string
	err     error
}

type resultMsg struct {
	op       string
	value    any
	text     string
	verbatim bool
	approval string
	sandbox  string
	seq      int
	turnID   string
	err      error
}

type followup struct {
	text     string
	verbatim bool
}

type shellResultMsg struct {
	n        int
	command  string
	excluded bool
	result   rpc.CommandExecResponse
	err      error
	elapsed  time.Duration
}

func newModel(client caller, opts Options, done <-chan struct{}) model {
	return model{
		conn:    connInfo{client: client, opts: opts, done: done, clock: time.Now, resumeSlot: make(chan struct{}, 1)},
		input:   inputState{composer: newEditor()},
		prefs:   map[string]string{"approval": "auto"},
		screen:  screenState{width: 80, focused: true, color: true, profile: colorprofile.ASCII, motion: true, spin: newSpinner(motionTick, unicodeIcons.solid), notifications: true},
		out:     outState{markdown: make(map[mdKey]goldmark.Markdown), printed: make(map[string]struct{})},
		live:    liveState{deltas: new(deltaDecoder)},
		thread:  threadInfo{state: stateIdle, title: "new thread", modelName: opts.Model, approvalMode: opts.Approval, sandbox: cmp.Or(opts.Sandbox, "workspace-write")},
		pending: &pendingResume{},
	}
}
