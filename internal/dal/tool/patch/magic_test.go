package patch

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/model"
	"github.com/gosuda/dalgona/internal/dal/tool"
	"github.com/gosuda/dalgona/internal/dal/tool/snapshot"
)

const magicSource = "function total(items: number[]) {\n\tlet sum = 0;\n\tfor (const item of items) {\n\t\tsum += item;\n\t}\n\tconsole.log(sum);\n\treturn sum;\n}\n"

type scriptedTurn func(t *testing.T, req model.Request) MagicResponse

type scriptedCompleter struct {
	t        *testing.T
	mu       sync.Mutex
	turns    []scriptedTurn
	requests []model.Request
	models   []string
	window   int
}

func (s *scriptedCompleter) Complete(_ context.Context, threadModel, _ string, req model.Request) (MagicResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, cloneRequest(req))
	s.models = append(s.models, threadModel)
	turn := len(s.requests)
	if len(s.turns) == 0 {
		s.t.Fatalf("model asked for turn %d beyond the script", turn)
	}
	next := s.turns[0]
	s.turns = s.turns[1:]
	return next(s.t, req), nil
}

func (s *scriptedCompleter) ContextWindow(context.Context, string) int { return s.window }

func cloneRequest(req model.Request) model.Request {
	out := req
	out.Messages = append([]model.Message(nil), req.Messages...)
	return out
}

func toolTurn(calls ...model.ToolCall) scriptedTurn {
	return func(*testing.T, model.Request) MagicResponse {
		return MagicResponse{Message: model.Message{Role: "assistant", ToolCalls: calls}, StopReason: "toolUse"}
	}
}

func textTurn(text string) scriptedTurn {
	return func(*testing.T, model.Request) MagicResponse {
		return MagicResponse{Message: model.Message{Role: "assistant", Text: text}, StopReason: "stop"}
	}
}

var callSeq int

func nextCallID(prefix string) string {
	callSeq++
	return prefix + strconv.Itoa(callSeq)
}

func replaceCall(oldText, newText string) model.ToolCall {
	args, _ := jsontext.AppendQuote(nil, oldText)
	body, _ := jsontext.AppendQuote(nil, newText)
	return model.ToolCall{ID: nextCallID("tc_"), Name: "replace", Args: jsontext.Value(`{"old_string":` + string(args) + `,"new_string":` + string(body) + `}`)}
}

func rawCall(name, args string) model.ToolCall {
	return model.ToolCall{ID: nextCallID("raw_"), Name: name, Args: jsontext.Value(args)}
}

func magicArgs(input string) jsontext.Value {
	return jsontext.Value(`{"input":` + snapshot.JSONString(input) + `}`)
}

func magicPlan(t *testing.T, env tool.Env, completer MagicCompleter, input string) (tool.Plan, error) {
	t.Helper()
	editor := New("magic", WithMagicCompleter(completer), WithThreadModel("openai/gpt-test"))
	return editor.Plan(t.Context(), tool.Call{ID: "call", Args: magicArgs(input)}, env)
}

func applyMagic(t *testing.T, env tool.Env, completer MagicCompleter, input string) error {
	t.Helper()
	plan, err := magicPlan(t, env, completer, input)
	if err != nil {
		return err
	}
	_, err = plan.Apply(t.Context())
	return err
}

func lastText(req model.Request) string {
	last := req.Messages[len(req.Messages)-1]
	if len(last.ToolResults) > 0 {
		var parts []string
		for _, result := range last.ToolResults {
			parts = append(parts, model.ToolResultText(result.Output))
		}
		return strings.Join(parts, "\n")
	}
	return last.Text
}

func resultErrors(req model.Request) []bool {
	last := req.Messages[len(req.Messages)-1]
	out := make([]bool, len(last.ToolResults))
	for i, result := range last.ToolResults {
		out[i] = result.IsError
	}
	return out
}

func TestParseMagicInputMergesSectionsAndKeepsFencedHeaders(t *testing.T) {
	sections, err := parseMagicInput("# a.ts\n- Rename x to y.\n\n# b.sh\n- Add after line 2:\n```sh\n# starts the job\nstart\n```\n# a.ts\n- Then drop the import.\n")
	if err != nil {
		t.Fatal(err)
	}
	want := []magicSection{
		{path: "a.ts", change: "- Rename x to y.\n\n- Then drop the import."},
		{path: "b.sh", change: "- Add after line 2:\n```sh\n# starts the job\nstart\n```"},
	}
	if len(sections) != len(want) {
		t.Fatalf("sections = %+v, want %+v", sections, want)
	}
	for i := range want {
		if sections[i] != want[i] {
			t.Fatalf("section %d = %+v, want %+v", i, sections[i], want[i])
		}
	}
}

func TestParseMagicInputRejectsOutsideTextAndEmptySections(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"- Rename x to y.\n# a.ts\n- ok", "`# path` line"},
		{"# a.ts\n# b.ts\n- Delete line 3.", "a.ts"},
		{"no header at all", "one `# path` line"},
	} {
		_, err := parseMagicInput(tc.input)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("parseMagicInput(%q) = %v, want error containing %q", tc.input, err, tc.want)
		}
	}
}

func TestMagicPlanRefusesWithoutCompleter(t *testing.T) {
	env, cwd := editTestEnv(t)
	writeFixture(t, cwd, "sample.ts", magicSource)
	_, err := New("magic").Plan(t.Context(), tool.Call{ID: "call", Args: magicArgs("# sample.ts\n- add one")}, env)
	if err == nil || !strings.Contains(err.Error(), "MagicCompleter") {
		t.Fatalf("plan without completer = %v, want a MagicCompleter refusal", err)
	}
	if got := readFixture(t, cwd, "sample.ts"); got != magicSource {
		t.Fatalf("refused plan changed the file to %q", got)
	}
}

