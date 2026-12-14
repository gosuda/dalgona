package rpcserver

import (
	"cmp"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/journal"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func ProjectJournalThread(store *journal.Store, threadID string) (rpc.Thread, error) {
	records, err := replayJournalRecords(store, threadID)
	if err != nil {
		return rpc.Thread{}, err
	}
	active := event.ActivePath(records)
	tr := newTracker(
		threadID,
		journalBlobLoader(store),
		func(string) string { return "" },
		func(string, string, agent.InputKind) []agent.KeywordMatch { return nil },
		slog.New(slog.DiscardHandler),
	)
	turns := tr.replayAll(active)
	thread := rpc.Thread{
		ID:        threadID,
		SessionID: threadID,
		Name:      lastThreadName(active),
		Model:     tr.created.Model,
		Cwd:       tr.created.Cwd,
		Status:    rpc.ThreadStatus{Type: "idle"},
		Turns:     turns,
	}
	if !tr.created.CreatedAt.IsZero() {
		thread.CreatedAt = tr.created.CreatedAt.Unix()
	}
	return thread, nil
}

func replayJournalRecords(store *journal.Store, threadID string) ([]event.Seqd, error) {
	var records []event.Seqd
	err := store.Replay(threadID, func(seq uint64, raw []byte) error {
		ev, decErr := event.Decode(raw)
		if decErr != nil {
			return decErr
		}
		records = append(records, event.Seqd{Seq: seq, Event: ev})
		return nil
	})
	if err != nil {
		if _, damaged := errors.AsType[*journal.DamageError](err); !damaged {
			return nil, fmt.Errorf("export replay %s: %w", threadID, err)
		}
	}
	if len(records) == 0 {
		return nil, fmt.Errorf("export: thread %s not found; choose an existing thread", threadID)
	}
	return records, nil
}

func journalBlobLoader(store *journal.Store) func(*event.BlobRef) ([]byte, error) {
	return func(ref *event.BlobRef) ([]byte, error) {
		if store == nil || ref == nil {
			return nil, errors.New("export: missing blob reference")
		}
		return store.Blob(ref.Blob)
	}
}

func lastThreadName(records []event.Seqd) string {
	var name string
	for _, rec := range records {
		if named, ok := rec.Event.(event.ThreadNamed); ok {
			name = named.Name
		}
	}
	return name
}

func RenderThreadExport(thread rpc.Thread, format string) (string, string, error) {
	switch format {
	case "json":
		raw, err := rpc.Marshal(thread)
		if err != nil {
			return "", "", fmt.Errorf("export json: %w", err)
		}
		return string(raw) + "\n", ".json", nil
	case "markdown":
		return formatMarkdownTranscript(thread), ".md", nil
	default:
		return "", "", fmt.Errorf("export: unsupported format %q; choose markdown or json", format)
	}
}

func formatMarkdownTranscript(thread rpc.Thread) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Thread %s\n", thread.ID)
	writeExportMeta(&b, "Name", thread.Name)
	writeExportMeta(&b, "Model", thread.Model)
	writeExportMeta(&b, "Cwd", thread.Cwd)
	for _, turn := range thread.Turns {
		fmt.Fprintf(&b, "\n## Turn %s (%s)\n", turn.ID, cmp.Or(turn.Status, "unknown"))
		for _, item := range turn.Items {
			writeExportItem(&b, item)
		}
		if turn.Error != nil && turn.Error.Message != "" {
			fmt.Fprintf(&b, "\n> Error: %s\n", turn.Error.Message)
		}
	}
	return b.String()
}

func writeExportMeta(b *strings.Builder, label, value string) {
	if value != "" {
		fmt.Fprintf(b, "- %s: %s\n", label, value)
	}
}

func writeExportItem(b *strings.Builder, item rpc.Item) {
	switch item.Type {
	case rpc.KindUser:
		fmt.Fprintf(b, "\n### User\n\n%s\n", item.Text)
	case rpc.KindAgent:
		fmt.Fprintf(b, "\n### Assistant\n\n%s\n", item.Text)
	case rpc.KindReasoning:
		fmt.Fprintf(b, "\n### Thinking\n\n%s\n", item.Text)
	case rpc.KindCommand:
		writeExportCommand(b, item)
	case rpc.KindFileChange:
		writeExportFileChanges(b, item)
	case rpc.KindMCP, rpc.KindDynamic:
		writeExportTool(b, item)
	case rpc.KindCompaction:
		fmt.Fprintf(b, "\n### Context Compaction\n")
	}
}

func writeExportCommand(b *strings.Builder, item rpc.Item) {
	fmt.Fprintf(b, "\n### Command: `%s`\n", item.Command)
	if item.ExitCode != nil {
		fmt.Fprintf(b, "\n- Exit: exit %d\n", *item.ExitCode)
	}
	fmt.Fprintf(b, "\n```text\n%s\n```\n", strings.TrimRight(item.Output, "\n"))
	writeExportSpill(b, item.Spill)
}

func writeExportFileChanges(b *strings.Builder, item rpc.Item) {
	fmt.Fprintf(b, "\n### File Changes\n")
	for _, ch := range item.Changes {
		fmt.Fprintf(b, "- %s (%s +%d -%d)\n", ch.Path, ch.Kind, ch.Additions, ch.Deletions)
		if ch.Diff != "" {
			fmt.Fprintf(b, "\n```diff\n%s\n```\n", strings.TrimRight(ch.Diff, "\n"))
		}
	}
}

func writeExportTool(b *strings.Builder, item rpc.Item) {
	fmt.Fprintf(b, "\n### Tool: `%s`\n", exportToolLabel(item))
	if args := strings.TrimSpace(string(item.Arguments)); args != "" && args != "null" {
		fmt.Fprintf(b, "\n```json\n%s\n```\n", args)
	}
	if item.Output != "" {
		fmt.Fprintf(b, "\n%s\n", item.Output)
	}
	writeExportSpill(b, item.Spill)
}

func exportToolLabel(item rpc.Item) string {
	if item.Server != "" {
		return item.Server + "/" + item.Tool
	}
	return item.Tool
}

func writeExportSpill(b *strings.Builder, spill *rpc.OutputSpill) {
	if spill == nil {
		return
	}
	fmt.Fprintf(b, "\n- Output spilled: %s (%d bytes)\n", spill.Path, spill.Bytes)
}
