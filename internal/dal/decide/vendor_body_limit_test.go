package decide_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/decide"
)

func TestVendorOversizedSuccessCannotApproveValidPrefix(t *testing.T) {
	t.Parallel()
	for _, v := range hostileVendors() {
		t.Run(v.name, func(t *testing.T) {
			t.Parallel()
			body := v.validBody("0.75")
			body += strings.Repeat(" ", (1<<20)-len(body))
			result, err := v.ask(t, serveBody(body))
			if score := result.Answers["is_bug"].Noul; err != nil || score == nil || *score != 0.75 {
				t.Fatalf("exactly 1 MiB: got %+v, %v", result, err)
			}
			result, err = v.ask(t, serveBody(body+" "))
			requireDeclined(t, result, err)
			if !errors.Is(err, decide.ErrAnswer) {
				t.Fatalf("one byte over 1 MiB: got %v, want ErrAnswer", err)
			}
		})
	}
}
