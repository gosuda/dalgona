package patch

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/tool"
	"github.com/gosuda/dalgona/internal/dal/tool/snapshot"
)

const (
	targetChanged  = "is stale: snapshot: target changed. Read again"
	gapChanged     = "is stale: snapshot: gap changed. Read again"
	bindingRefusal = "snapshot: reference binding mismatch"
)

type rowFixture struct {
	env tool.Env
	cwd string
	ref string
}

func newRowFixture(t *testing.T, source string) *rowFixture {
	t.Helper()
	env, cwd := editTestEnv(t)
	writeFixture(t, cwd, "f.txt", source)
	return &rowFixture{env: env, cwd: cwd, ref: seedReference(env, "f.txt", source, true)}
}

func (f *rowFixture) apply(t *testing.T, style Style, operations, want string) {
	t.Helper()
	if _, err := runPatch(t, f.env, style, profileInput("f.txt", f.ref, operations)); err != nil {
		t.Fatalf("%q: %v", operations, err)
	}
	f.requireBytes(t, want)
}

func (f *rowFixture) refuse(t *testing.T, style Style, operations, text string) {
	t.Helper()
	before := readFixture(t, f.cwd, "f.txt")
	_, err := runPatch(t, f.env, style, profileInput("f.txt", f.ref, operations))
	if err == nil || !strings.Contains(err.Error(), text) {
		t.Fatalf("%q: error %v, want text %q", operations, err, text)
	}
	f.requireBytes(t, before)
}

func (f *rowFixture) requireBytes(t *testing.T, want string) {
	t.Helper()
	if actual := readFixture(t, f.cwd, "f.txt"); actual != want {
		t.Fatalf("f.txt holds %q, want %q", actual, want)
	}
}

func eachProfile(t *testing.T, rows string, run func(t *testing.T, style Style)) {
	t.Helper()
	for _, style := range profileStyles {
		t.Run(rows+"/"+string(style), func(t *testing.T) { run(t, style) })
	}
}

func TestEqualTextElsewhereIsNotTheTarget(t *testing.T) {
	rows := map[Style]string{HashlineLight: "MAP-07", HashlineEnhanced: "MAP-07 E-07"}
	for _, style := range profileStyles {
		t.Run(rows[style]+"/"+string(style), func(t *testing.T) {
			f := newRowFixture(t, "target\nkeep\n")
			f.apply(t, HashlineLight, "PUT 1:\n+changed\n", "changed\nkeep\n")
			f.apply(t, HashlineLight, "PUT >$:\n+target\n", "changed\nkeep\ntarget\n")
			f.refuse(t, style, "PUT 1:\n+hit\n", targetChanged)
		})
	}
}

func TestRecordedOccurrenceIsTheTarget(t *testing.T) {
	eachProfile(t, "MAP-08", func(t *testing.T, style Style) {
		f := newRowFixture(t, "dup\nmid\ndup\n")
		f.apply(t, HashlineLight, "PUT <1:\n+dup\n", "dup\ndup\nmid\ndup\n")
		f.apply(t, style, "PUT 1:\n+first\n", "dup\nfirst\nmid\ndup\n")
		f.apply(t, style, "PUT 3:\n+third\n", "dup\nfirst\nmid\nthird\n")
	})
}

func TestBroadReplacementReplacesRepeatedLines(t *testing.T) {
	eachProfile(t, "MAP-10", func(t *testing.T, style Style) {
		f := newRowFixture(t, "a\nb\nc\n")
		f.apply(t, HashlineLight, "PUT 1-3:\n+x\n+b\n+y\n", "x\nb\ny\n")
		f.refuse(t, style, "PUT 2:\n+B\n", targetChanged)
	})
}

func TestOneCommitWithTwoSplicesMapsLaterTargets(t *testing.T) {
	eachProfile(t, "MAP-11", func(t *testing.T, style Style) {
		f := newRowFixture(t, "l1\nl2\nl3\nl4\nl5\nl6\n")
		f.apply(t, HashlineLight, "PUT <2:\n+n1\n+n2\nCUT 5\n", "l1\nn1\nn2\nl2\nl3\nl4\nl6\n")
		f.refuse(t, style, "PUT 5:\n+x\n", targetChanged)
		f.refuse(t, style, "PUT 4-6:\n+x\n", targetChanged)
		f.apply(t, style, "PUT 3-4:\n+L3\n+L4\nPUT 6:\n+L6\n", "l1\nn1\nn2\nl2\nL3\nL4\nL6\n")
	})
}

