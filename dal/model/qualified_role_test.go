package model_test

import (
	"testing"

	"github.com/gosuda/dalgona/dal/model"
)

func TestResolveRoleNeverDoubleQualifiesFirstDynamicOffer(t *testing.T) {
	for _, role := range []string{"smol", "slow", "advisor"} {
		for _, offered := range [][]string{nil, {"local/vendor/fast"}, {"local/vendor/fast", "local/other"}} {
			want := "local/current"
			if len(offered) != 0 {
				want = "local/vendor/fast"
			}
			got, notice := model.ResolveRole(role, "local/current", offered)
			if got != want || notice != "" {
				t.Fatalf("%s with %q: got %q, %q, want %q without notice", role, offered, got, notice, want)
			}
		}
	}
}
