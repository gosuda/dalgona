package app

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/journal"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

type exportRequest struct {
	format   string
	threadID string
}

func (env CLIEnv) export(ctx context.Context, args []string) error {
	req, err := env.parseExport(args)
	if err != nil {
		return err
	}
	if env.Remote == "" && env.Dial == nil && env.Home != "" {
		return ExportJournalThread(env.Home, req.threadID, req.format, env.Stdout)
	}
	if env.Dial == nil {
		return errors.New("export: no journal home or daemon connection configured")
	}
	session, err := env.connect(ctx)
	if err != nil {
		return err
	}
	defer session.close(env)
	var read rpc.ThreadReadResponse
	params := rpc.ThreadReadParams{ThreadID: req.threadID, IncludeTurns: true}
	if err := session.client.Call(ctx, "thread/read", params, &read); err != nil {
		return err
	}
	return ExportThread(env.Stdout, read.Thread, req.format)
}

func (env CLIEnv) parseExport(args []string) (exportRequest, error) {
	req := exportRequest{format: "markdown"}
	flagArgs, positional := splitExportArgs(args)
	fs := flag.NewFlagSet(string(env.Product)+" export", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	fs.StringVar(&req.format, "format", "markdown", "output format: markdown or json")
	if err := fs.Parse(flagArgs); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return req, err
		}
		return req, errUsage
	}
	if len(positional) != 1 || !validExportFormat(req.format) {
		fmt.Fprintf(env.Stderr, "usage: %s export [--format markdown|json] <thread-id>\n", env.Product)
		return req, errUsage
	}
	req.threadID = positional[0]
	return req, nil
}

func splitExportArgs(args []string) ([]string, []string) {
	var flagArgs, positional []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--format" || arg == "-format" {
			flagArgs = append(flagArgs, arg)
			if i+1 < len(args) {
				i++
				flagArgs = append(flagArgs, args[i])
			}
			continue
		}
		if strings.HasPrefix(arg, "-") {
			flagArgs = append(flagArgs, arg)
			continue
		}
		positional = append(positional, arg)
	}
	return flagArgs, positional
}

func validExportFormat(format string) bool {
	return format == "markdown" || format == "json"
}

func ExportThread(w io.Writer, thread rpc.Thread, format string) error {
	switch format {
	case "json":
		raw, err := rpc.Marshal(thread)
		if err != nil {
			return fmt.Errorf("export json: %w", err)
		}
		_, err = w.Write(append(raw, '\n'))
		return err
	case "markdown":
		return writeMarkdownTranscript(w, thread)
	default:
		return fmt.Errorf("export: unsupported format %q", format)
	}
}

func ExportJournalThread(home, threadID, format string, w io.Writer) error {
	store, err := journal.OpenShared(home)
	if err != nil {
		return fmt.Errorf("export open journal: %w", err)
	}
	defer func() { _ = store.Close() }()
	thread, err := loadThreadFromJournal(store, threadID)
	if err != nil {
		return err
	}
	return ExportThread(w, thread, format)
}

func loadThreadFromJournal(store *journal.Store, threadID string) (rpc.Thread, error) {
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
			return rpc.Thread{}, fmt.Errorf("export replay %s: %w", threadID, err)
		}
	}
	if len(records) == 0 {
		return rpc.Thread{}, fmt.Errorf("export: thread %s not found", threadID)
	}
	return buildThreadFromRecords(store, threadID, event.ActivePath(records)), nil
}

func buildThreadFromRecords(store *journal.Store, threadID string, records []event.Seqd) rpc.Thread {
	thread := rpc.Thread{ID: threadID, SessionID: threadID, Status: rpc.ThreadStatus{Type: "idle"}}
	turnIndex := map[string]int{}
	for _, rec := range records {
		applyExportEvent(store, &thread, turnIndex, rec.Event)
	}
	return thread
}

func applyExportEvent(store *journal.Store, thread *rpc.Thread, turnIndex map[string]int, ev event.Event) {
	switch e := ev.(type) {
	case event.SessionCreated:
		thread.Model = e.Model
		thread.Cwd = e.Cwd
		if !e.CreatedAt.IsZero() {
			thread.CreatedAt = e.CreatedAt.Unix()
		}
	case event.ThreadNamed:
		thread.Name = e.Name
	case event.TurnStarted:
		idx := ensureExportTurn(thread, turnIndex, e.TurnID)
		thread.Turns[idx].Status = rpc.StatusInProgress
	case event.TurnCompleted:
		idx := ensureExportTurn(thread, turnIndex, e.TurnID)
		thread.Turns[idx].Status = e.Status
		if e.Error != "" {
			thread.Turns[idx].Error = &rpc.TurnError{Message: e.Error}
		}
	case event.UserMessage:
		idx := ensureExportTurn(thread, turnIndex, e.TurnID)
		text := resolveExportText(store, e.Text, e.TextBlob)
		thread.Turns[idx].Items = append(thread.Turns[idx].Items, rpc.Item{Type: rpc.KindUser, ID: e.ItemID, Text: text})
	case event.AssistantMessage:
		appendExportAssistant(store, thread, turnIndex, e)
	}
}

func appendExportAssistant(store *journal.Store, thread *rpc.Thread, turnIndex map[string]int, e event.AssistantMessage) {
	idx := ensureExportTurn(thread, turnIndex, e.TurnID)
	if reasoning := resolveExportText(store, e.Reasoning, e.ReasoningBlob); reasoning != "" {
		thread.Turns[idx].Items = append(thread.Turns[idx].Items, rpc.Item{Type: rpc.KindReasoning, ID: e.ItemID + "-reasoning", Text: reasoning})
	}
	if text := resolveExportText(store, e.Text, e.TextBlob); text != "" {
		thread.Turns[idx].Items = append(thread.Turns[idx].Items, rpc.Item{Type: rpc.KindAgent, ID: e.ItemID, Text: text})
	}
}