func TestGapConflictsWhenANeighborChanges(t *testing.T) {
	eachProfile(t, "GAP-02/left neighbor", func(t *testing.T, style Style) {
		f := newRowFixture(t, "one\ntwo\nthree\n")
		f.apply(t, HashlineLight, "PUT 2:\n+TWO\n", "one\nTWO\nthree\n")
		f.refuse(t, style, "PUT <3:\n+x\n", gapChanged)
	})
	eachProfile(t, "GAP-02/right neighbor", func(t *testing.T, style Style) {
		f := newRowFixture(t, "one\ntwo\nthree\n")
		f.apply(t, HashlineLight, "PUT 2:\n+TWO\n", "one\nTWO\nthree\n")
		f.refuse(t, style, "PUT >1:\n+x\n", gapChanged)
	})
	eachProfile(t, "GAP-02/removed neighbor", func(t *testing.T, style Style) {
		f := newRowFixture(t, "one\ntwo\nthree\n")
		f.apply(t, HashlineLight, "CUT 3\n", "one\ntwo\n")
		f.refuse(t, style, "PUT <3:\n+x\n", gapChanged)
	})
}

type framedOperation struct {
	name string
	rows []string
	want []string
}

type framingKind struct {
	name  string
	eol   string
	final bool
}

func TestFramingDoesNotChangeSourceBytes(t *testing.T) {
	operations := []framedOperation{
		{"replace", []string{"PUT 2:", "+TWO"}, []string{"one", "TWO", "three"}},
		{"insert before a line", []string{"PUT <2:", "+x"}, []string{"one", "x", "two", "three"}},
		{"append", []string{"PUT >$:", "+x"}, []string{"one", "two", "three", "x"}},
		{"replace with an empty row", []string{"PUT 2:", "+"}, []string{"one", "", "three"}},
	}
	framings := []framingKind{
		{"LF", "\n", true},
		{"CRLF", "\r\n", true},
		{"LF and no final line break", "\n", false},
		{"CRLF and no final line break", "\r\n", false},
	}
	sources := map[string]string{"LF": "\n", "CRLF": "\r\n"}
	for sourceName, sourceEOL := range sources {
		for _, operation := range operations {
			for _, framing := range framings {
				t.Run("SYN-06/"+operation.name+"/"+framing.name+"/"+sourceName+" source", func(t *testing.T) {
					requireFramedResult(t, sourceEOL, operation, framing)
				})
			}
		}
	}
}

func requireFramedResult(t *testing.T, sourceEOL string, operation framedOperation, framing framingKind) {
	t.Helper()
	f := newRowFixture(t, strings.Join([]string{"one", "two", "three"}, sourceEOL)+sourceEOL)
	input := strings.Join(append([]string{"[f.txt@" + f.ref + "]"}, operation.rows...), framing.eol)
	if framing.final {
		input += framing.eol
	}
	if _, err := runPatch(t, f.env, HashlineLight, input); err != nil {
		t.Fatal(err)
	}
	f.requireBytes(t, strings.Join(operation.want, sourceEOL)+sourceEOL)
}

func TestBodyLengthIsIndependentOfTheRange(t *testing.T) {
	t.Run("SYN-08/two lines become one", func(t *testing.T) {
		newRowFixture(t, "one\ntwo\nthree\n").apply(t, HashlineLight, "PUT 2-3:\n+x\n", "one\nx\n")
	})
	t.Run("SYN-08/one line becomes three", func(t *testing.T) {
		newRowFixture(t, "one\ntwo\nthree\n").apply(t, HashlineLight, "PUT 2:\n+a\n+b\n+c\n", "one\na\nb\nc\nthree\n")
	})
}

func TestRefusedHeadersAndShapesWriteNothing(t *testing.T) {
	foreign := snapshot.New().Put("f.txt", []byte("one\ntwo\nthree\n"), nil)
	cases := []struct{ name, input string }{
		{"SYN-03 L-07/tagless header", "[f.txt]\nPUT 1:\n+x\n"},
		{"SYN-03/old tag header", "[f.txt#A1B2]\nPUT 1:\n+x\n"},
		{"SYN-03/latest", "[f.txt@latest]\nPUT 1:\n+x\n"},
		{"SYN-03 REF-03/reference of another store", "[f.txt@" + foreign + "]\nPUT 1:\n+x\n"},
		{"SYN-05/empty PUT", "[f.txt@{ref}]\nPUT 1:\n"},
		{"SYN-05/reversed range", "[f.txt@{ref}]\nPUT 3-2:\n+x\n"},
		{"SYN-05/count used as endpoint", "[f.txt@{ref}]\nPUT 2.=1:\n+x\n"},
		{"SYN-05/envelope without its end", "*** Begin Patch\n[f.txt@{ref}]\nPUT 1:\n+x\n"},
		{"SYN-05/envelope without its begin", "[f.txt@{ref}]\nPUT 1:\n+x\n*** End Patch"},
	}
	for _, item := range cases {
		eachProfile(t, item.name, func(t *testing.T, style Style) {
			f := newRowFixture(t, "one\ntwo\nthree\n")
			input := strings.ReplaceAll(item.input, "{ref}", f.ref)
			if _, err := runPatch(t, f.env, style, input); err == nil {
				t.Fatalf("accepted %q", input)
			}
			f.requireBytes(t, "one\ntwo\nthree\n")
		})
	}
}

