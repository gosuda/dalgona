//go:build gui

package guitest

import "github.com/gosuda/dalgona/internal/dal/rpc"

func (p *Fixture) Approval() error {
	return p.Request(ApprovalID, "item/commandExecution/requestApproval", rpc.CommandExecutionRequestApprovalParams{
		ThreadID:    ThreadID,
		TurnID:      "turn-2",
		ItemID:      "item-cmd-approve",
		StartedAtMs: BaseUnix * 1000,
		Command:     "just desktop-check-static && just desktop-build",
		Cwd:         "/workspace/dalgona",
		Reason:      "Verify static desktop checks and native build before enabling macOS and Windows PR triggers.",
	})
}
