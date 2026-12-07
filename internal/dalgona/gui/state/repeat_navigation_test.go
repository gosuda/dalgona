package state

import (
	"fmt"
	"testing"
	"testing/synctest"
)

func TestThousandThreadViewsReleaseEverySubscription(t *testing.T) {
	const views = 1000
	withOwner(t, func(t *testing.T, p *fakePort) {
		for i := range views {
			key := ThreadKey{Endpoint: "local", Thread: fmt.Sprintf("thread-%04d", i)}
			p.owner.Submit(OpenView{Window: "w1", Thread: key})
			if v := settled(p); len(v.Threads()) != 1 || v.Threads()[0] != key {
				t.Fatalf("view %d shows threads %v, want %v alone", i, v.Threads(), key)
			}
			p.owner.Submit(CloseView{Window: "w1", Thread: key})
			synctest.Wait()
		}
		v := settled(p)
		opened, unsubscribed, closed := len(p.calls(methodOpen)), len(p.calls(methodUnsubscribe)), len(p.calls(methodClose))
		attached := p.tally(p.attached, "local")
		if opened != views || unsubscribed != views || closed != views || len(v.Threads()) != 0 || attached != 0 {
			t.Fatalf("%d views opened %d snapshots, unsubscribed %d, closed %d, left %d threads and %d attachments", views, opened, unsubscribed, closed, len(v.Threads()), attached)
		}
	})
}
