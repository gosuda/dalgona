package event_test

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
)

func requireCut(t *testing.T, got, source string, limit int) {
	t.Helper()
	if len(got) > limit || !utf8.ValidString(got) || !strings.HasSuffix(got, "[truncated]") {
		t.Fatalf("cut = %d bytes, valid %v, want at most %d valid bytes that end with [truncated]", len(got), utf8.ValidString(got), limit)
	}
	if !strings.HasPrefix(source, strings.TrimSuffix(got, "[truncated]")) {
		t.Fatal("cut text is not a prefix of the source")
	}
}

func TestCutTextKeepsRunesWhole(t *testing.T) {
	t.Parallel()
	source := strings.Repeat("é", event.MaxInlineBytes)
	requireCut(t, event.CutText(source, event.MaxInlineBytes), source, event.MaxInlineBytes)
	if short := "ok"; event.CutText(short, event.MaxInlineBytes) != short {
		t.Fatal("a text within the bound changed")
	}
	if got, want := event.CutText("a\xffb", event.MaxInlineBytes), "a"+string(utf8.RuneError)+"b"; got != want {
		t.Fatalf("invalid UTF-8 became %q, want %q", got, want)
	}
}

func TestScriptErrorBound(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("x", event.MaxInlineBytes+1)
	digest := strings.Repeat("a", 64)
	for _, e := range []event.Event{
		event.ScriptEffect{RunID: "r", N: 1, Op: "tool:exec", ArgsSHA: digest, Error: long, Denied: true},
		event.ScriptCompleted{RunID: "r", Error: long},
	} {
		if _, err := event.Encode(e); err == nil {
			t.Fatalf("%s accepted a %d-byte error", e.Type(), len(long))
		}
	}
	cut := event.CutText(long, event.MaxInlineBytes)
	for _, e := range []event.Event{
		event.ScriptEffect{RunID: "r", N: 1, Op: "tool:exec", ArgsSHA: digest, Error: cut, Denied: true},
		event.ScriptCompleted{RunID: "r", Error: cut},
	} {
		if _, err := event.Encode(e); err != nil {
			t.Fatalf("%s rejected the cut error: %v", e.Type(), err)
		}
	}
}

func TestOlderScriptErrorOverTheBoundDecodesCut(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("y", event.MaxInlineBytes+100)
	digest := strings.Repeat("a", 64)
	for _, raw := range []string{
		`{"type":"script.completed","run_id":"r","ok":false,"error":"` + long + `"}`,
		`{"type":"script.effect","run_id":"r","n":1,"op":"tool:exec","args_sha":"` + digest + `","error":"` + long + `"}`,
	} {
		decoded, err := event.Decode([]byte(raw))
		if err != nil {
			t.Fatalf("older record failed to decode: %v", err)
		}
		switch value := decoded.(type) {
		case event.ScriptCompleted:
			requireCut(t, value.Error, long, event.MaxInlineBytes)
		case event.ScriptEffect:
			requireCut(t, value.Error, long, event.MaxInlineBytes)
		default:
			t.Fatalf("decoded %T", decoded)
		}
	}
}

func TestToolStartedCommandLine(t *testing.T) {
	t.Parallel()
	started := event.ToolStarted{CallID: "c", TurnID: "t", Tool: "exec", Class: "exec", ArgsBlob: &event.BlobRef{Blob: strings.Repeat("b", 64), Bytes: 70000}, Command: "go test ./...", Cwd: "/w"}
	raw, err := event.Encode(started)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"command":"go test ./...","cwd":"/w"`) {
		t.Fatalf("encoded = %s, want command and cwd members", raw)
	}
	decoded, err := event.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got := decoded.(event.ToolStarted); got.Command != started.Command || got.Cwd != started.Cwd || got.ArgsBlob == nil {
		t.Fatalf("decoded = %+v, want the command line and the arguments blob", got)
	}
}

func TestOlderToolStartedHasNoCommandLine(t *testing.T) {
	t.Parallel()
	older, err := event.Decode([]byte(`{"type":"tool.started","call_id":"c","turn_id":"t","tool":"exec","class":"exec","repairs":0,"args":{"command":"ls"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := older.(event.ToolStarted); got.Command != "" || got.Cwd != "" {
		t.Fatalf("older record = %+v, want no command line", got)
	}
}

func TestToolStartedCommandLineBounds(t *testing.T) {
	t.Parallel()
	base := event.ToolStarted{CallID: "c", TurnID: "t", Tool: "exec", Class: "exec", Args: []byte(`{}`)}
	long := strings.Repeat("z", event.MaxCommandBytes+1)
	for name, mutate := range map[string]func(*event.ToolStarted){
		"command over 4 KiB":   func(e *event.ToolStarted) { e.Command = long },
		"cwd over 4 KiB":       func(e *event.ToolStarted) { e.Command, e.Cwd = "ls", long },
		"command on a read":    func(e *event.ToolStarted) { e.Class, e.Command = "read", "ls" },
		"invalid UTF-8 in cwd": func(e *event.ToolStarted) { e.Command, e.Cwd = "ls", "\xff" },
	} {
		e := base
		mutate(&e)
		if e.Validate() == nil {
			t.Fatalf("%s: validation passed", name)
		}
	}
	e := base
	e.Command = event.CutText(long, event.MaxCommandBytes)
	if err := e.Validate(); err != nil {
		t.Fatalf("cut command rejected: %v", err)
	}
}