func TestAdjacentEditsApplyTogether(t *testing.T) {
	eachProfile(t, "BATCH-03", func(t *testing.T, style Style) {
		f := newRowFixture(t, "one\ntwo\nthree\n")
		f.apply(t, style, "PUT 1:\n+ONE\nPUT 2:\n+TWO\n", "ONE\nTWO\nthree\n")
	})
}

func TestConsumersKeepSeparateEvidence(t *testing.T) {
	eachProfile(t, "OBS-09/evaluator read serves the next evaluator call only", func(t *testing.T, style Style) {
		f := newRowFixture(t, "one\ntwo\n")
		f.env.Snapshots.Bind(f.ref, snapshot.ConsumerEvaluator, 5)
		f.env.Evidence = snapshot.Evidence{Consumer: snapshot.ConsumerModel, Cutoff: 9}
		f.refuse(t, style, "PUT 1:\n+uno\n", bindingRefusal)
		f.env.Evidence = snapshot.Evidence{Consumer: snapshot.ConsumerEvaluator, Cutoff: 4}
		f.refuse(t, style, "PUT 1:\n+uno\n", "snapshot: unknown reference")
		f.env.Evidence = snapshot.Evidence{Consumer: snapshot.ConsumerEvaluator, Cutoff: 5}
		f.apply(t, style, "PUT 1:\n+uno\n", "uno\ntwo\n")
	})
	t.Run("OBS-08 E-05 REF-02/another consumer observed the same bytes", func(t *testing.T) {
		const source = "one\ntwo\n"
		f := newRowFixture(t, source)
		f.env.Snapshots.Bind(f.ref, "subagent", 3)
		own := seedReference(f.env, "f.txt", source, false)
		f.env.Snapshots.Bind(own, snapshot.ConsumerModel, 3)
		f.env.Evidence = snapshot.Evidence{Consumer: snapshot.ConsumerModel, Cutoff: 9}
		_, err := runPatch(t, f.env, HashlineEnhanced, profileInput("f.txt", own, "PUT 2:\n+TWO\n"))
		if err == nil || !strings.HasSuffix(err.Error(), "need prior observation. Read them, then resend") {
			t.Fatalf("the model used rows that only the subagent saw: %v", err)
		}
		f.requireBytes(t, source)
		_, err = runPatch(t, f.env, HashlineEnhanced, profileInput("f.txt", f.ref, "PUT 2:\n+TWO\n"))
		if err == nil || !strings.Contains(err.Error(), bindingRefusal) || strings.Contains(err.Error(), "two") {
			t.Fatalf("the model used the subagent reference or saw its rows: %v", err)
		}
		f.requireBytes(t, source)
	})
}

func TestEnhancedRefusalDoesNotFallBackToLight(t *testing.T) {
	t.Run("COMPAT-04", func(t *testing.T) {
		const source = "one\ntwo\n"
		env, cwd := editTestEnv(t)
		writeFixture(t, cwd, "f.txt", source)
		ref := seedReference(env, "f.txt", source, false)
		_, err := runPatch(t, env, HashlineEnhanced, profileInput("f.txt", ref, "PUT 2:\n+TWO\n"))
		var failure *tool.OutcomeError
		if !errors.As(err, &failure) {
			t.Fatalf("error %v carries no outcome", err)
		}
		want := tool.Outcome{
			Style: string(HashlineEnhanced), Version: 1, Status: tool.StatusNeedsContext, Commit: tool.CommitNone,
			Reason: tool.ReasonUnobservedRange, Class: tool.ErrClassProof,
		}
		got := failure.Outcome
		got.Recovery = nil
		requireOutcomeValue(t, got, want, err)
		if actual := readFixture(t, cwd, "f.txt"); actual != source {
			t.Fatalf("the refused Enhanced edit wrote %q", actual)
		}
		if _, lightErr := runPatch(t, env, HashlineLight, profileInput("f.txt", ref, "PUT 2:\n+TWO\n")); lightErr != nil {
			t.Fatalf("control: Light refuses the same edit, so a fallback would not show: %v", lightErr)
		}
	})
}