func TestMagicSpecKeepsPatchSchema(t *testing.T) {
	spec := New("magic").Spec()
	if spec.Name != "patch" || spec.Freeform {
		t.Fatalf("magic spec = %+v, want the patch tool without freeform", spec)
	}
	if string(spec.Schema) != `{"type":"object","properties":{"input":{"type":"string"}},"required":["input"],"additionalProperties":false}` {
		t.Fatalf("magic schema = %s", spec.Schema)
	}
	if !strings.Contains(spec.Description, "# path") {
		t.Fatalf("magic description = %q, want the # path grammar", spec.Description)
	}
}

func TestMagicPlanStagesWithoutWritingAndAppliesAtomically(t *testing.T) {
	env, cwd := editTestEnv(t)
	writeFixture(t, cwd, "sample.ts", magicSource)
	completer := &scriptedCompleter{t: t, turns: []scriptedTurn{
		toolTurn(replaceCall("return sum;", "return sum + 1;")),
		textTurn("DONE"),
	}}
	plan, err := magicPlan(t, env, completer, "# sample.ts\n- Make total return sum + 1.")
	if err != nil {
		t.Fatal(err)
	}
	if got := readFixture(t, cwd, "sample.ts"); got != magicSource {
		t.Fatalf("Plan wrote to disk: %q", got)
	}
	want := strings.Replace(magicSource, "return sum;", "return sum + 1;", 1)
	requirePlanDigests(t, plan, magicSource, want)
	if _, err := plan.Apply(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := readFixture(t, cwd, "sample.ts"); got != want {
		t.Fatalf("applied file = %q, want %q", got, want)
	}
	requireFirstApplyRequest(t, completer)
}

func requirePlanDigests(t *testing.T, plan tool.Plan, before, after string) {
	t.Helper()
	if len(plan.Files) != 1 || plan.Files[0].PreSHA != snapshot.Digest([]byte(before)) || plan.Files[0].PostSHA != snapshot.Digest([]byte(after)) {
		t.Fatalf("plan files = %+v", plan.Files)
	}
}

func requireFirstApplyRequest(t *testing.T, completer *scriptedCompleter) {
	t.Helper()
	if len(completer.requests) != 2 || completer.models[0] != "openai/gpt-test" {
		t.Fatalf("requests = %d, models = %v", len(completer.requests), completer.models)
	}
	first := completer.requests[0]
	if first.System != magicApplySystemPrompt || len(first.Tools) != 3 || !strings.Contains(first.Messages[0].Text, "Make total return sum + 1.") {
		t.Fatalf("first request = %+v", first)
	}
	if !strings.Contains(first.Messages[0].Text, "7│\treturn sum;") {
		t.Fatalf("initial view lacks numbered lines: %q", first.Messages[0].Text)
	}
}

func TestMagicDiscardLeavesFileAndReleasesPins(t *testing.T) {
	env, cwd := editTestEnv(t)
	writeFixture(t, cwd, "sample.ts", magicSource)
	completer := &scriptedCompleter{t: t, turns: []scriptedTurn{
		toolTurn(replaceCall("let sum = 0;", "let sum = 1;")),
		textTurn("DONE"),
	}}
	plan, err := magicPlan(t, env, completer, "# sample.ts\n- start at one")
	if err != nil {
		t.Fatal(err)
	}
	plan.Discard()
	plan.Discard()
	if got := readFixture(t, cwd, "sample.ts"); got != magicSource {
		t.Fatalf("discarded plan changed file: %q", got)
	}
}

func TestMagicCreatesNewFile(t *testing.T) {
	env, cwd := editTestEnv(t)
	completer := &scriptedCompleter{t: t, turns: []scriptedTurn{
		toolTurn(replaceCall("", "package hello\n\nfunc Hi() string { return \"hi\" }\n")),
		textTurn("DONE"),
	}}
	if err := applyMagic(t, env, completer, "# pkg/hello/hello.go\n- New file: package hello with Hi returning \"hi\"."); err != nil {
		t.Fatal(err)
	}
	if got := readFixture(t, cwd, "pkg/hello/hello.go"); got != "package hello\n\nfunc Hi() string { return \"hi\" }\n" {
		t.Fatalf("created file = %q", got)
	}
	if !strings.Contains(completer.requests[0].Messages[0].Text, "new file") {
		t.Fatalf("new-file prompt = %q", completer.requests[0].Messages[0].Text)
	}
}

func TestMagicRetriesAfterFailedReplaceAndKeepsEarlierEdits(t *testing.T) {
	env, cwd := editTestEnv(t)
	writeFixture(t, cwd, "sample.ts", magicSource)
	completer := &scriptedCompleter{t: t, turns: []scriptedTurn{
		toolTurn(replaceCall("\tconsole.log(sum);\n", ""), replaceCall("\treturn sum_wrong;", "\treturn sum + 1;")),
		textTurn("DONE"),
		toolTurn(rawCall("read", `{"start_line":5,"end_line":7}`)),
		toolTurn(replaceCall("\treturn sum;", "\treturn sum + 1;")),
		textTurn("DONE"),
	}}
	if err := applyMagic(t, env, completer, "# sample.ts\n- drop the log and add one"); err != nil {
		t.Fatal(err)
	}
	if errs := resultErrors(completer.requests[1]); len(errs) != 2 || errs[0] || !errs[1] {
		t.Fatalf("first results errors = %v", errs)
	}
	if !strings.Contains(lastText(completer.requests[1]), "old_string not found") {
		t.Fatalf("missing failure text: %q", lastText(completer.requests[1]))
	}
	if !strings.Contains(lastText(completer.requests[2]), "replacement failed") {
		t.Fatalf("premature DONE feedback = %q", lastText(completer.requests[2]))
	}
	if !strings.Contains(lastText(completer.requests[3]), "6│\treturn sum;") {
		t.Fatalf("read output = %q", lastText(completer.requests[3]))
	}
	want := strings.Replace(strings.Replace(magicSource, "\tconsole.log(sum);\n", "", 1), "return sum;", "return sum + 1;", 1)
	if got := readFixture(t, cwd, "sample.ts"); got != want {
		t.Fatalf("file = %q, want %q", got, want)
	}
}

func TestMagicSyntaxRegressionGetsRepairTurn(t *testing.T) {
	env, cwd := editTestEnv(t)
	writeFixture(t, cwd, "sample.ts", magicSource)
	completer := &scriptedCompleter{t: t, turns: []scriptedTurn{
		toolTurn(replaceCall("let sum = 0;", "let sum = 1;"), replaceCall("\t}\n\tconsole.log(sum);", "\tconsole.log(sum);")),
		textTurn("DONE"),
		toolTurn(replaceCall("\t\tsum += item;\n\tconsole.log(sum);", "\t\tsum += item;\n\t}\n\tconsole.log(sum);")),
		textTurn("DONE"),
	}}
	if err := applyMagic(t, env, completer, "# sample.ts\n- start at one"); err != nil {
		t.Fatal(err)
	}
	feedback := lastText(completer.requests[2])
	for _, part := range []string{"no longer parses", "replace #2", "4│\t\tsum += item;"} {
		if !strings.Contains(feedback, part) {
			t.Fatalf("syntax feedback %q lacks %q", feedback, part)
		}
	}
	if got := readFixture(t, cwd, "sample.ts"); got != strings.Replace(magicSource, "let sum = 0;", "let sum = 1;", 1) {
		t.Fatalf("file = %q", got)
	}
}

func TestMagicSyntaxRegressionFailsClosedAfterRepeatedBreak(t *testing.T) {
	env, cwd := editTestEnv(t)
	writeFixture(t, cwd, "sample.ts", magicSource)
	completer := &scriptedCompleter{t: t, turns: []scriptedTurn{
		toolTurn(replaceCall("\t}\n\tconsole.log(sum);", "\tconsole.log(sum);")),
		textTurn("DONE"),
		textTurn("DONE"),
	}}
	err := applyMagic(t, env, completer, "# sample.ts\n- break it")
	if err == nil || !strings.Contains(err.Error(), "no longer parses") {
		t.Fatalf("repeated syntax break = %v, want a parse refusal", err)
	}
	if got := readFixture(t, cwd, "sample.ts"); got != magicSource {
		t.Fatalf("refused edit wrote %q", got)
	}
}

func TestMagicCannotRefusalWritesNothing(t *testing.T) {
	env, cwd := editTestEnv(t)
	writeFixture(t, cwd, "sample.ts", magicSource)
	completer := &scriptedCompleter{t: t, turns: []scriptedTurn{textTurn("CANNOT: `drain` is not in this file")}}
	err := applyMagic(t, env, completer, "# sample.ts\n- rename drain")
	if err == nil || !strings.Contains(err.Error(), "`drain` is not in this file") {
		t.Fatalf("refusal = %v", err)
	}
	if len(completer.requests) != 1 {
		t.Fatalf("refusal used %d turns", len(completer.requests))
	}
	if got := readFixture(t, cwd, "sample.ts"); got != magicSource {
		t.Fatalf("refusal wrote %q", got)
	}
}

func longMagicSource(count int) string {
	var b strings.Builder
	for n := range count {
		b.WriteString("export function step" + strconv.Itoa(n) + "(input: number): number {\n")
		b.WriteString("\tconst doubled = input * 2;\n")
		b.WriteString("\tif (doubled > " + strconv.Itoa(n) + ") {\n")
		b.WriteString("\t\treturn doubled - " + strconv.Itoa(n) + ";\n")
		b.WriteString("\t}\n\treturn doubled;\n}\n\n\n")
	}
	return b.String()
}

func TestMagicWidensExcerptOnceAfterUninspectedRefusal(t *testing.T) {
	env, cwd := editTestEnv(t)
	source := longMagicSource(50)
	writeFixture(t, cwd, "sample.ts", source)
	completer := &scriptedCompleter{t: t, turns: []scriptedTurn{
		textTurn("CANNOT: target is omitted"),
		toolTurn(replaceCall("return doubled - 30;", "return doubled + 30;")),
		textTurn("DONE"),
	}}
	if err := applyMagic(t, env, completer, "# sample.ts\n- In `step30()`, replace `return doubled - 30;` with `return doubled + 30;`."); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(completer.requests[0].Messages[0].Text, "⋮") || strings.Contains(completer.requests[1].Messages[0].Text, "⋮") {
		t.Fatalf("view did not widen from excerpt to whole file")
	}
	if got := readFixture(t, cwd, "sample.ts"); got != strings.Replace(source, "return doubled - 30;", "return doubled + 30;", 1) {
		t.Fatal("widened edit did not apply")
	}
}

func TestMagicFileViewsExcerptAndFallback(t *testing.T) {
	source := longMagicSource(50)
	views := magicFileViews(source, "In `step30()`, replace `return doubled - 30;` with `return doubled + 30;`.", 0)
	requirePartialViews(t, views, []bool{true, false}, 450)
	requireContains(t, views[0].text, "271│export function step30(input: number): number {")
	if !strings.HasPrefix(views[0].text, "1│export function step0(") {
		t.Fatalf("excerpt head = %q", views[0].text[:40])
	}
	requirePartialViews(t, magicFileViews(magicSource, "In `total`, delete `console.log(sum);`.", 0), []bool{false}, 8)
	fallback := magicFileViews(source, "Tidy up the error handling.", 4000)
	requirePartialViews(t, fallback, []bool{true}, 450)
	requireContains(t, fallback[0].text, "⋮ Open more of the file")
	if strings.Contains(fallback[0].text, "step30(") {
		t.Fatalf("fallback shows unnamed body: %q", fallback[0].text)
	}
}

func requirePartialViews(t *testing.T, views []magicFileView, want []bool, totalLines int) {
	t.Helper()
	if len(views) != len(want) {
		t.Fatalf("view count = %d, want %d", len(views), len(want))
	}
	for i, w := range want {
		if views[i].partial != w || views[i].totalLines != totalLines {
			t.Fatalf("view[%d] = (partial=%v, total=%d), want (%v, %d)", i, views[i].partial, views[i].totalLines, w, totalLines)
		}
	}
}

func requireContains(t *testing.T, text, want string) {
	t.Helper()
	if !strings.Contains(text, want) {
		t.Fatalf("%q lacks %q", text, want)
	}
}

func TestMagicSearchInOversizedFile(t *testing.T) {
	env, cwd := editTestEnv(t)
	source := longMagicSource(400)
	writeFixture(t, cwd, "sample.ts", source)
	completer := &scriptedCompleter{t: t, window: 2000, turns: []scriptedTurn{
		toolTurn(rawCall("search", `{"query":"doubled - 300;"}`)),
		toolTurn(replaceCall("return doubled - 300;", "return doubled + 300;")),
		textTurn("DONE"),
	}}
	if err := applyMagic(t, env, completer, "# sample.ts\n- Flip the minus sign in the 300th helper."); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(completer.requests[0].Messages[0].Text, "⋮ Open more of the file") {
		t.Fatalf("oversized view = %q", completer.requests[0].Messages[0].Text)
	}
	if !strings.Contains(lastText(completer.requests[1]), "return doubled - 300;") {
		t.Fatalf("search result = %q", lastText(completer.requests[1]))
	}
	if got := readFixture(t, cwd, "sample.ts"); got != strings.Replace(source, "doubled - 300;", "doubled + 300;", 1) {
		t.Fatal("oversized edit did not apply")
	}
}

func TestMagicRefusesConcurrentWriteAtApply(t *testing.T) {
	env, cwd := editTestEnv(t)
	writeFixture(t, cwd, "sample.ts", magicSource)
	changed := strings.Replace(magicSource, "let sum = 0;", "let sum = 10;", 1)
	completer := &scriptedCompleter{t: t, turns: []scriptedTurn{
		toolTurn(replaceCall("\tconsole.log(sum);\n", "")),
		textTurn("DONE"),
	}}
	plan, err := magicPlan(t, env, completer, "# sample.ts\n- drop the log")
	if err != nil {
		t.Fatal(err)
	}
	writeFixture(t, cwd, "sample.ts", changed)
	_, err = plan.Apply(t.Context())
	if err == nil || !strings.Contains(err.Error(), "changed") {
		t.Fatalf("apply after external write = %v", err)
	}
	if got := readFixture(t, cwd, "sample.ts"); got != changed {
		t.Fatalf("external write was clobbered: %q", got)
	}
}

func TestMagicRollsBackEveryFileOnMidCommitFailure(t *testing.T) {
	env, cwd := editTestEnv(t)
	writeFixture(t, cwd, "a.ts", "export const a = 1;\n")
	writeFixture(t, cwd, "b.ts", "export const b = 1;\n")
	env.Runner = &failOnceRunner{Runner: env.Runner, target: filepath.Join(cwd, "b.ts")}
	completer := &scriptedCompleter{t: t, turns: []scriptedTurn{
		toolTurn(replaceCall("a = 1", "a = 2")), textTurn("DONE"),
		toolTurn(replaceCall("b = 1", "b = 2")), textTurn("DONE"),
	}}
	plan, err := magicPlan(t, env, completer, "# a.ts\n- set a to 2\n# b.ts\n- set b to 2")
	if err != nil {
		t.Fatal(err)
	}
	_, err = plan.Apply(t.Context())
	if err == nil || !strings.Contains(err.Error(), "injected publish failure") {
		t.Fatalf("apply = %v, want the injected failure", err)
	}
	for _, name := range []string{"a.ts", "b.ts"} {
		if !strings.Contains(err.Error(), name) {
			t.Fatalf("error does not name %s: %v", name, err)
		}
	}
	if readFixture(t, cwd, "a.ts") != "export const a = 1;\n" || readFixture(t, cwd, "b.ts") != "export const b = 1;\n" {
		t.Fatal("failed commit left a partial write")
	}
	if residue, _ := filepath.Glob(filepath.Join(cwd, "*.dalgona-*")); len(residue) != 0 {
		t.Fatalf("staging residue %v", residue)
	}
}

func TestMagicPreservesBOMAndCRLF(t *testing.T) {
	env, cwd := editTestEnv(t)
	source := "\ufeffline one\r\nline two\r\nline three\r\n"
	writeFixture(t, cwd, "notes.txt", source)
	completer := &scriptedCompleter{t: t, turns: []scriptedTurn{
		toolTurn(replaceCall("line two\n", "line 2\nline 2b\n")),
		textTurn("DONE"),
	}}
	if err := applyMagic(t, env, completer, "# notes.txt\n- split line two"); err != nil {
		t.Fatal(err)
	}
	if got := readFixture(t, cwd, "notes.txt"); got != "\ufeffline one\r\nline 2\r\nline 2b\r\nline three\r\n" {
		t.Fatalf("file = %q", got)
	}
	if strings.Contains(completer.requests[0].Messages[0].Text, "\r") || strings.Contains(completer.requests[0].Messages[0].Text, "\ufeff") {
		t.Fatal("prompt leaked CR or BOM")
	}
}

func TestMagicRefusesBinaryAndOutsidePaths(t *testing.T) {
	env, cwd := editTestEnv(t)
	writeFixture(t, cwd, "blob.bin", "abc\x00def")
	completer := &scriptedCompleter{t: t}
	if err := applyMagic(t, env, completer, "# blob.bin\n- change it"); err == nil || !strings.Contains(err.Error(), "not a text file") {
		t.Fatalf("binary = %v", err)
	}
	if err := applyMagic(t, env, completer, "# ../escape.txt\n- write"); err == nil || !strings.Contains(err.Error(), "outside the workspace") {
		t.Fatalf("outside = %v", err)
	}
	if len(completer.requests) != 0 {
		t.Fatalf("refused paths reached the model %d times", len(completer.requests))
	}
}

func TestMagicStopsAtMaxTurns(t *testing.T) {
	env, cwd := editTestEnv(t)
	writeFixture(t, cwd, "sample.ts", magicSource)
	turns := make([]scriptedTurn, 0, magicMaxTurns)
	for i := range magicMaxTurns {
		turns = append(turns, toolTurn(rawCall("search", `{"query":"sum`+strconv.Itoa(i)+`"}`)))
	}
	completer := &scriptedCompleter{t: t, turns: turns}
	err := applyMagic(t, env, completer, "# sample.ts\n- loop forever")
	if err == nil || !strings.Contains(err.Error(), "did not finish") {
		t.Fatalf("max turns = %v", err)
	}
	if len(completer.requests) != magicMaxTurns {
		t.Fatalf("turns used = %d, want %d", len(completer.requests), magicMaxTurns)
	}
	if got := readFixture(t, cwd, "sample.ts"); got != magicSource {
		t.Fatal("unfinished edit wrote the file")
	}
}

type failingCompleter struct{ err error }

func (f failingCompleter) Complete(context.Context, string, string, model.Request) (MagicResponse, error) {
	return MagicResponse{}, f.err
}

func TestMagicPropagatesCompleterError(t *testing.T) {
	env, cwd := editTestEnv(t)
	writeFixture(t, cwd, "sample.ts", magicSource)
	sentinel := errors.New("provider down")
	err := applyMagic(t, env, failingCompleter{err: sentinel}, "# sample.ts\n- edit")
	if !errors.Is(err, sentinel) {
		t.Fatalf("error = %v, want the provider error", err)
	}
}

func TestMagicRunsWrittenToolCalls(t *testing.T) {
	revised := strings.Replace(magicSource, "return sum;", "return sum + 1;", 1)
	for _, tc := range []struct {
		name string
		text string
	}{
		{"bare python", "I'll update the return value.\nreplace(old_string=\"return sum;\", new_string='return sum + \\x31;', replace_all=True)"},
		{"tool_code triple quotes", "```tool_code\nreplace(old_string=\"\"\"\tconsole.log(sum);\n\treturn sum;\"\"\",\nnew_string=\"\"\"\tconsole.log(sum);\n\treturn sum + 1;\"\"\", replace_all=False)\n```"},
		{"json fence", "```json\n{\"replace\":{\"old_string\":\"return sum;\",\"new_string\":\"return sum + 1;\",\"replace_all\":None}}\n```"},
		{"nested function", "```tool_code\n[{\"function\": {\"name\": \"replace\", \"parameters\": {\"old_string\": \"return sum;\", \"new_string\": \"return sum + 1;\"}}}]\n```"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env, cwd := editTestEnv(t)
			writeFixture(t, cwd, "sample.ts", magicSource)
			completer := &scriptedCompleter{t: t, turns: []scriptedTurn{textTurn(tc.text), textTurn("DONE")}}
			if err := applyMagic(t, env, completer, "# sample.ts\n- add one"); err != nil {
				t.Fatal(err)
			}
			if got := readFixture(t, cwd, "sample.ts"); got != revised {
				t.Fatalf("file = %q", got)
			}
		})
	}
}

