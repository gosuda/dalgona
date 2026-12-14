package agent

import (
	"context"
	"log/slog"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/agent/prompt"
	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/decide"
	"github.com/gosuda/dalgona/internal/dal/failure"
	"github.com/gosuda/dalgona/internal/dal/journal"
	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dal/tool"
	asktool "github.com/gosuda/dalgona/internal/dal/tool/ask"
	model "github.com/gosuda/dalgona/llm"
)

type RetryFunc func(attempt int, verdict model.Verdict, status int, delay time.Duration)

type ProviderFactory func(onRetry RetryFunc) (*model.Registry, error)

type ToolSet func(ctx context.Context, modelID, cwd string) ([]tool.Tool, error)

type SkillSet func(cwd string) ([]prompt.Skill, error)

type MemorySource func(ctx context.Context, cwd string) (string, error)

type MCPServerStatus struct {
	Name         string
	Source       string
	ConfigDigest string
	AuthStatus   string
	Status       string
	Error        string
	Tools        []MCPToolStatus
}

type MCPInventory struct {
	Version          string
	TrustedWorkspace bool
	Servers          []MCPInventoryServer
}

type MCPInventoryServer struct {
	Name         string
	Source       string
	Effective    bool
	ConfigDigest string
	Config       config.MCPServerSpec
}

type MCPToolStatus struct {
	Name string
	Spec tool.Spec
}

type RunnerFactory func(ctx context.Context, threadID, runnerName string) (runner.Runner, error)

type HookVerdict struct {
	Decision string
	Reason   string
	By       string
}

const (
	HookAllow = "allow"
	HookDeny  = "deny"
)

type ToolSurface interface {
	Tools(builtin []tool.Tool) []tool.Tool
	Visible(specs []tool.Spec) []tool.Spec
	Direct(name string) error
}

type ToolCallHook interface {
	ToolCall(ctx context.Context, call tool.Call) (HookVerdict, error)
}

type TurnEndHook interface {
	TurnEnd(ctx context.Context, turnID, status string) error
}

type Extension interface {
	ToolSurface
	ToolCallHook
	TurnEndHook
}

type ExtensionFactory func(t *Thread) Extension

type HostConfig struct {
	Journal             *journal.Store
	Config              config.Config
	EditJudge           ClientFactory
	EffortJudge         ClientFactory
	EditFeedback        []string
	Auth                *auth.Store
	Quotas              *auth.QuotaFetcher
	Providers           ProviderFactory
	ProvidersWithKey    func(provider, key string) (*model.Registry, error)
	Tools               ToolSet
	ToolsGeneration     func() uint64
	Runner              RunnerFactory
	Decider             Decider
	PrimaryDecision     func(context.Context, decide.Spec) (decide.Client, error)
	Extension           ExtensionFactory
	OnChildStarted      func(child *Thread, req TaskRequest)
	Product             config.Product
	Clock               func() time.Time
	Logger              *slog.Logger
	Skills              SkillSet
	MemorySource        MemorySource
	MCPStatus           func(ctx context.Context, cwd string) []MCPServerStatus
	MCPInventory        func(ctx context.Context, cwd string) (MCPInventory, error)
	SandboxCapabilities func() runner.Capabilities
	ToolNotes           []string
	ProviderIDs         []string
	ShellEnv            *runner.ShellEnvSnapshot
	Failures            *failure.Store
	FailureSink         func(failure.Record)
	GateCommand         string
}

type Overrides struct {
	Tools  []tool.Tool
	System string
}

type ThreadSpec struct {
	Cwd                 string
	Model               string
	Approval            config.Approval
	Sandbox             config.SandboxMode
	Effort              config.Reasoning
	Runner              string
	Parent              string
	Advisor             string
	ReadOnly            bool
	UntrustedWorkspace  bool
	DisableThreadSearch bool
	Profile             string
	GateCommand         string
	Overrides
}

type InputKind string

const (
	InputPrompt   InputKind = "prompt"
	InputSteer    InputKind = "steer"
	InputFollowup InputKind = "followup"
)

type Input struct {
	Kind           InputKind
	Text           string
	Effort         string
	Model          string
	Approval       config.Approval
	Sandbox        config.SandboxMode
	Verbatim       bool
	Images         []Image
	ExpectedTurnID string
}

type Settings struct {
	Model     string
	Approval  config.Approval
	Sandbox   config.SandboxMode
	Effort    config.Reasoning
	EditStyle string
}

type Reply string

const (
	ReplyAccept        Reply = "accept"
	ReplyAcceptSession Reply = "accept_session"
	ReplyDecline       Reply = "decline"
	ReplyCancel        Reply = "cancel"
)

type UpdateKind int

const (
	UpdateEvent UpdateKind = iota + 1
	UpdateTextDelta
	UpdateReasoningDelta
	UpdateApproval
	UpdateExecOutput
	UpdateRetryWait
	UpdateQuestion
	UpdateWarning
)

type ApprovalPrompt struct {
	RequestID  string
	CallID     string
	Tool       string
	Class      tool.Class
	Summary    string
	Reason     string
	Command    string
	Commands   []string
	Escalated  bool
	Paths      []string
	Files      []ApprovalFile
	Resolved   bool
	Resolution string
}

type ApprovalFile struct {
	Path     string
	Pre      []byte
	Post     []byte
	Added    bool
	Deleted  bool
	TooLarge bool
}

const (
	QuestionKindSandboxChoice    = "sandbox_choice"
	QuestionKindSandboxRootGrant = "sandbox_root_grant"

	OptionIDSandboxAccept          = "accept"
	OptionIDSandboxDangerousAccept = "dangerously_accept"
	OptionIDSandboxGrantOnce       = "grant_once"
	OptionIDSandboxGrantThread     = "grant_thread"
	OptionIDSandboxDeny            = "deny"
)

type QuestionOption struct {
	ID          string
	Label       string
	Description string
	Preview     string
	Recommended bool
}

type Question struct {
	Kind        string
	Header      string
	Text        string
	Options     []QuestionOption
	MultiSelect bool
	NoOther     bool
	Editor      asktool.Editor
	ModelAsk    bool
}

type QuestionPrompt struct {
	RequestID      string
	CallID         string
	Questions      []asktool.Question
	TypedQuestions []Question
	Resolved       bool
	Resolution     asktool.Outcome
	ExpiresAt      time.Time
}

type Update struct {
	Kind     UpdateKind
	Thread   string
	Seq      uint64
	Event    event.Event
	ItemID   string
	CallID   string
	Delta    string
	Approval ApprovalPrompt
	Turn     string
	Wait     time.Duration
	Warning  string
	Question QuestionPrompt
}

type ThreadInfo struct {
	ID       string
	Parent   string
	ForkOf   string
	Advisor  string
	Cwd      string
	Model    string
	Name     string
	Preview  string
	Archived bool
	Created  time.Time
	Updated  time.Time
	Head     uint64
	Damaged  bool
}
