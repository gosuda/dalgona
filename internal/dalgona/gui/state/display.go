package state

import (
	"cmp"
	"maps"
	"slices"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
)

type WaitReason uint8

const (
	NoWait WaitReason = iota
	ApprovalWait
	AnswerWait
)

func RequestWait(method string) WaitReason {
	switch method {
	case methodQuestion:
		return AnswerWait
	case "item/commandExecution/requestApproval", "item/fileChange/requestApproval", "dalgona/workspace/requestPermission":
		return ApprovalWait
	}
	return NoWait
}

type ThreadStatus struct {
	Type string
	Wait WaitReason
}

func statusOf(s rpc.ThreadStatus) ThreadStatus {
	status := ThreadStatus{Type: s.Type}
	for _, flag := range s.ActiveFlags {
		switch flag {
		case "waitingOnApproval":
			status.Wait = ApprovalWait
			return status
		case "waitingOnUserInput":
			status.Wait = AnswerWait
			return status
		}
	}
	return status
}

type ThreadSummary struct {
	ID             string
	ParentThreadID string
	Name           string
	Preview        string
	Model          string
	Cwd            string
	UpdatedAt      int64
	Status         ThreadStatus
}

func Summarize(t rpc.Thread) ThreadSummary {
	return ThreadSummary{
		ID: t.ID, ParentThreadID: t.ParentThreadID, Name: t.Name, Preview: t.Preview,
		Model: t.Model, Cwd: t.Cwd, UpdatedAt: t.UpdatedAt, Status: statusOf(t.Status),
	}
}

func (t ThreadSummary) Title() string { return cmp.Or(t.Name, t.Preview, "Untitled thread") }

type DetailIdentity struct {
	Total  string
	Digest string
}

type SandboxFacts struct {
	Backend            string
	Reported           bool
	Available          bool
	UnavailableCause   string
	OuterSandbox       bool
	OuterSandboxReason string
}

type Capabilities struct {
	Sandbox       SandboxFacts
	features      map[string]int
	receipts      []string
	subscriptions int
}

func capabilitiesOf(c rpc.Capabilities) Capabilities {
	out := Capabilities{
		features: maps.Clone(c.Features), receipts: slices.Clone(c.ReceiptMethods), subscriptions: c.Limits.Subscriptions,
	}
	if s := c.Sandbox; s != nil {
		out.Sandbox = SandboxFacts{
			Reported: true, Backend: s.Backend, Available: s.Available, UnavailableCause: s.UnavailableCause,
			OuterSandbox: s.OuterSandbox, OuterSandboxReason: s.OuterSandboxReason,
		}
	}
	return out
}

func (c Capabilities) Offers(feature string) bool { return c.features[feature] >= 1 }

func (c Capabilities) Records(method string) bool { return slices.Contains(c.receipts, method) }

var phaseNames = [...]string{
	client.PhaseIdle:         "Idle",
	client.PhaseConnecting:   "Connecting",
	client.PhaseConnected:    "Connected",
	client.PhaseReconnecting: "Reconnecting",
	client.PhaseOffline:      "Offline",
	client.PhaseIncompatible: "Incompatible",
	client.PhaseFailed:       "Failed",
}

func PhaseName(p client.Phase) string {
	if int(p) < len(phaseNames) {
		return phaseNames[p]
	}
	return p.String()
}
