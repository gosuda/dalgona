package postbox

import (
	"context"
	"errors"
	"slices"
	"testing"
)

func TestRunOnMailToggleWakesHeldMail(t *testing.T) {
	t.Parallel()
	fx := testFixture(t)
	var woken []string
	fx.svc.continueForMail = func(_ context.Context, threadID string) error {
		woken = append(woken, threadID)
		return nil
	}
	ctx := context.Background()
	requireStatus(t, fx.svc, fx.idA, Status{})
	mustPost(t, bindSender(t, fx.svc, fx.idB), "call-1", fx.idA, "b to a")
	requireStatus(t, fx.svc, fx.idA, Status{Pending: 1})
	if err := fx.svc.SetRunOnMail(ctx, fx.idA, true); err != nil {
		t.Fatal(err)
	}
	requireStatus(t, fx.svc, fx.idA, Status{RunOnMail: true, Pending: 1})
	if err := fx.svc.SetRunOnMail(ctx, fx.idA, false); err != nil {
		t.Fatal(err)
	}
	requireStatus(t, fx.svc, fx.idA, Status{Pending: 1})
	if want := []string{fx.idA, fx.idA}; !slices.Equal(woken, want) {
		t.Fatalf("woken = %v, want %v: one wake per delivery and one per toggle on", woken, want)
	}
}

func TestRunOnMailRefusesUnknownThread(t *testing.T) {
	t.Parallel()
	fx := testFixture(t)
	ctx := context.Background()
	if err := fx.svc.SetRunOnMail(ctx, "missing", true); !errors.Is(err, ErrNoMailbox) || err.Error() != `post: no mailbox for thread "missing"` {
		t.Fatalf("SetRunOnMail on an unknown thread = %v", err)
	}
	if _, err := fx.svc.Status(ctx, "missing"); !errors.Is(err, ErrNoMailbox) || err.Error() != `post: no mailbox for thread "missing"` {
		t.Fatalf("Status of an unknown thread = %v", err)
	}
}

func requireStatus(t *testing.T, svc *Service, threadID string, want Status) {
	t.Helper()
	got, err := svc.Status(context.Background(), threadID)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("status = %+v, want %+v", got, want)
	}
}
