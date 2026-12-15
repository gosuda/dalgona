package agent

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/tool"
	"github.com/gosuda/dalgona/internal/dal/tool/snapshot"
	model "github.com/gosuda/dalgona/llm"
)

const pointerReserve = 82

type threadReadTool struct{ thread *Thread }

type threadReadArgs struct {
	ID    string
	From  uint64
	To    uint64
	Limit int
}

func (args *threadReadArgs) decode(raw jsontext.Value) error {
	decoder := jsontext.NewDecoder(bytes.NewReader(raw))
	if decoder.PeekKind() != jsontext.KindBeginObject {
		return errors.New("expected a JSON object")
	}
	err := model.ReadObjectFields(decoder, func(name string) error {
		return args.readField(decoder, name)
	})
	if err != nil {
		return err
	}
	return model.RequireJSONEOF(decoder)
}

func (args *threadReadArgs) readField(decoder *jsontext.Decoder, name string) error {
	token, err := decoder.ReadToken()
	if err != nil {
		return err
	}
	if name == "id" {
		if token.Kind() != jsontext.KindString {
			return errors.New("expected a string")
		}
		args.ID = token.String()
		return nil
	}
	if token.Kind() != jsontext.KindNumber {
		return errors.New("expected an integer")
	}
	switch name {
	case "from_seq":
		args.From, err = strconv.ParseUint(token.String(), 10, 64)
	case "to_seq":
		args.To, err = strconv.ParseUint(token.String(), 10, 64)
	case "limit":
		args.Limit, err = strconv.Atoi(token.String())
	default:
		return errors.New("unknown field")
	}
	return err
}

func (threadReadTool) Spec() tool.Spec {
	return tool.Spec{
		Name:        "thread_read",
		Description: "Read this thread before its last compaction, or a subagent thread, by seq range.",
		Schema:      jsontext.Value(`{"type":"object","properties":{"id":{"type":"string"},"from_seq":{"type":"integer"},"to_seq":{"type":"integer"},"limit":{"type":"integer","minimum":256,"maximum":32768,"default":8192}},"additionalProperties":false}`),
		Keep:        tool.KeepHead,
	}
}

func (threadReadTool) Class() tool.Class { return tool.ClassRead }

func (r threadReadTool) Run(ctx context.Context, call tool.Call, _ tool.Env) (tool.Result, error) {
	args := threadReadArgs{ID: r.thread.id, To: ^uint64(0), Limit: 8192}
	if err := args.decode(call.Args); err != nil {
		return tool.Result{}, fmt.Errorf("thread_read: invalid arguments: %w", err)
	}
	if args.From > args.To {
		return tool.Result{}, fmt.Errorf("thread_read: from_seq %d exceeds to_seq %d", args.From, args.To)
	}
	if args.Limit < 256 || args.Limit > 32768 {
		return tool.Result{}, errors.New("thread_read: limit must be between 256 and 32768")
	}
	path, err := r.thread.readablePath(args.ID)
	if err != nil {
		return tool.Result{}, err
	}
	return r.page(ctx, args, path)
}

func (r threadReadTool) page(ctx context.Context, args threadReadArgs, path []event.Seqd) (tool.Result, error) {
	if args.ID == r.thread.id {
		first := firstKeptSeq(path)
		if first == 0 {
			return tool.Result{}, errors.New("thread_read: this thread has no compacted messages")
		}
		args.To = min(args.To, first-1)
	}
	span := args.trim(path)
	page := transcriptPage{budget: args.Limit * 4}
	if err := page.fill(ctx, r.thread.host, span); err != nil {
		return tool.Result{}, err
	}
	if page.next != 0 {
		page.Reset()
		page.pruned = prunedCalls(path)
		if err := page.fill(ctx, r.thread.host, span); err != nil {
			return tool.Result{}, err
		}
	}
	return tool.Result{Output: page.Bytes(), OK: true}, nil
}

func (args threadReadArgs) trim(path []event.Seqd) []event.Seqd {
	for len(path) > 0 && path[0].Seq < args.From {
		path = path[1:]
	}
	for len(path) > 0 && path[len(path)-1].Seq > args.To {
		path = path[:len(path)-1]
	}
	return path
}