func TestPendingPlanHoldsNoPathLock(t *testing.T) {
	eachProfile(t, "AUTH-03", func(t *testing.T, style Style) {
		f := newOutcomeFixture(t)
		pending, err := f.plan(t, style, "[f.txt@{ref}]\nPUT 1:\n+uno\n")
		if err != nil {
			t.Fatal(err)
		}
		defer pending.Discard()
		if later := f.run(t, style, "[f.txt@{ref2}]\nPUT 3:\n+tres\n"); later != nil {
			t.Fatalf("an edit of the same path waited on the pending plan or failed: %v", later)
		}
		if post := string(pending.Files[0].Post); post != "uno\ntwo\nthree\n" {
			t.Fatalf("the pending plan changed to %q", post)
		}
		_, err = pending.Apply(t.Context())
		if err == nil || !strings.HasSuffix(err.Error(), "patch: f.txt changed while you were approving. Nothing was written. Try again") {
			t.Fatalf("the old plan applied over a later edit: %v", err)
		}
		if actual := readFixture(t, f.cwd, "f.txt"); actual != "one\ntwo\ntres\n" {
			t.Fatalf("f.txt holds %q, want the later edit only", actual)
		}
	})
}

func TestNewFileDoesNotClobberARacingCreator(t *testing.T) {
	eachProfile(t, "FILE-01", func(t *testing.T, style Style) {
		f := newOutcomeFixture(t)
		plan, err := f.plan(t, style, "[g.txt#NEW]\nPUT >$:\n+mine\n")
		if err != nil {
			t.Fatal(err)
		}
		writeFixture(t, f.cwd, "g.txt", "theirs\n")
		if _, err := plan.Apply(t.Context()); err == nil {
			t.Fatal("NEW replaced a file that another creator made")
		}
		if actual := readFixture(t, f.cwd, "g.txt"); actual != "theirs\n" {
			t.Fatalf("g.txt holds %q, want the other creator's bytes", actual)
		}
	})
}

func TestRefusedRenameLeavesTheSource(t *testing.T) {
	cases := []struct{ name, destination string }{
		{"FILE-04/destination exists", "h.txt"},
		{"FILE-04/destination escapes the workspace", "../escaped.txt"},
	}
	for _, item := range cases {
		eachProfile(t, item.name, func(t *testing.T, style Style) {
			f := newOutcomeFixture(t)
			if err := f.run(t, style, "[f.txt@{ref}]\nPUT 1:\n+uno\nMV "+item.destination+"\n"); err == nil {
				t.Fatalf("rename to %s passed", item.destination)
			}
			for _, name := range []string{"f.txt", "h.txt"} {
				if actual := readFixture(t, f.cwd, name); actual != outcomeSource {
					t.Fatalf("%s holds %q after the refused rename", name, actual)
				}
			}
			if _, err := os.Stat(filepath.Join(f.cwd, "..", "escaped.txt")); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("the refused rename left a file outside the workspace: %v", err)
			}
		})
	}
}

func TestUnframedBodyRowsAreCompleteLines(t *testing.T) {
	eachProfile(t, "SYN-06 MAP-01/insert then a mapped edit", func(t *testing.T, style Style) {
		f := newRowFixture(t, "one\ntwo\nthree\nfour\n")
		f.apply(t, style, "PUT <2:\n+x", "one\nx\ntwo\nthree\nfour\n")
		f.apply(t, style, "PUT 3:\n+THREE", "one\nx\ntwo\nTHREE\nfour\n")
	})
	eachProfile(t, "SYN-06 MAP-01/replace then a mapped edit", func(t *testing.T, style Style) {
		f := newRowFixture(t, "one\ntwo\nthree\nfour\n")
		f.apply(t, style, "PUT 2:\n+x", "one\nx\nthree\nfour\n")
		f.apply(t, style, "PUT 3:\n+THREE", "one\nx\nTHREE\nfour\n")
	})
	eachProfile(t, "SYN-06/source without a final line break", func(t *testing.T, style Style) {
		f := newRowFixture(t, "one\ntwo")
		f.apply(t, style, "PUT 1:\n+ONE", "ONE\ntwo")
		f.apply(t, style, "PUT 2:\n+TWO", "ONE\nTWO")
	})
}