func ensureExportTurn(thread *rpc.Thread, index map[string]int, turnID string) int {
	if pos, ok := index[turnID]; ok {
		return pos
	}
	pos := len(thread.Turns)
	thread.Turns = append(thread.Turns, rpc.Turn{ID: turnID, Status: rpc.StatusCompleted})
	index[turnID] = pos
	return pos
}

func resolveExportText(store *journal.Store, inline string, ref *event.BlobRef) string {
	if ref == nil || store == nil {
		return inline
	}
	data, err := store.Blob(ref.Blob)
	if err != nil {
		return inline
	}
	return string(data)
}

func writeMarkdownTranscript(w io.Writer, thread rpc.Thread) error {
	var b strings.Builder
	fmt.Fprintf(&b, "# Thread %s\n", thread.ID)
	writeMetaLine(&b, "Name", thread.Name)
	writeMetaLine(&b, "Model", thread.Model)
	writeMetaLine(&b, "Cwd", thread.Cwd)
	for _, turn := range thread.Turns {
		fmt.Fprintf(&b, "\n## Turn %s (%s)\n", turn.ID, cmp.Or(turn.Status, "unknown"))
		for _, item := range turn.Items {
			writeMarkdownItem(&b, item)
		}
		if turn.Error != nil && turn.Error.Message != "" {
			fmt.Fprintf(&b, "\n> Error: %s\n", turn.Error.Message)
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func writeMetaLine(b *strings.Builder, label, value string) {
	if value != "" {
		fmt.Fprintf(b, "- %s: %s\n", label, value)
	}
}

func writeMarkdownItem(b *strings.Builder, item rpc.Item) {
	switch item.Type {
	case rpc.KindUser:
		fmt.Fprintf(b, "\n### User\n\n%s\n", item.Text)
	case rpc.KindAgent:
		fmt.Fprintf(b, "\n### Assistant\n\n%s\n", item.Text)
	case rpc.KindReasoning:
		fmt.Fprintf(b, "\n### Reasoning\n\n%s\n", item.Text)
	case rpc.KindCommand:
		fmt.Fprintf(b, "\n### Command: `%s`\n\n```text\n%s\n```\n", item.Command, strings.TrimRight(item.Output, "\n"))
	case rpc.KindFileChange:
		fmt.Fprintf(b, "\n### File Changes\n")
		for _, ch := range item.Changes {
			fmt.Fprintf(b, "- %s (%s +%d -%d)\n", ch.Path, ch.Kind, ch.Additions, ch.Deletions)
		}
	case rpc.KindMCP, rpc.KindDynamic:
		fmt.Fprintf(b, "\n### Tool: `%s`\n\n%s\n", item.Tool, item.Output)
	}
}

func resolveCLIPresetModel(product config.Product, home, cwd, presetName string) (string, error) {
	if presetName == "" {
		return "", nil
	}
	var cfg config.Config
	var authenticated []string
	if home != "" {
		loaded, err := config.LoadWithHome(product, home, cwd, config.Flags{Preset: presetName})
		if err != nil {
			return "", err
		}
		cfg = loaded
		if store, loadErr := auth.Load(home); loadErr == nil {
			authenticated = authenticatedProvidersOf(store)
		}
	} else {
		authenticated = auth.EnvAuthenticatedProviders()
	}
	spec, ok := cfg.LookupPreset(presetName, authenticated...)
	if !ok {
		return "", fmt.Errorf("preset %q is not defined", presetName)
	}
	return spec.Default, nil
}

func prepareWorktree(ctx context.Context, cwd string) (string, error) {
	topOut, err := exec.CommandContext(ctx, "git", "-C", cwd, "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return "", errors.New("--worktree requires a git repository")
	}
	root := strings.TrimSpace(string(topOut))
	baseDir := filepath.Join(root, ".outline", "worktree")
	if mkErr := os.MkdirAll(baseDir, 0o700); mkErr != nil {
		return "", fmt.Errorf("worktree directory: %w", mkErr)
	}
	wtDir, err := os.MkdirTemp(baseDir, "thread-*")
	if err != nil {
		return "", fmt.Errorf("allocate worktree path: %w", err)
	}
	if rmErr := os.Remove(wtDir); rmErr != nil {
		return "", fmt.Errorf("prepare worktree path: %w", rmErr)
	}
	cmd := exec.CommandContext(ctx, "git", "-C", root, "worktree", "add", "--detach", wtDir, "HEAD")
	if out, addErr := cmd.CombinedOutput(); addErr != nil {
		return "", fmt.Errorf("git worktree add: %w: %s", addErr, strings.TrimSpace(string(out)))
	}
	return wtDir, nil
}

func runGateCommand(ctx context.Context, cwd, command string, stderr io.Writer) error {
	if strings.TrimSpace(command) == "" {
		return nil
	}
	cmd := exec.CommandContext(ctx, "sh", "-c", command)
	cmd.Dir = cwd
	out, err := cmd.CombinedOutput()
	if err != nil {
		detail := strings.TrimSpace(string(out))
		if detail != "" {
			fmt.Fprintf(stderr, "gate output:\n%s\n", detail)
		}
		return fmt.Errorf("gate command failed: %w", err)
	}
	return nil
}