func (t *Thread) readablePath(id string) ([]event.Seqd, error) {
	if id != t.id && !t.descendant(id) {
		return nil, fmt.Errorf("thread_read: %s is not this thread or one of its subagents", id)
	}
	return t.host.readPath(id)
}

func (h *Host) readPath(id string) ([]event.Seqd, error) {
	loaded, err := h.load(id)
	if err != nil {
		return nil, err
	}
	return view{records: loaded.records, state: loaded.state}.contextPath(), nil
}

func (t *Thread) descendant(id string) bool {
	parents := make(map[string]string)
	for _, info := range t.host.AllThreads() {
		parents[info.ID] = info.Parent
	}
	for id != t.id {
		parent := parents[id]
		if parent == "" {
			return false
		}
		path, err := t.host.readPath(parent)
		if err != nil || !slices.Contains(spawnedChildIDs(path), id) {
			return false
		}
		delete(parents, id)
		id = parent
	}
	return true
}

func firstKeptSeq(path []event.Seqd) uint64 {
	for _, item := range slices.Backward(path) {
		if marker, ok := item.Event.(event.Compaction); ok && marker.Method != event.CompactionClear {
			return marker.FirstKeptSeq
		}
	}
	return 0
}

func summaryPointer(path []event.Seqd) string {
	first := firstKeptSeq(path)
	for _, item := range path {
		if item.Seq >= first {
			break
		}
		switch item.Event.(type) {
		case event.UserMessage, event.AssistantMessage, event.ToolCompleted, event.AdvisorNote:
			return fmt.Sprintf("\nRead earlier messages of this thread with thread_read to_seq %d.", first-1)
		}
	}
	return ""
}

type transcriptPage struct {
	bytes.Buffer
	budget int
	pruned map[string]bool
	next   uint64
}

func (p *transcriptPage) fill(ctx context.Context, host *Host, path []event.Seqd) error {
	var cursorAt int
	for _, item := range path {
		if err := ctx.Err(); err != nil {
			return err
		}
		line, err := p.line(host, item)
		if err != nil {
			return err
		}
		if line == "" {
			continue
		}
		if p.Len()+len("next from_seq ")+len(strconv.FormatUint(item.Seq, 10)) <= p.budget {
			cursorAt, p.next = p.Len(), item.Seq
		}
		if p.Len()+len(line) > p.budget {
			p.finish(cursorAt, line)
			return nil
		}
		_, _ = p.WriteString(line)
	}
	p.next = 0
	return nil
}

func (p *transcriptPage) finish(cursorAt int, line string) {
	if cursorAt != 0 {
		p.Truncate(cursorAt)
		fmt.Fprintf(&p.Buffer, "next from_seq %d", p.next)
		return
	}
	p.next++
	suffix := fmt.Sprintf(" [truncated]\nnext from_seq %d", p.next)
	end := p.budget - len(suffix)
	if p.Len() == 0 {
		_, _ = p.WriteString(line[:end+1])
	}
	for !utf8.RuneStart(p.Bytes()[end]) {
		end--
	}
	p.Truncate(end)
	_, _ = p.WriteString(suffix)
}

func (p *transcriptPage) line(host *Host, item event.Seqd) (string, error) {
	var out strings.Builder
	if result, ok := item.Event.(event.ToolCompleted); ok && p.pruned != nil {
		result.Output = elidedOutput(result, p.pruned[result.CallID])
		item.Event = result
	}
	if err := renderEvent(&out, item.Event, host.loadText); err != nil || out.Len() == 0 {
		return "", err
	}
	prefix := strconv.FormatUint(item.Seq, 10) + ": "
	return host.mask(prefix + strings.ReplaceAll(strings.TrimSuffix(out.String(), "\n"), "\n", "\n"+prefix) + "\n")
}

func elidedOutput(result event.ToolCompleted, pruned bool) string {
	if !pruned {
		return fmt.Sprintf("[tool result elided %d bytes]", len(result.Output))
	}
	return "[tool result elided, recall_block sha256 " + toolOutputDigest(result) + "]"
}

func toolOutputDigest(result event.ToolCompleted) string {
	if result.Spill != nil {
		return result.Spill.SHA256
	}
	return snapshot.Digest([]byte(result.Output))
}
