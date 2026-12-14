package decide_test

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gosuda/dalgona/internal/dal/decide"
)

func TestParseRejectsAmbiguousWorkersModelPaths(t *testing.T) {
	const prefix = "cloudflare-workers-ai/@cf/"
	for _, part := range []string{"x", "xy", "模型", "v1.2"} {
		id := prefix + part + "/clef"
		spec, err := decide.Parse("decisions:" + id)
		if err != nil || spec.Model != id || spec.Adapter != decide.AdapterDecisions {
			t.Fatalf("lost model path %q: %+v, %v", id, spec, err)
		}
	}
	for _, part := range []string{"", ".", "..", "x?y", "x#y", "x%2Fy", `x\y`} {
		id := prefix + part + "/clef"
		if spec, err := decide.Parse("decisions:" + id); err == nil || spec != (decide.Spec{}) {
			t.Errorf("ambiguous route %q produced %+v, %v", id, spec, err)
		}
	}
}

func TestAlternateSelectionsNameRegisteredVendorModels(t *testing.T) {
	for _, tc := range []struct{ selected, signedIn string }{
		{"typesafe/jev-latest", "openrouter"},
		{"typesafe/jev-1.14", "openrouter"},
		{"openrouter/typesafe/jev-1.14", "typesafe"},
	} {
		selection := decide.AlternateSelection(tc.selected, func(id string) bool { return id == tc.signedIn })
		vendor, ok := decide.LookupVendor(tc.signedIn)
		if !ok {
			t.Fatalf("unknown vendor %q", tc.signedIn)
		}
		for value := range strings.SplitSeq(selection, " or ") {
			spec, err := decide.Parse(value)
			if err != nil || spec.Adapter != decide.AdapterDecisions || spec.Model != vendor.ID+"/"+vendor.Model {
				t.Errorf("alternate for %q: %q parsed as %+v, %v, want %s", tc.selected, value, spec, err, vendor.Spec())
			}
		}
	}
}

func TestResolveNeverReplacesExplicitUnsignedVendorWithAutomaticRoute(t *testing.T) {
	for _, selected := range []string{"decisions:openrouter/typesafe/jev-1.14", "decisions:subq/other", "llm:local/team/model"} {
		signedIn := func(id string) bool { return id == "typesafe" }
		if got := decide.Resolve(selected, signedIn); got != selected {
			t.Errorf("explicit %q rerouted to %q", selected, got)
		}
		if got := decide.Resolve("", signedIn); got != "decisions:typesafe/jev-latest" {
			t.Fatalf("automatic selection retained %q after clearing %q", got, selected)
		}
	}
}

func TestDecisionsLateSignInFailureDiscardsEarlierApprovals(t *testing.T) {
	for _, size := range []int{31, 32, 33} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			checkBatchRevocation(t, size)
		})
	}
}

func checkBatchRevocation(t *testing.T, size int) {
	t.Helper()
	completed := false
	revoked := errors.New("credential revoked")
	token := func(context.Context) (string, error) {
		if completed {
			return "", revoked
		}
		return "test", nil
	}
	result, err := askTypeSafeBatch(t, size, token, func() { completed = true })
	if !completed {
		t.Fatal("first batch never reached the vendor")
	}
	if size <= 32 {
		checkSingleBatch(t, size, result, err)
		return
	}
	if !errors.Is(err, revoked) || !errors.Is(err, decide.ErrSignIn) || len(result.Answers) != 0 || result.Model != "" {
		t.Fatalf("after revocation: %d answers, model %q, error %v", len(result.Answers), result.Model, err)
	}
}

func checkSingleBatch(t *testing.T, size int, result decide.Result, err error) {
	t.Helper()
	if err != nil || len(result.Answers) != size {
		t.Fatalf("single batch lost answers: %d, %v", len(result.Answers), err)
	}
	checkNoul(t, result.Answers["q00"], 1)
}

func TestDecisionsLaterBatchCannotRestartVendorDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		token := func(ctx context.Context) (string, error) {
			if time.Now().Equal(start) {
				return "test", nil
			}
			<-ctx.Done()
			return "", ctx.Err()
		}
		result, err := askTypeSafeBatch(t, 33, token, func() { <-time.After(3 * time.Second) })
		if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != 8*time.Second || len(result.Answers) != 0 {
			t.Fatalf("second batch ended at %v with %d answers: %v", time.Since(start), len(result.Answers), err)
		}
	})
}

func askTypeSafeBatch(t *testing.T, size int, token decide.TokenFunc, delivered func()) (decide.Result, error) {
	t.Helper()
	questions := make(map[string]decide.Question, size)
	var answers []string
	for i := range size {
		name := fmt.Sprintf("q%02d", i)
		questions[name] = decide.Question{Type: decide.TypeNoul, Instructions: "Allow?"}
		if i < 32 {
			answers = append(answers, fmt.Sprintf(`%q:{"type":"noul","noul":1}`, name))
		}
	}
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		_ = req.Body.Close()
		delivered()
		body := `{"answers":{` + strings.Join(answers, ",") + `}}`
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	client := decide.NewDecisions(decide.DecisionsConfig{
		Model: "typesafe/jev-latest", Token: token, HTTPClient: &http.Client{Transport: transport},
	})
	return client.Ask(t.Context(), jsontext.Value(`{}`), questions)
}
