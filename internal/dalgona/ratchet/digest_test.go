package ratchet

import (
	"testing"
	"time"
)

func mustHash(t *testing.T, f *flow, paths []string) string {
	t.Helper()
	got, _, err := f.hashPaths(paths)
	if err != nil {
		t.Fatalf("hashPaths(%v): %v", paths, err)
	}
	return got
}

func TestHashPaths(t *testing.T) {
	t.Parallel()
	t.Run("directory ordering and content sensitivity", testHashPathsDirectorySensitivity)
	t.Run("missing paths stay distinct from each other and empty files", testHashPathsMissingDistinct)
}

func testHashPathsDirectorySensitivity(t *testing.T) {
	t.Parallel()
	f := newWorkspace(t, map[string]string{"cases.txt": "a\n", "d/x": "1", "d/y": "2"})
	base := mustHash(t, f, []string{"d", "cases.txt"})
	if again := mustHash(t, f, []string{"cases.txt", "d", "d"}); again != base {
		t.Fatalf("reordered/duplicate hash = %s, want %s", again, base)
	}
	if err := f.root.WriteFile("d/x", []byte("9"), 0o600); err != nil {
		t.Fatal(err)
	}
	edited := mustHash(t, f, []string{"d", "cases.txt"})
	if edited == base {
		t.Fatal("editing nested file did not change directory hash")
	}
	if err := f.root.WriteFile("d/z", []byte("3"), 0o600); err != nil {
		t.Fatal(err)
	}
	if added := mustHash(t, f, []string{"d", "cases.txt"}); added == edited {
		t.Fatal("adding nested file did not change directory hash")
	}
}

func testHashPathsMissingDistinct(t *testing.T) {
	t.Parallel()
	f := newWorkspace(t, nil)
	missingA := mustHash(t, f, []string{"gone-a.txt"})
	missingB := mustHash(t, f, []string{"gone-b.txt"})
	emptyList := mustHash(t, f, nil)
	if missingA == missingB || missingA == emptyList {
		t.Fatalf("missing hashes collided: a=%s b=%s empty=%s", missingA, missingB, emptyList)
	}
	if err := f.root.WriteFile("gone-a.txt", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if existingEmpty := mustHash(t, f, []string{"gone-a.txt"}); existingEmpty == missingA {
		t.Fatal("existing empty file matched missing-path hash")
	}
}

func basePlanState() state {
	return state{
		Goal:        goal{Target: "score", Direction: "higher", Hold: []string{"latency_s"}, Directions: map[string]string{"latency_s": "lower"}},
		Reps:        2,
		Stop:        stopRule{Plateau: 3, Rounds: 10},
		Command:     "run {variant}",
		ChangePaths: []string{"p.md"},
		OffLimits:   []string{"notes.md"},
		TrainIDs:    []string{"a", "b", "c"},
		TestIDs:     []string{"d"},
		SplitSeed:   7,
	}
}

func mustPlanDigest(t *testing.T, f *flow, s *state) string {
	t.Helper()
	got, err := f.digest(s, "plan")
	if err != nil {
		t.Fatalf("plan digest: %v", err)
	}
	return got
}

func TestPlanDigest(t *testing.T) {
	t.Parallel()
	f := newWorkspace(t, nil)
	base := basePlanState()
	baseSum := mustPlanDigest(t, f, &base)
	mutations := map[string]func(*state){
		"target":       func(s *state) { s.Goal.Target = "acc" },
		"direction":    func(s *state) { s.Goal.Direction = "lower" },
		"hold":         func(s *state) { s.Goal.Hold = []string{"cost"} },
		"directions":   func(s *state) { s.Goal.Directions = map[string]string{"latency_s": "higher"} },
		"reps":         func(s *state) { s.Reps = 3 },
		"plateau":      func(s *state) { s.Stop.Plateau = 4 },
		"rounds":       func(s *state) { s.Stop.Rounds = 12 },
		"command":      func(s *state) { s.Command = "eval {variant}" },
		"change_paths": func(s *state) { s.ChangePaths = []string{"q.md"} },
		"off_limits":   func(s *state) { s.OffLimits = []string{"other.md"} },
		"train_ids":    func(s *state) { s.TrainIDs = []string{"a", "b"} },
		"test_ids":     func(s *state) { s.TestIDs = []string{"e"} },
		"split_seed":   func(s *state) { s.SplitSeed = 8 },
	}
	for name, mutate := range mutations {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			changed := basePlanState()
			mutate(&changed)
			if got := mustPlanDigest(t, f, &changed); got == baseSum {
				t.Fatalf("mutating %s left plan digest unchanged", name)
			}
		})
	}
	t.Run("nil and empty optional collections match", func(t *testing.T) {
		t.Parallel()
		nilState := basePlanState()
		nilState.Goal.Hold, nilState.Goal.Directions, nilState.OffLimits = nil, nil, nil
		emptyState := basePlanState()
		emptyState.Goal.Hold, emptyState.Goal.Directions, emptyState.OffLimits = []string{}, map[string]string{}, []string{}
		if mustPlanDigest(t, f, &nilState) != mustPlanDigest(t, f, &emptyState) {
			t.Fatal("nil and empty optional collections produced different plan digests")
		}
	})
	t.Run("non-plan runtime state does not change digest", func(t *testing.T) {
		t.Parallel()
		runtimeMoved := basePlanState()
		runtimeMoved.FlatRounds = 2
		runtimeMoved.Pending = &pending{Variant: "v1"}
		runtimeMoved.Rounds = []round{{Round: 1, Variant: "v1", Decision: "revert"}}
		if got := mustPlanDigest(t, f, &runtimeMoved); got != baseSum {
			t.Fatalf("runtime state changed plan digest: %s != %s", got, baseSum)
		}
	})
}

