//go:build gui

package decision

import (
	"fmt"
	"strings"
	"time"

	"gioui.org/layout"
	"gioui.org/op"

	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func (d *Dock) setQueue(queue []pending) {
	for i := range queue {
		p := &queue[i]
		if p.view.Method != methodQuestion || p.view.ReceivedAt.IsZero() || p.view.Params == nil {
			continue
		}
		if i < len(d.queued) && d.queued[i].sameOffer(*p) {
			p.offer, p.deadline = d.queued[i].offer, d.queued[i].deadline
			continue
		}
		parsed := parse(p.view.Method, p.view.Params)
		p.offer = &parsed
		q := parsed.questions
		if q.Structured() {
			p.deadline = p.view.ReceivedAt.Add(time.Duration(max(0, q.ExpiresAt-q.ServerTime)) * time.Millisecond)
		}
	}
	d.queued = queue
}

func (p pending) sameOffer(next pending) bool {
	return p.view.Key == next.view.Key && p.link == next.link && p.view.ReceivedAt.Equal(next.view.ReceivedAt) && sameBytes(p.view.Params, next.view.Params)
}

func (p pending) countdown(gtx layout.Context) string {
	left := max(0, p.deadline.Sub(gtx.Now))
	seconds := left / time.Second
	if left%time.Second != 0 {
		seconds++
	}
	if seconds > 0 {
		gtx.Execute(op.InvalidateCmd{At: p.deadline.Add(-(seconds - 1) * time.Second)})
	}
	return fmt.Sprintf("%d:%02d left", seconds/60, seconds%60)
}

func (d *Dock) waitingAsks(ps paints) layout.Widget {
	if len(d.queued) < 2 {
		return nil
	}
	return func(gtx layout.Context) layout.Dimensions {
		var lines []string
		for _, p := range d.queued {
			if p.view.Key != d.shownID && !p.deadline.IsZero() {
				lines = append(lines, "Queued question · "+p.countdown(gtx))
			}
		}
		if len(lines) == 0 {
			return layout.Dimensions{}
		}
		return announced(ps, small(ps.palette.Dim), platform.RoleStatus, strings.Join(lines, "\n"))(gtx)
	}
}

type resolutionLabel struct {
	endpoint string
	neutral  bool
}

func (p pending) resolutionLabel() resolutionLabel {
	return resolutionLabel{endpoint: p.endpoint, neutral: p.view.Params == nil || !p.view.ReceivedAt.IsZero()}
}

func (label resolutionLabel) text(r state.ResolvedRequest) string {
	if r.Method != methodQuestion || !label.neutral {
		return resolutionText(r, label.endpoint)
	}
	if outcome, ok := questionOutcomes[r.Resolution]; ok {
		return outcome.here + " on " + label.endpoint
	}
	return "Question resolved on " + label.endpoint
}
