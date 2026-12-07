package patch

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/tool"
	"github.com/gosuda/dalgona/internal/dal/tool/snapshot"
)

func profileInput(path, ref, operations string) string {
	return "[" + path + "@" + ref + "]\n" + operations
}

func TestHashlineLineageMapsOriginalTargets(t *testing.T) {
	t.Run("L-03 MAP-01/"+string(HashlineLight), func(t *testing.T) { requireMappedAfterPrefixInsertion(t, HashlineLight) })
	t.Run("E-06 MAP-01/"+string(HashlineEnhanced), func(t *testing.T) { requireMappedAfterPrefixInsertion(t, HashlineEnhanced) })
}

func requireMappedAfterPrefixInsertion(t *testing.T, style Style) {
	t.Helper()
	env, cwd := editTestEnv(t)
	source := "one\ntwo\nthree\nfour\n"
	writeFixture(t, cwd, "f.txt", source)
	ref := seedReference(env, "f.txt", source, true)
	first := profileInput("f.txt", ref, "PUT <2:\n+inserted\n")
	if _, err := runPatch(t, env, HashlineLight, first); err != nil {
		t.Fatal(err)
	}
	second := profileInput("f.txt", ref, "PUT 4:\n+FOUR\n")
	if _, err := runPatch(t, env, style, second); err != nil {
		t.Fatal(err)
	}
	expected := "one\ninserted\ntwo\nthree\nFOUR\n"
	if actual := readFixture(t, cwd, "f.txt"); actual != expected {
		t.Fatalf("mapped edit %q, want %q", actual, expected)
	}
}