func TestPlanDigestNeedsPlan(t *testing.T) {
	t.Parallel()
	f := newWorkspace(t, nil)
	if _, err := f.digest(&state{Goal: goal{Target: "score"}}, "plan"); err == nil || err.Error() != "plan needs a target, a command and a split first" {
		t.Fatalf("plan digest without a split = %v, want the plan refusal", err)
	}
	for _, missing := range []string{"target", "command", "train", "test", "none"} {
		t.Run(missing, func(t *testing.T) {
			t.Parallel()
			s := &state{Goal: goal{Target: "score"}, Command: "run {variant}", TrainIDs: []string{"a"}, TestIDs: []string{"b"}}
			switch missing {
			case "target":
				s.Goal.Target = ""
			case "command":
				s.Command = ""
			case "train":
				s.TrainIDs = nil
			case "test":
				s.TestIDs = nil
			}
			digest, err := f.digest(s, "plan")
			checkPlanDigestCase(t, missing, digest, err)
		})
	}
}

func checkPlanDigestCase(t *testing.T, missing, digest string, err error) {
	t.Helper()
	if missing == "none" {
		if err != nil || digest == "" {
			t.Fatalf("minimal plan digest = %q, error = %v", digest, err)
		}
	} else if err == nil || digest != "" {
		t.Fatalf("plan missing %s: digest = %q, error = %v; want refusal and empty digest", missing, digest, err)
	}
}

func TestApprovalGoesStale(t *testing.T) {
	t.Parallel()
	f := newWorkspace(t, map[string]string{"cases.txt": "a\n"})
	s := &state{CasesPaths: []string{"cases.txt"}}
	digest, err := f.digest(s, "inputs")
	if err != nil {
		t.Fatal(err)
	}
	s.Approvals = map[string]approval{"inputs": {SHA: digest, At: time.Now().UTC()}}
	status, err := f.approvals(s)
	if err != nil {
		t.Fatal(err)
	}
	if status["inputs"] != "current" || status["grader"] != "missing" || status["plan"] != "missing" {
		t.Fatalf("approvals before edit = %v, want inputs current and the rest missing", status)
	}
	err = f.root.WriteFile("cases.txt", []byte("b\n"), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	status, err = f.approvals(s)
	if err != nil {
		t.Fatal(err)
	}
	if status["inputs"] != "stale" {
		t.Fatalf("approvals after edit = %v, want inputs stale", status)
	}
}