func TestMagicMalformedWrittenCallsGetFeedback(t *testing.T) {
	for _, tc := range []struct{ name, text, want string }{
		{"prose", "I can use replace(old_string=\"return sum;\", new_string=\"x\") for this.", "Apply the requested changes"},
		{"positional", "replace(\"return sum;\", \"return sum + 999;\")", "native tool calls"},
		{"nonliteral", "replace(old_string=\"return sum;\", new_string=\"return \" + \"x\")", "native tool calls"},
		{"unknown tool in list", "[replace(old_string=\"return sum;\", new_string=\"x\"), write()]", "native tool calls"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env, cwd := editTestEnv(t)
			writeFixture(t, cwd, "sample.ts", magicSource)
			completer := &scriptedCompleter{t: t, turns: []scriptedTurn{
				textTurn(tc.text),
				toolTurn(replaceCall("return sum;", "return sum + 1;")),
				textTurn("DONE"),
			}}
			if err := applyMagic(t, env, completer, "# sample.ts\n- add one"); err != nil {
				t.Fatal(err)
			}
			if got := lastText(completer.requests[1]); !strings.Contains(got, tc.want) {
				t.Fatalf("feedback = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestMagicReplaceRepeatsReportPriorOutcome(t *testing.T) {
	env, cwd := editTestEnv(t)
	writeFixture(t, cwd, "sample.ts", magicSource)
	once := replaceCall("return sum;", "// once\n\treturn sum;")
	missing := replaceCall("return missing;", "x")
	completer := &scriptedCompleter{t: t, turns: []scriptedTurn{
		toolTurn(once, missing),
		toolTurn(once, missing),
		toolTurn(replaceCall("let sum = 0;", "let sum = 2;")),
		textTurn("DONE"),
	}}
	if err := applyMagic(t, env, completer, "# sample.ts\n- annotate"); err != nil {
		t.Fatal(err)
	}
	second := lastText(completer.requests[2])
	if !strings.Contains(second, "already applied") || !strings.Contains(second, "already failed") {
		t.Fatalf("repeat feedback = %q", second)
	}
}

func TestMagicNormalizesStringArgumentsAndGluedJSON(t *testing.T) {
	env, cwd := editTestEnv(t)
	content := magicSource + "// return sum;\n"
	writeFixture(t, cwd, "sample.ts", content)
	glued := `{"old_string":"let sum = 0;","new_string":"let sum = 1;"} {"new_string":"let sum = 1;","old_string":"let sum = 0;"}`
	completer := &scriptedCompleter{t: t, turns: []scriptedTurn{
		toolTurn(
			rawCall("read", `{"start_line":"7","end_line":"7"}`),
			rawCall("replace", `{"old_string":"return sum;","new_string":"return sum + 1;","replace_all":"true"}`),
			rawCall("replace", glued),
		),
		textTurn("DONE"),
	}}
	if err := applyMagic(t, env, completer, "# sample.ts\n- edits"); err != nil {
		t.Fatal(err)
	}
	if errs := resultErrors(completer.requests[1]); len(errs) != 3 || errs[0] || errs[1] || errs[2] {
		t.Fatalf("result errors = %v: %s", errs, lastText(completer.requests[1]))
	}
	want := strings.ReplaceAll(strings.Replace(content, "let sum = 0;", "let sum = 1;", 1), "return sum;", "return sum + 1;")
	if got := readFixture(t, cwd, "sample.ts"); got != want {
		t.Fatalf("file = %q, want %q", got, want)
	}
}

func TestMagicApplyReplaceHints(t *testing.T) {
	gutter := "header\n\tstart();\n    first();\n\tsecond();\nend();\ncleanup();\ntrailer\n"
	_, msg := applyReplace(gutter, replaceInput{old: "2│\tstart();\n\t    first();\n\tsecond();\n5\tend();\n│cleanup();", newText: "logged();"})
	if !strings.Contains(msg, "gutter was copied") || !strings.Contains(msg, "2│\tstart();\n3│    first();\n4│\tsecond();\n5│end();\n6│cleanup();") {
		t.Fatalf("gutter hint = %q", msg)
	}
	ws := "start();\n\tconst count = 1;\n\treturn count + 2;\nend();\n"
	_, msg = applyReplace(ws, replaceInput{old: "    const count=1;\n    return count+2;", newText: "return 0;"})
	if !strings.Contains(msg, "Whitespace differs") || !strings.Contains(msg, "2│\tconst count = 1;\n3│\treturn count + 2;") {
		t.Fatalf("whitespace hint = %q", msg)
	}
	_, msg = applyReplace("header\nreturn ready;\n", replaceInput{old: "return pending;", newText: "return ready;"})
	if !strings.Contains(msg, "already present on line 2") {
		t.Fatalf("applied hint = %q", msg)
	}
	_, msg = applyReplace(magicSource, replaceInput{old: "sum", newText: "$&"})
	if !strings.Contains(msg, "matches more than once") {
		t.Fatalf("ambiguous = %q", msg)
	}
	out, msg := applyReplace(magicSource, replaceInput{old: "sum", newText: "$&", replaceAll: true})
	if msg != "" || out.content != strings.ReplaceAll(magicSource, "sum", "$&") {
		t.Fatalf("replace_all = %q, %q", out.content, msg)
	}
}

func TestMagicReadBufferBoundsOversizedLine(t *testing.T) {
	source := strings.Repeat("x", 20000) + "\nlet next = 1;\n"
	text, msg := readBufferLines(source, 1, 2)
	if msg != "" || !strings.Contains(text, "starting at line 2") || len(text) > 8100 {
		t.Fatalf("read = %d bytes, %q", len(text), msg)
	}
	text, _ = readBufferLines(source, 2, 2)
	if !strings.Contains(text, "2│let next = 1;") {
		t.Fatalf("second read = %q", text)
	}
}

type prefixMasker struct{}

func (prefixMasker) Mask(text string) string {
	return strings.ReplaceAll(text, "hunter2-secret", "{{secret:pattern0:1}}")
}

func (prefixMasker) Unmask(text string) string {
	return strings.ReplaceAll(text, "{{secret:pattern0:1}}", "hunter2-secret")
}

func (prefixMasker) UnmaskStrict(text string) (string, error) {
	return prefixMasker{}.Unmask(text), nil
}

func TestMagicMasksSecretsInModelInputAndUnmasksOnWrite(t *testing.T) {
	env, cwd := editTestEnv(t)
	env.Masker = prefixMasker{}
	writeFixture(t, cwd, "conf.txt", "token = hunter2-secret\nmode = a\n")
	completer := &scriptedCompleter{t: t, turns: []scriptedTurn{
		toolTurn(replaceCall("mode = a", "mode = b")),
		textTurn("DONE"),
	}}
	if err := applyMagic(t, env, completer, "# conf.txt\n- set mode b"); err != nil {
		t.Fatal(err)
	}
	for _, req := range completer.requests {
		for _, msg := range req.Messages {
			if strings.Contains(msg.Text, "hunter2-secret") {
				t.Fatal("secret reached the apply model")
			}
		}
	}
	if got := readFixture(t, cwd, "conf.txt"); got != "token = hunter2-secret\nmode = b\n" {
		t.Fatalf("file = %q", got)
	}
}

func TestMagicSyntaxFeedbackKeepsSecretsMasked(t *testing.T) {
	env, cwd := editTestEnv(t)
	env.Masker = prefixMasker{}
	src := "const token = \"hunter2-secret\";\nexport function run() {\n\treturn token;\n}\n"
	writeFixture(t, cwd, "secret.ts", src)
	completer := &scriptedCompleter{t: t, turns: []scriptedTurn{
		toolTurn(replaceCall("\treturn token;\n}", "\treturn token;")),
		textTurn("DONE"),
		toolTurn(replaceCall("\treturn token;", "\treturn token + \"!\";\n}")),
		textTurn("DONE"),
	}}
	if err := applyMagic(t, env, completer, "# secret.ts\n- append bang"); err != nil {
		t.Fatal(err)
	}
	feedback := lastText(completer.requests[2])
	if strings.Contains(feedback, "hunter2-secret") || !strings.Contains(feedback, "{{secret:pattern0:1}}") {
		t.Fatalf("syntax feedback leaked or omitted masked secret: %q", feedback)
	}
	if got := readFixture(t, cwd, "secret.ts"); got != strings.Replace(src, "return token;", "return token + \"!\";", 1) {
		t.Fatalf("file = %q", got)
	}
}

func TestMagicRecoversFromLengthTruncatedTurn(t *testing.T) {
	env, cwd := editTestEnv(t)
	writeFixture(t, cwd, "sample.ts", magicSource)
	truncated := func(*testing.T, model.Request) MagicResponse {
		return MagicResponse{
			Message:    model.Message{Role: "assistant", ToolCalls: []model.ToolCall{replaceCall("let sum = 0;", "let sum = 99;")}},
			StopReason: "length",
		}
	}
	completer := &scriptedCompleter{t: t, turns: []scriptedTurn{
		truncated,
		toolTurn(replaceCall("return sum;", "return sum + 1;")),
		textTurn("DONE"),
	}}
	if err := applyMagic(t, env, completer, "# sample.ts\n- add one"); err != nil {
		t.Fatal(err)
	}
	requireContains(t, lastText(completer.requests[1]), "output limit")
	want := strings.Replace(magicSource, "return sum;", "return sum + 1;", 1)
	if got := readFixture(t, cwd, "sample.ts"); got != want {
		t.Fatalf("file = %q, want %q", got, want)
	}
}

func TestMagicPreservesMixedLineEndings(t *testing.T) {
	env, cwd := editTestEnv(t)
	writeFixture(t, cwd, "mixed.txt", "first\r\nsecond\nthird\r\n")
	completer := &scriptedCompleter{t: t, turns: []scriptedTurn{
		toolTurn(replaceCall("third", "3rd")),
		textTurn("DONE"),
	}}
	if err := applyMagic(t, env, completer, "# mixed.txt\n- rename third"); err != nil {
		t.Fatal(err)
	}
	if got := readFixture(t, cwd, "mixed.txt"); got != "first\r\nsecond\n3rd\r\n" {
		t.Fatalf("mixed file = %q", got)
	}
}

func TestMagicRefusesOmissionPlaceholdersAndDraftOverflow(t *testing.T) {
	env, cwd := editTestEnv(t)
	writeFixture(t, cwd, "sample.ts", magicSource)
	completer := &scriptedCompleter{t: t, turns: []scriptedTurn{
		toolTurn(replaceCall("\tconsole.log(sum);\n", "\t// ... rest of file ...\n")),
		textTurn("DONE"),
	}}
	if err := applyMagic(t, env, completer, "# sample.ts\n- drop log"); err == nil || !strings.Contains(err.Error(), "omitted code") {
		t.Fatalf("omission placeholder = %v", err)
	}
	if got := readFixture(t, cwd, "sample.ts"); got != magicSource {
		t.Fatalf("refused omission wrote %q", got)
	}
	_, msg := applyReplace(strings.Repeat("a", 1024), replaceInput{old: "a", newText: strings.Repeat("b", 20000), replaceAll: true})
	requireContains(t, msg, "16 MiB")
}

func TestMagicParseErrorNamesStyle(t *testing.T) {
	env, _ := editTestEnv(t)
	_, err := magicPlan(t, env, &scriptedCompleter{t: t}, "not a header")
	if err == nil || !strings.Contains(err.Error(), `Current edit_style is "magic"`) {
		t.Fatalf("parse error = %v", err)
	}
}

type contextualMasker struct{}

func (contextualMasker) Mask(text string) string {
	return strings.ReplaceAll(text, "Bearer tok-secret-value", "Bearer {{secret:pattern0:1}}")
}

func (contextualMasker) Unmask(text string) string {
	return strings.ReplaceAll(text, "{{secret:pattern0:1}}", "tok-secret-value")
}

func (contextualMasker) UnmaskStrict(text string) (string, error) {
	return contextualMasker{}.Unmask(text), nil
}

func TestMagicContextualMaskerNeverCorruptsRawBytes(t *testing.T) {
	src := "raw = \"tok-secret-value\"\nauth = \"Bearer tok-secret-value\"\n"
	want := "raw = \"tok-secret-value\"\nauth = \"Bearer rotated\"\n"
	for _, tc := range []struct {
		name string
		call model.ToolCall
	}{
		{"single", replaceCall("{{secret:pattern0:1}}", "rotated")},
		{"replace_all", rawCall("replace", `{"old_string":"{{secret:pattern0:1}}","new_string":"rotated","replace_all":true}`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env, cwd := editTestEnv(t)
			env.Masker = contextualMasker{}
			writeFixture(t, cwd, "auth.conf", src)
			completer := &scriptedCompleter{t: t, turns: []scriptedTurn{toolTurn(tc.call), textTurn("DONE")}}
			if err := applyMagic(t, env, completer, "# auth.conf\n- rotate bearer token"); err != nil {
				t.Fatal(err)
			}
			if got := readFixture(t, cwd, "auth.conf"); got != want {
				t.Fatalf("file = %q, want %q", got, want)
			}
		})
	}
}

func TestMagicCannotDoesNotWidenAfterFailedToolCall(t *testing.T) {
	source := longMagicSource(50)
	for _, tc := range []struct {
		name string
		call model.ToolCall
	}{
		{"failed replace", replaceCall("nonexistent_symbol_xyz", "x")},
		{"failed read", rawCall("read", `{"start_line":99999,"end_line":99999}`)},
		{"failed search", rawCall("search", `{"query":""}`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env, cwd := editTestEnv(t)
			writeFixture(t, cwd, "sample.ts", source)
			completer := &scriptedCompleter{t: t, turns: []scriptedTurn{
				toolTurn(tc.call),
				textTurn("CANNOT: target missing"),
			}}
			err := applyMagic(t, env, completer, "# sample.ts\n- In `step30()`, replace `return doubled - 30;` with `return doubled + 30;`.")
			if err == nil || !strings.Contains(err.Error(), "target missing") {
				t.Fatalf("refusal = %v", err)
			}
			if len(completer.requests) != 2 {
				t.Fatalf("requests = %d, want 2 (no widening after tool call)", len(completer.requests))
			}
		})
	}
}

func TestMagicRefusesCRLFAndBOMDraftOverflow(t *testing.T) {
	for _, tc := range []struct {
		name    string
		initial string
		newText string
	}{
		{"crlf", "a\r\n", strings.Repeat("a\n", 8_000_000)},
		{"bom", "\ufeffa\n", strings.Repeat("x", 16<<20)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env, cwd := editTestEnv(t)
			writeFixture(t, cwd, "big.txt", tc.initial)
			completer := &scriptedCompleter{t: t, turns: []scriptedTurn{
				toolTurn(replaceCall("a\n", tc.newText)),
				textTurn("CANNOT: draft exceeds limit"),
			}}
			err := applyMagic(t, env, completer, "# big.txt\n- grow file")
			if err == nil {
				t.Fatal("expected overflow refusal, got nil")
			}
			requireContains(t, lastText(completer.requests[1]), "16 MiB")
			if got := readFixture(t, cwd, "big.txt"); got != tc.initial {
				t.Fatalf("overflow wrote %d bytes", len(got))
			}
		})
	}
}

type expandingMasker struct{ secret string }

func (m expandingMasker) Mask(text string) string {
	return strings.ReplaceAll(text, m.secret, "{{secret:big:1}}")
}

func (m expandingMasker) Unmask(text string) string {
	return strings.ReplaceAll(text, "{{secret:big:1}}", m.secret)
}

func (m expandingMasker) UnmaskStrict(text string) (string, error) {
	return m.Unmask(text), nil
}

func TestMagicRefusesUnmaskedDraftOverflow(t *testing.T) {
	env, cwd := editTestEnv(t)
	big := strings.Repeat("s", 10<<20)
	env.Masker = expandingMasker{secret: big}
	src := "a = " + big + "\n"
	writeFixture(t, cwd, "bigsec.txt", src)
	completer := &scriptedCompleter{t: t, turns: []scriptedTurn{
		toolTurn(replaceCall("a = {{secret:big:1}}\n", "a = {{secret:big:1}}\nb = {{secret:big:1}}\n")),
		textTurn("CANNOT: expanded draft exceeds limit"),
	}}
	if err := applyMagic(t, env, completer, "# bigsec.txt\n- duplicate line"); err == nil {
		t.Fatal("expected unmasked overflow refusal, got nil")
	}
	requireContains(t, lastText(completer.requests[1]), "16 MiB")
	if got := readFixture(t, cwd, "bigsec.txt"); got != src {
		t.Fatalf("overflow wrote %d bytes", len(got))
	}
}

func TestParseMagicInputHandlesTildeAndNestedFences(t *testing.T) {
	quad := "````"
	triple := "```"
	input := "# doc.md\n- Add fenced examples:\n" + quad + "markdown\n" + triple + "sh\n# comment inside nested fence\necho hi\n" + triple + "\n" + quad + "\n~~~sh\n# comment inside tilde fence\n~~~\nInline " + triple + "code" + triple + " mention.\n# next.ts\n- Update next.\n"
	sections, err := parseMagicInput(input)
	if err != nil {
		t.Fatal(err)
	}
	if len(sections) != 2 || sections[0].path != "doc.md" || sections[1].path != "next.ts" {
		t.Fatalf("sections = %+v, want doc.md and next.ts", sections)
	}
	requireContains(t, sections[0].change, "# comment inside nested fence")
	requireContains(t, sections[0].change, "# comment inside tilde fence")
}

func TestMagicRejectsGluedJSONWithTrailingGarbage(t *testing.T) {
	for _, raw := range []string{
		`{"old_string":"a","new_string":"b"}{"old_string":"a","new_string":"b"} GARBAGE`,
		`{"old_string":"a","new_string":"b"}{"old_string":"a","new_string":"b"},`,
	} {
		_, repaired, msg := normalizeApplyArguments("replace", jsontext.Value(raw))
		if repaired || msg == "" {
			t.Fatalf("normalizeApplyArguments(%q) = (repaired=%v, msg=%q), want rejection", raw, repaired, msg)
		}
	}
}

func requireEditorStyle(t *testing.T, item tool.Editor, wantStyle Style, wantDesc string) {
	t.Helper()
	if got := item.Spec(); got.Name != "patch" || got.Description != wantDesc {
		t.Fatalf("spec = (%q, %q), want (patch, %q)", got.Name, got.Description, wantDesc)
	}
	ed, ok := item.(Editor)
	if !ok {
		t.Fatalf("editor %T is not patch.Editor", item)
	}
	if prof, named := ed.Profile(); named || prof.Style != string(wantStyle) {
		t.Fatalf("profile = (%+v, %v), want (%q, false)", prof, named, wantStyle)
	}
}

func TestEditorWithStylePreservesMagicConfig(t *testing.T) {
	env, cwd := editTestEnv(t)
	writeFixture(t, cwd, "sample.ts", magicSource)
	completer := &scriptedCompleter{t: t, turns: []scriptedTurn{
		toolTurn(replaceCall("\tconsole.log(sum);\n", "")),
		textTurn("DONE"),
	}}
	base := New("anchor", WithMagicCompleter(completer), WithThreadModel("test/model"))
	requireEditorStyle(t, base, Anchor, anchorDescription)
	baseEd, ok := base.(Editor)
	if !ok {
		t.Fatal("New did not return Editor")
	}
	switched := baseEd.WithStyle("magic")
	requireEditorStyle(t, switched, Magic, magicDescription)
	requireEditorStyle(t, base, Anchor, anchorDescription)
	plan, err := switched.Plan(t.Context(), tool.Call{ID: "call", Args: magicArgs("# sample.ts\n- Remove `console.log(sum);`.")}, env)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := plan.Apply(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(completer.models, []string{"test/model", "test/model"}) {
		t.Fatalf("completer models = %v, want [test/model test/model]", completer.models)
	}
	want := strings.Replace(magicSource, "\tconsole.log(sum);\n", "", 1)
	if got := readFixture(t, cwd, "sample.ts"); got != want {
		t.Fatalf("sample.ts = %q, want %q", got, want)
	}
}
