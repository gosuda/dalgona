package patch

import (
	"encoding/json/jsontext"
	"fmt"
	"slices"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/tool"
)

func TestTargetsMatchStagedFilesWithoutReadingBodiesAsPaths(t *testing.T) {
	env, cwd := editTestEnv(t)
	for i, body := range []string{"*** Add File: private draft", "*** Update File: hidden", "*** Move to: text"} {
		from, to := fmt.Sprintf("old%d.txt", i), fmt.Sprintf("new%d.txt", i)
		writeFixture(t, cwd, from, body+"\n")
		for _, tc := range []struct {
			style Style
			input string
		}{
			{Anchor, "*** Move: " + from + "->" + to + "\n"},
			{Anchor, "*** File: " + from + "\n*** Find\n" + body + "\n*** Replace\nnew\n"},
			{ApplyPatch, "*** Begin Patch\n*** Update File: " + from + "\n*** Move to: " + to + "\n@@\n-" + body + "\n+new\n*** End Patch\n"},
			{Replace, fmt.Sprintf(`{"changes":[{"path":%q,"old":%q,"new":"new"}]}`, from, body)},
			{Hashline, "[" + to + "#NEW]\nPUT >$:\n+" + body + "\n"},
			{HashlineLight, "[\"" + to + "\"#NEW]\nPUT >$:\n+" + body + "\n"},
			{HashlineEnhanced, "[\"" + to + "\"#NEW]\nPUT >$:\n+" + body + "\n"},
			{Magic, "# " + from + "\n~~~\n# private draft\n" + body + "\n~~~\nchange to new\n"},
		} {
			t.Run(string(tc.style), func(t *testing.T) {
				checkStagedTargets(t, env, tc.style, tc.input, body)
			})
		}
	}
}

func checkStagedTargets(t *testing.T, env tool.Env, style Style, input, body string) {
	t.Helper()
	args := magicArgs(input)
	if style == Replace {
		args = jsontext.Value(input)
	}
	editor := New(string(style))
	if style == Magic {
		completer := &scriptedCompleter{t: t, turns: []scriptedTurn{toolTurn(replaceCall(body, "new")), textTurn("DONE")}}
		editor = New(string(style), WithMagicCompleter(completer), WithThreadModel("openai/gpt-test"))
	}
	plan, err := editor.Plan(t.Context(), tool.Call{ID: "call", Args: args}, boundEvidence(env, input))
	if err != nil {
		t.Fatal(err)
	}
	defer plan.Discard()
	var want []string
	for _, file := range plan.Files {
		want = append(want, file.Path)
	}
	if got := Targets(args); !slices.Equal(got, want) {
		t.Fatalf("targets = %q, staged files = %q", got, want)
	}
}