func TestHashlineGapLineage(t *testing.T) {
	env, cwd := editTestEnv(t)
	source := "one\ntwo\nthree\n"
	writeFixture(t, cwd, "f.txt", source)
	ref := seedReference(env, "f.txt", source, true)
	if _, err := runPatch(t, env, HashlineLight, profileInput("f.txt", ref, "PUT <2:\n+inserted\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := runPatch(t, env, HashlineLight, profileInput("f.txt", ref, "PUT <3:\n+before-original-three\n")); err != nil {
		t.Fatal(err)
	}
	expected := "one\ninserted\ntwo\nbefore-original-three\nthree\n"
	if actual := readFixture(t, cwd, "f.txt"); actual != expected {
		t.Fatalf("mapped gap %q, want %q", actual, expected)
	}
}

func TestHashlineConflictIsSticky(t *testing.T) {
	t.Run("MAP-03", hashlineConflictIsSticky)
}

func hashlineConflictIsSticky(t *testing.T) {
	env, cwd := editTestEnv(t)
	source := "one\ntwo\nthree\n"
	writeFixture(t, cwd, "f.txt", source)
	ref := seedReference(env, "f.txt", source, true)
	if _, err := runPatch(t, env, HashlineLight, profileInput("f.txt", ref, "PUT <3:\n+inside\n")); err != nil {
		t.Fatal(err)
	}
	before := readFixture(t, cwd, "f.txt")
	if _, err := runPatch(t, env, HashlineLight, profileInput("f.txt", ref, "CUT 2-3")); err == nil {
		t.Fatal("interior insertion did not conflict")
	}
	if actual := readFixture(t, cwd, "f.txt"); actual != before {
		t.Fatal("conflicting edit wrote")
	}
}

func TestHashlineABAChangeDoesNotReviveTarget(t *testing.T) {
	t.Run("L-09 MAP-05/"+string(HashlineLight), func(t *testing.T) { requireNoRevivalAfterUndo(t, HashlineLight) })
	t.Run("E-08 MAP-05/"+string(HashlineEnhanced), func(t *testing.T) { requireNoRevivalAfterUndo(t, HashlineEnhanced) })
}

func requireNoRevivalAfterUndo(t *testing.T, style Style) {
	t.Helper()
	env, cwd := editTestEnv(t)
	source := "one\ntwo\nthree\n"
	writeFixture(t, cwd, "f.txt", source)
	oldRef := seedReference(env, "f.txt", source, true)
	if _, err := runPatch(t, env, HashlineLight, profileInput("f.txt", oldRef, "PUT 2:\n+changed\n")); err != nil {
		t.Fatal(err)
	}
	changed := readFixture(t, cwd, "f.txt")
	newRef := seedReference(env, "f.txt", changed, true)
	if _, err := runPatch(t, env, HashlineLight, profileInput("f.txt", newRef, "PUT 2:\n+two\n")); err != nil {
		t.Fatal(err)
	}
	if actual := readFixture(t, cwd, "f.txt"); actual != source {
		t.Fatalf("fixture did not restore source: %q", actual)
	}
	_, err := runPatch(t, env, style, profileInput("f.txt", oldRef, "PUT 2:\n+again\n"))
	if err == nil || !strings.HasSuffix(err.Error(), "is stale: snapshot: target changed. Read again") {
		t.Fatalf("ABA restoration revived old target: %v", err)
	}
	if actual := readFixture(t, cwd, "f.txt"); actual != source {
		t.Fatalf("refused edit wrote %q", actual)
	}
}

func TestEnhancedCoverageAndValidNoop(t *testing.T) {
	t.Run("OBS-01 OBS-11 L-01 L-10/"+string(HashlineLight), func(t *testing.T) { runStyleCoverageCase(t, HashlineLight) })
	t.Run("OBS-01 OBS-11 E-12 L-10/"+string(HashlineEnhanced), func(t *testing.T) { runStyleCoverageCase(t, HashlineEnhanced) })
}

func runStyleCoverageCase(t *testing.T, style Style) {
	t.Helper()
	env, cwd := editTestEnv(t)
	source := "one\ntwo\n"
	writeFixture(t, cwd, "f.txt", source)
	ref := seedReference(env, "f.txt", source, false)
	_, err := runPatch(t, env, style, profileInput("f.txt", ref, "PUT 2:\n+TWO\n"))
	if style == HashlineEnhanced && err == nil {
		t.Fatal("unobserved enhanced edit passed")
	}
	if style == HashlineLight && err != nil {
		t.Fatal(err)
	}
	want := "one\ntwo\n"
	if style == HashlineLight {
		want = "one\nTWO\n"
	}
	if actual := readFixture(t, cwd, "f.txt"); actual != want {
		t.Fatalf("%s after coverage edit: fixture %q, want %q", style, actual, want)
	}
	requireValidNoop(t, style)
}

func requireValidNoop(t *testing.T, style Style) {
	t.Helper()
	const source = "one\ntwo\n"
	noopEnv, noopCwd := editTestEnv(t)
	writeFixture(t, noopCwd, "f.txt", source)
	noopRef := seedReference(noopEnv, "f.txt", source, false)
	result, err := runPatch(t, noopEnv, style, profileInput("f.txt", noopRef, "PUT 1:\n+one\n"))
	if err != nil || string(result.Output) != "no_change\n" {
		t.Fatalf("valid no-op: %+v %v", result, err)
	}
	if shown, shownErr := noopEnv.Snapshots.Shown(noopRef); shownErr != nil || len(shown) != 0 {
		t.Fatalf("valid no-op changed the coverage of its reference: %v %v", shown, shownErr)
	}
	if actual := readFixture(t, noopCwd, "f.txt"); actual != source {
		t.Fatalf("valid no-op wrote %q", actual)
	}
}

func TestEnhancedObservedEditAndDeleteException(t *testing.T) {
	t.Run("E-01", requireObservedEditApplies)
	t.Run("E-11 FILE-02", requireUnseenFileDeletes)
}

func requireObservedEditApplies(t *testing.T) {
	env, cwd := editTestEnv(t)
	source := "one\ntwo\n"
	writeFixture(t, cwd, "f.txt", source)
	ref := seedReference(env, "f.txt", source, true)
	if _, err := runPatch(t, env, HashlineEnhanced, profileInput("f.txt", ref, "PUT 2:\n+TWO\n")); err != nil {
		t.Fatal(err)
	}
	if actual := readFixture(t, cwd, "f.txt"); actual != "one\nTWO\n" {
		t.Fatalf("observed edit wrote %q", actual)
	}
}

func requireUnseenFileDeletes(t *testing.T) {
	const source = "one\ntwo\n"
	deleteEnv, deleteCwd := editTestEnv(t)
	writeFixture(t, deleteCwd, "f.txt", source)
	deleteRef := seedReference(deleteEnv, "f.txt", source, false)
	if _, err := runPatch(t, deleteEnv, HashlineEnhanced, profileInput("f.txt", deleteRef, "REM")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(deleteCwd, "f.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("delete did not remove file: %v", err)
	}
}

func TestProfileNewFileCreationBytes(t *testing.T) {
	tests := []struct {
		name string
		body string
		want string
	}{{"blank", "+\n", ""}, {"no_final_lf", "+body", "body"}, {"trailing_blank", "+body\n+\n", "body\n"}, {"lf_and_crlf", "+first\r\n+second\r\n", "first\nsecond"}}
	for _, test := range tests {
		t.Run("SYN-07/"+test.name, func(t *testing.T) {
			env, cwd := editTestEnv(t)
			input := "[f.txt#NEW]\nPUT >$:\n" + test.body
			if _, err := runPatch(t, env, HashlineLight, input); err != nil {
				t.Fatal(err)
			}
			if actual := readFixture(t, cwd, "f.txt"); actual != test.want {
				t.Fatalf("created %q, want %q", actual, test.want)
			}
		})
	}
}

func TestProfileQuotedPathAndBodyRows(t *testing.T) {
	t.Run("SYN-02 SYN-04", profileQuotedPathAndBodyRows)
}

func profileQuotedPathAndBodyRows(t *testing.T) {
	env, cwd := editTestEnv(t)
	path := "odd @#].txt"
	quoted := snapshot.JSONString(path)
	input := "[" + quoted + "#NEW]\nPUT >$:\n++plus\n+-minus\n+```\n+[not-a-header]\n"
	if _, err := runPatch(t, env, HashlineEnhanced, input); err != nil {
		t.Fatal(err)
	}
	expected := "+plus\n-minus\n```\n[not-a-header]"
	if actual := readFixture(t, cwd, path); actual != expected {
		t.Fatalf("body %q, want %q", actual, expected)
	}
	hostile := "odd @#]\"\\.txt"
	hostileInput := "[" + snapshot.JSONString(hostile) + "#NEW]\nPUT >$:\n++plus\n+-minus\n+```\n+[not-a-header]\n"
	hostileEdits, parseErr := parse(HashlineEnhanced, hostileInput)
	if parseErr != nil {
		t.Fatal(parseErr)
	}
	if len(hostileEdits) != 1 {
		t.Fatalf("hostile edits %d, want 1", len(hostileEdits))
	}
	if hostileEdits[0].path != hostile {
		t.Fatalf("hostile path %q, want %q", hostileEdits[0].path, hostile)
	}
	if hostileEdits[0].body != expected {
		t.Fatalf("hostile body %q, want %q", hostileEdits[0].body, expected)
	}
}

func TestProfileGrammarRejections(t *testing.T) {
	t.Run("SYN-03 SYN-05", profileGrammarRejections)
}

func profileGrammarRejections(t *testing.T) {
	validRef := "r0123456789abcdef0123456789abcdef.1"
	inputs := []string{
		"[f.txt]\nPUT 1:\n+x\n",
		"[f.txt#A1B2]\nPUT 1:\n+x\n",
		"[f.txt@latest]\nPUT 1:\n+x\n",
		"[f.txt@" + validRef + "]\nPUT 1:\n",
		"[f.txt@" + validRef + "]\nPUT 3-2:\n+x\n",
		"*** Begin Patch\n[f.txt#NEW]\nPUT >$:\n+x\n",
	}
	for _, input := range inputs {
		if _, err := parseHashline(input, HashlineLight); err == nil {
			t.Fatalf("accepted invalid profile input %q", input)
		}
	}
}

func TestHashlineRangeAliasEquivalence(t *testing.T) {
	t.Run("SYN-01/one line", func(t *testing.T) {
		requireOneLocator(t, 2, 2, "PUT 2:\n+x\n", "PUT 2-2:\n+x\n", "PUT 2.=2:\n+x\n")
	})
	t.Run("SYN-01/endpoint is not a count", func(t *testing.T) {
		requireOneLocator(t, 2, 3, "PUT 2-3:\n+x\n", "PUT 2.=3:\n+x\n")
	})
	t.Run("SYN-01/CUT", func(t *testing.T) {
		requireOneLocator(t, 2, 3, "CUT 2-3\n", "CUT 2.=3\n")
	})
}

func requireOneLocator(t *testing.T, first, last int, forms ...string) {
	t.Helper()
	base := "[f.txt@r0123456789abcdef0123456789abcdef.1]\n"
	var want []edit
	for _, form := range forms {
		edits, err := parseHashline(base+form, HashlineLight)
		if err != nil {
			t.Fatal(err)
		}
		if len(edits) != 1 || edits[0].locator.first != first || edits[0].locator.last != last {
			t.Fatalf("%q produced %+v, want lines %d-%d", form, edits, first, last)
		}
		if want == nil {
			want = edits
		}
		if !reflect.DeepEqual(edits, want) {
			t.Fatalf("%q produced %+v, want the IR of %q: %+v", form, edits, forms[0], want)
		}
	}
}

func TestRawBytesAndNoopPreservation(t *testing.T) {
	t.Run("RAW-02", rawBytesAndNoopPreservation)
}

func rawBytesAndNoopPreservation(t *testing.T) {
	env, cwd := editTestEnv(t)
	source := append([]byte{0xef, 0xbb, 0xbf}, []byte("a\r\nb\nc")...)
	if err := os.WriteFile(filepath.Join(cwd, "f.txt"), source, 0o644); err != nil {
		t.Fatal(err)
	}
	ref := env.Snapshots.Put("f.txt", source, []snapshot.Range{{Start: 1, End: 3}})
	if _, err := runPatch(t, env, HashlineEnhanced, profileInput("f.txt", ref, "PUT 2:\n+B\n")); err != nil {
		t.Fatal(err)
	}
	actual, err := os.ReadFile(filepath.Join(cwd, "f.txt"))
	if err != nil {
		t.Fatal(err)
	}
	expected := append([]byte{0xef, 0xbb, 0xbf}, []byte("a\r\nB\nc")...)
	if !bytes.Equal(actual, expected) {
		t.Fatalf("raw bytes %v, want %v", actual, expected)
	}
}

func TestUnterminatedAppendExpandsFootprint(t *testing.T) {
	t.Run("RAW-03", unterminatedAppendExpandsFootprint)
}

func unterminatedAppendExpandsFootprint(t *testing.T) {
	env, cwd := editTestEnv(t)
	source := "a\nlast"
	writeFixture(t, cwd, "f.txt", source)
	ref := seedReference(env, "f.txt", source, true)
	if _, err := runPatch(t, env, HashlineEnhanced, profileInput("f.txt", ref, "PUT >$:\n+x\n")); err != nil {
		t.Fatal(err)
	}
	if actual := readFixture(t, cwd, "f.txt"); actual != "a\nlast\nx\n" {
		t.Fatalf("append %q", actual)
	}
	if _, err := runPatch(t, env, HashlineLight, profileInput("f.txt", ref, "PUT 2:\n+other\n")); err == nil {
		t.Fatal("unterminated append did not invalidate old final line")
	}
}

func TestDuplicateSectionsAndBatchConflicts(t *testing.T) {
	t.Run("BATCH-01 BATCH-04", duplicateSectionsAndBatchConflicts)
}

func duplicateSectionsAndBatchConflicts(t *testing.T) {
	env, cwd := editTestEnv(t)
	source := "one\ntwo\nthree\n"
	writeFixture(t, cwd, "f.txt", source)
	ref := seedReference(env, "f.txt", source, true)
	input := profileInput("f.txt", ref, "PUT 1:\n+ONE\n") + profileInput("f.txt", ref, "PUT 3:\n+THREE\n")
	if _, err := runPatch(t, env, HashlineEnhanced, input); err != nil {
		t.Fatal(err)
	}
	if actual := readFixture(t, cwd, "f.txt"); actual != "ONE\ntwo\nTHREE\n" {
		t.Fatalf("merged sections %q", actual)
	}
	conflictRef := seedReference(env, "f.txt", readFixture(t, cwd, "f.txt"), true)
	conflict := profileInput("f.txt", conflictRef, "PUT <2:\n+a\nPUT <2:\n+b\n")
	if _, err := runPatch(t, env, HashlineLight, conflict); err == nil {
		t.Fatal("same-gap inserts passed")
	}
	boundary := profileInput("f.txt", conflictRef, "PUT 2:\n+TWO\nPUT <3:\n+boundary\n")
	if _, err := runPatch(t, env, HashlineLight, boundary); err == nil {
		t.Fatal("insertion at edited boundary passed")
	}
}

func TestMixedNoopsApplyOnlyEffectiveChanges(t *testing.T) {
	t.Run("BATCH-06", mixedNoopsApplyOnlyEffectiveChanges)
}

func mixedNoopsApplyOnlyEffectiveChanges(t *testing.T) {
	env, cwd := editTestEnv(t)
	source := "one\ntwo\nthree\n"
	writeFixture(t, cwd, "f.txt", source)
	ref := seedReference(env, "f.txt", source, false)
	input := profileInput("f.txt", ref, "PUT 1:\n+one\nPUT 3:\n+THREE\n")
	result, err := runPatch(t, env, HashlineLight, input)
	if err != nil || !result.OK {
		t.Fatalf("mixed no-op: %+v %v", result, err)
	}
	if actual := readFixture(t, cwd, "f.txt"); actual != "one\ntwo\nTHREE\n" {
		t.Fatalf("mixed no-op result %q", actual)
	}
}

func TestBatchRefusalWritesNoValidPrefix(t *testing.T) {
	t.Run("BATCH-05", batchRefusalWritesNoValidPrefix)
}

func batchRefusalWritesNoValidPrefix(t *testing.T) {
	env, cwd := editTestEnv(t)
	writeFixture(t, cwd, "a.txt", "one\n")
	writeFixture(t, cwd, "b.txt", "two\n")
	refA := seedReference(env, "a.txt", "one\n", true)
	input := profileInput("a.txt", refA, "PUT 1:\n+ONE\n") + "[b.txt#A1B2]\nPUT 1:\n+TWO\n"
	if _, err := runPatch(t, env, HashlineLight, input); err == nil {
		t.Fatal("invalid second file passed")
	}
	if actual := readFixture(t, cwd, "a.txt"); actual != "one\n" {
		t.Fatalf("valid prefix wrote %q", actual)
	}
}

func TestCreateAndRenameApprovalRaces(t *testing.T) {
	env, cwd := editTestEnv(t)
	create := New("replace")
	plan, err := create.Plan(t.Context(), tool.Call{Args: jsontext.Value(`{"changes":[{"path":"new.txt","create":"new\n"}]}`)}, env)
	if err != nil {
		t.Fatal(err)
	}
	writeFixture(t, cwd, "new.txt", "competitor\n")
	if _, applyErr := plan.Apply(t.Context()); applyErr == nil {
		t.Fatal("creation clobbered racing destination")
	}
	if actual := readFixture(t, cwd, "new.txt"); actual != "competitor\n" {
		t.Fatalf("racing destination changed %q", actual)
	}
	writeFixture(t, cwd, "a.txt", "alpha\n")
	ref := seedReference(env, "a.txt", "alpha\n", true)
	input := profileInput("a.txt", ref, "MV b.txt")
	renamePlan, err := New("hashline-light").Plan(t.Context(), tool.Call{Args: jsontext.Value(snapshot.JSONString(input))}, boundEvidence(env, input))
	if err != nil {
		t.Fatal(err)
	}
	writeFixture(t, cwd, "b.txt", "competitor\n")
	if _, err := renamePlan.Apply(t.Context()); err == nil {
		t.Fatal("rename clobbered racing destination")
	}
	if actual := readFixture(t, cwd, "a.txt"); actual != "alpha\n" {
		t.Fatalf("rename source changed %q", actual)
	}
}

func TestMoveAfterEditInvalidatesOldPath(t *testing.T) {
	env, cwd := editTestEnv(t)
	source := "one\ntwo\n"
	writeFixture(t, cwd, "a.txt", source)
	ref := seedReference(env, "a.txt", source, true)
	input := profileInput("a.txt", ref, "PUT 1:\n+ONE\nMV b.txt")
	if _, err := runPatch(t, env, HashlineEnhanced, input); err != nil {
		t.Fatal(err)
	}
	if actual := readFixture(t, cwd, "b.txt"); actual != "ONE\ntwo\n" {
		t.Fatalf("rename destination %q", actual)
	}
	if _, err := os.Stat(filepath.Join(cwd, "a.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("rename source remains: %v", err)
	}
	writeFixture(t, cwd, "a.txt", source)
	if _, err := runPatch(t, env, HashlineLight, profileInput("a.txt", ref, "PUT 1:\n+again\n")); err == nil {
		t.Fatal("old-path reference followed rename")
	}
}

func TestHashlineRejectsSymbolOperations(t *testing.T) {
	cases := []struct {
		op      string
		message string
	}{
		{"PUT 2*:\n+x\n", "block ops (N*) are not supported"},
		{"CUT 2*\n", ""},
		{"PUT >2*:\n+x\n", ""},
	}
	for _, style := range []Style{Hashline, HashlineLight, HashlineEnhanced} {
		for _, item := range cases {
			requireSymbolOpRejected(t, style, item.op, item.message)
		}
		requireLineRangeControlAccepted(t, style)
	}
}

func requireSymbolOpRejected(t *testing.T, style Style, op, message string) {
	t.Helper()
	source := "one\ntwo\nthree\n"
	env, cwd := editTestEnv(t)
	writeFixture(t, cwd, "f.txt", source)
	proof := styleProofFor(env, style, source)
	_, err := runPatch(t, env, style, renderHashline("f.txt", nil, proof.ref)+op)
	if err == nil {
		t.Fatalf("%s with %q: symbol op accepted", style, op)
	}
	if message != "" && !strings.Contains(err.Error(), message) {
		t.Fatalf("%s with %q: error %q", style, op, err.Error())
	}
	if actual := readFixture(t, cwd, "f.txt"); actual != source {
		t.Fatalf("%s with %q: fixture changed to %q", style, op, actual)
	}
}

func requireLineRangeControlAccepted(t *testing.T, style Style) {
	t.Helper()
	source := "one\ntwo\nthree\n"
	env, cwd := editTestEnv(t)
	writeFixture(t, cwd, "f.txt", source)
	proof := styleProofFor(env, style, source)
	if _, err := runPatch(t, env, style, renderHashline("f.txt", nil, proof.ref)+"PUT 2:\n+x\n"); err != nil {
		t.Fatalf("%s: line range control %v", style, err)
	}
	if actual := readFixture(t, cwd, "f.txt"); actual != "one\nx\nthree\n" {
		t.Fatalf("%s: line range control wrote %q", style, actual)
	}
}

func TestPatchSchemaOffersNoStyleArgument(t *testing.T) {
	control := schemaPropertyNames(map[string]any{
		"properties": map[string]any{
			"changes": map[string]any{
				"items": map[string]any{"properties": map[string]any{"style": map[string]any{}}},
			},
		},
	})
	if !slices.Contains(control, "style") {
		t.Fatalf("walk missed a nested style property: %v", control)
	}
	for _, style := range []Style{Anchor, Replace, Hashline, HashlineLight, HashlineEnhanced, ApplyPatch} {
		requireSchemaWithoutStyleArgument(t, style)
	}
}

func requireSchemaWithoutStyleArgument(t *testing.T, style Style) {
	t.Helper()
	spec := New(string(style)).Spec()
	var schema any
	if err := json.Unmarshal([]byte(spec.Schema), &schema); err != nil {
		t.Fatalf("%s: schema decode %v", style, err)
	}
	names := schemaPropertyNames(schema)
	if len(names) == 0 {
		t.Fatalf("%s: schema declares no property", style)
	}
	for _, banned := range []string{"style", "edit_style"} {
		if slices.Contains(names, banned) {
			t.Fatalf("%s: schema offers %q", style, banned)
		}
	}
}

func schemaPropertyNames(value any) []string {
	var names []string
	switch node := value.(type) {
	case map[string]any:
		if properties, ok := node["properties"].(map[string]any); ok {
			names = slices.AppendSeq(names, maps.Keys(properties))
		}
		for _, child := range node {
			names = append(names, schemaPropertyNames(child)...)
		}
	case []any:
		for _, child := range node {
			names = append(names, schemaPropertyNames(child)...)
		}
	}
	return names
}

func TestApprovalGapDriftRejectsPreparedPlan(t *testing.T) {
	env, cwd := editTestEnv(t)
	writeFixture(t, cwd, "f.txt", "before\n")
	editor := New("replace")
	plan, err := editor.Plan(t.Context(), tool.Call{Args: jsontext.Value(`{"changes":[{"path":"f.txt","old":"before","new":"after"}]}`)}, env)
	if err != nil {
		t.Fatal(err)
	}
	writeFixture(t, cwd, "f.txt", "drift\n")
	if _, err := plan.Apply(t.Context()); err == nil {
		t.Fatal("approval-gap drift committed")
	} else if err.Error() != "patch: f.txt changed while you were approving. Nothing was written. Try again" {
		t.Fatalf("approval-gap drift error %q", err.Error())
	}
	if actual := readFixture(t, cwd, "f.txt"); actual != "drift\n" {
		t.Fatalf("drift overwritten %q", actual)
	}
}

func TestCancellationBeforeFirstMutation(t *testing.T) {
	env, cwd := editTestEnv(t)
	writeFixture(t, cwd, "f.txt", "before\n")
	editor := New("replace")
	plan, err := editor.Plan(t.Context(), tool.Call{Args: jsontext.Value(`{"changes":[{"path":"f.txt","old":"before","new":"after"}]}`)}, env)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := plan.Apply(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation error %v", err)
	}
	if actual := readFixture(t, cwd, "f.txt"); actual != "before\n" {
		t.Fatalf("cancelled write changed %q", actual)
	}
	if residue, err := filepath.Glob(filepath.Join(cwd, "*.dalgona-*")); err != nil || len(residue) != 0 {
		t.Fatalf("cancelled write left staging residue %v: %v", residue, err)
	}
}

func TestUnchangedFileMode(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("mode check is not meaningful as root")
	}
	env, cwd := editTestEnv(t)
	path := filepath.Join(cwd, "f.txt")
	writeFixture(t, cwd, "f.txt", "before\n")
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := runPatch(t, env, Replace, `{"changes":[{"path":"f.txt","old":"before","new":"after"}]}`); err != nil {
		t.Fatal(err)
	}
	if actual := readFixture(t, cwd, "f.txt"); actual != "after\n" {
		t.Fatalf("content = %q, want %q", actual, "after\n")
	}
}

func TestSpecNames(t *testing.T) {
	for _, style := range []Style{Anchor, Replace, Hashline, HashlineLight, HashlineEnhanced, ApplyPatch} {
		spec := New(string(style)).Spec()
		wantName, wantFreeform := "patch", false
		if style == ApplyPatch {
			wantName, wantFreeform = "apply_patch", true
		}
		if spec.Name != wantName || spec.Freeform != wantFreeform {
			t.Fatalf("%s spec %+v", style, spec)
		}
		if strings.Contains(spec.Description, "N*") {
			t.Fatalf("%s description advertises removed symbol grammar", style)
		}
	}
}

func remDisplayExceptionStated(description string) bool {
	for sentence := range strings.SplitSeq(strings.ReplaceAll(description, "\n", " "), ". ") {
		if strings.Contains(sentence, "REM") && (strings.Contains(sentence, "every line") || strings.Contains(sentence, "every-line")) {
			return true
		}
	}
	return false
}

func TestProfileDescriptionsStateRemDisplayException(t *testing.T) {
	for _, style := range []Style{HashlineLight, HashlineEnhanced} {
		if !remDisplayExceptionStated(New(string(style)).Spec().Description) {
			t.Errorf("%s description does not state that REM needs no every-line delivery", style)
		}
	}
	if remDisplayExceptionStated(New(string(Replace)).Spec().Description) {
		t.Error("replace description states a REM display exception")
	}
	if remDisplayExceptionStated("REM deletes a file. Each replaced line needs coverage.") {
		t.Error("a sentence without the display exception passed the predicate")
	}
}

func TestRemoveLineHoldsOnlyTheWord(t *testing.T) {
	syntax := rejected(tool.ReasonInvalidSyntax, tool.ErrClassParse)
	for _, operation := range []string{"REM x\n", "REM \n", "REM\t\n"} {
		eachProfile(t, "C10/"+strconv.Quote(operation), func(t *testing.T, style Style) {
			f := newRowFixture(t, "one\ntwo\n")
			_, err := runPatch(t, f.env, style, profileInput("f.txt", f.ref, operation))
			requireCase(t, outcomeCase{contains: "expected PUT, CUT, REM, or MV", want: syntax}, style, err)
			f.requireBytes(t, "one\ntwo\n")
		})
	}
}

func TestQuotedRenameDestinationIsDecodedOnce(t *testing.T) {
	eachProfile(t, "C04", func(t *testing.T, style Style) {
		f := newRowFixture(t, "one\ntwo\n")
		if _, err := runPatch(t, f.env, style, profileInput("f.txt", f.ref, "MV \"new path.rs\"\n")); err != nil {
			t.Fatal(err)
		}
		if actual := readFixture(t, f.cwd, "new path.rs"); actual != "one\ntwo\n" {
			t.Fatalf("new path.rs holds %q", actual)
		}
		if _, err := os.Lstat(filepath.Join(f.cwd, "f.txt")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("the source stays after the rename: %v", err)
		}
	})
}

func TestOneOuterFenceIsRemovedAndInnerFencesStay(t *testing.T) {
	for _, opening := range []string{"```\n", "```text\n"} {
		eachProfile(t, "C04/"+strconv.Quote(opening), func(t *testing.T, style Style) {
			f := newRowFixture(t, "one\ntwo\n")
			input := opening + profileInput("f.txt", f.ref, "PUT 1:\n+```\n+inner\n+```\n") + "```\n"
			if _, err := runPatch(t, f.env, style, input); err != nil {
				t.Fatal(err)
			}
			f.requireBytes(t, "```\ninner\n```\ntwo\n")
		})
	}
}