func TestIdentityEditsDoNotConflict(t *testing.T) {
	eachProfile(t, "BATCH-04 BATCH-06/identity range over an effective edit", func(t *testing.T, style Style) {
		f := newRowFixture(t, "one\ntwo\nthree\n")
		f.apply(t, style, "PUT 1-2:\n+one\n+two\nPUT 2:\n+TWO\n", "one\nTWO\nthree\n")
	})
	eachProfile(t, "BATCH-04 BATCH-06/insertion at the boundary of an identity edit", func(t *testing.T, style Style) {
		f := newRowFixture(t, "one\ntwo\nthree\n")
		f.apply(t, style, "PUT 2:\n+two\nPUT <3:\n+x\n", "one\ntwo\nx\nthree\n")
	})
	eachProfile(t, "BATCH-04/effective edits still conflict", func(t *testing.T, style Style) {
		f := newRowFixture(t, "one\ntwo\nthree\n")
		f.refuse(t, style, "PUT 1-2:\n+a\n+b\nPUT 2:\n+TWO\n", "overlap in f.txt")
		f.refuse(t, style, "PUT 2:\n+TWO\nPUT <3:\n+x\n", "conflicting insertion gaps in f.txt")
	})
}

func TestTwoSpellingsOfOneFileMergeUnderOneReference(t *testing.T) {
	eachProfile(t, "BATCH-01", func(t *testing.T, style Style) {
		f := newRowFixture(t, "one\ntwo\nthree\n")
		input := profileInput("f.txt", f.ref, "PUT 1:\n+ONE\n") + profileInput("./f.txt", f.ref, "PUT 3:\n+THREE\n")
		if _, err := runPatch(t, f.env, style, input); err != nil {
			t.Fatal(err)
		}
		f.requireBytes(t, "ONE\ntwo\nTHREE\n")
	})
}

func exhaustReferences(t *testing.T, store *snapshot.Store) {
	t.Helper()
	data := []byte("x\n")
	last := snapshot.Entry{Ref: "r" + strings.Repeat("0", 32) + ".3w5e11264sgsf", Path: "last.txt", Blob: snapshot.Digest(data), Revision: 1, Epoch: 1}
	if err := store.Restore(last.Meta(), data); err != nil {
		t.Fatal(err)
	}
	if ref := store.Put("probe.txt", data, nil); ref != "" {
		t.Fatalf("the store still issues references: %s", ref)
	}
}

func TestCommitWithoutAFreshReferenceAsksForARead(t *testing.T) {
	eachProfile(t, "MEM-06", func(t *testing.T, style Style) {
		f := newRowFixture(t, "one\ntwo\n")
		exhaustReferences(t, f.env.Snapshots)
		result, err := runPatch(t, f.env, style, profileInput("f.txt", f.ref, "PUT 1:\n+uno\n"))
		if err != nil || !result.OK {
			t.Fatalf("commit: %+v %v", result, err)
		}
		f.requireBytes(t, "uno\ntwo\n")
		output := string(result.Output)
		if !strings.HasSuffix(output, "1:uno\n2:two\npatch: f.txt has no new reference. Read it again before the next edit\n") {
			t.Fatalf("output %q lacks the read instruction", output)
		}
		if strings.Contains(output, "@") {
			t.Fatalf("output %q carries a reference", output)
		}
	})
}

func TestInsertAfterAnUnterminatedFinalLineKeepsItsLine(t *testing.T) {
	cases := []struct{ name, source, operations, want string }{
		{"PUT >$ without a final framing line break", "one\ntwo", "PUT >$:\n+x", "one\ntwo\nx"},
		{"PUT >$ with a final framing line break", "one\ntwo", "PUT >$:\n+x\n", "one\ntwo\nx\n"},
		{"PUT >N on the final line", "one\ntwo", "PUT >2:\n+x\n", "one\ntwo\nx\n"},
		{"CRLF source", "one\r\ntwo", "PUT >$:\n+x", "one\r\ntwo\r\nx"},
		{"single unterminated line", "one", "PUT >1:\n+x\n+y", "one\nx\ny"},
	}
	for _, item := range cases {
		eachProfile(t, "RAW-03 SYN-06/"+item.name, func(t *testing.T, style Style) {
			f := newRowFixture(t, item.source)
			f.apply(t, style, item.operations, item.want)
		})
	}
	eachProfile(t, "RAW-03 MAP-01/a mapped edit before the appended rows", func(t *testing.T, style Style) {
		f := newRowFixture(t, "one\ntwo")
		f.apply(t, style, "PUT >$:\n+x", "one\ntwo\nx")
		f.apply(t, style, "PUT 1:\n+ONE", "ONE\ntwo\nx")
	})
}
