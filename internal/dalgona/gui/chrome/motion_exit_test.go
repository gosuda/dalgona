//go:build gui

package chrome

import (
	"testing"
	"time"

	"gioui.org/layout"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func TestShortReversalDoesNotRestartFullDuration(t *testing.T) {
	r := newRig(t)
	var tr Transition
	var value float32
	draw := func(gtx layout.Context) layout.Dimensions { value = tr.Value(gtx, false); return layout.Dimensions{} }
	tr.Jump(0)
	tr.Set(1, false)
	r.frame(draw)
	r.now = r.now.Add(16 * time.Millisecond)
	r.frame(draw)
	previous := value
	tr.Set(0, false)
	r.frame(draw)
	if previous <= 0 || previous >= 0.5 || value != previous {
		t.Fatalf("reversal jumped from %v to %v", previous, value)
	}
	r.now = r.now.Add(theme.MotionEnter / 2)
	_, woke := r.frame(draw)
	r.wantScalar("short reversal still moving after half duration", woke, false, value, 0)
}

func TestExitReopensAtLastScaleAndStopsUnderReducedMotion(t *testing.T) {
	r := newRig(t)
	var motion EnterMotion
	var scale, opacity float32
	exit, still := false, false
	draw := func(gtx layout.Context) layout.Dimensions {
		if exit {
			opacity = motion.Exit(gtx, still)
		}
		scale = motion.Scale(gtx, still)
		return layout.Dimensions{}
	}
	motion.Trigger()
	r.frame(draw)
	r.now = r.now.Add(theme.MotionEnter)
	r.frame(draw)
	exit = true
	r.frame(draw)
	r.now = r.now.Add(16 * time.Millisecond)
	_, woke := r.frame(draw)
	previous := scale
	r.wantScalarBetween("exit scale", woke, previous, theme.EnterScale, 1)
	exit = false
	motion.Trigger()
	_, woke = r.frame(draw)
	r.wantScalar("reopen", woke, true, scale, previous)
	still = true
	_, woke = r.frame(draw)
	r.wantScalar("reduced entry", woke, false, scale, 1)
	exit = true
	_, woke = r.frame(draw)
	r.wantScalar("reduced exit", woke, false, opacity, 0)
	exit = false
	motion.Trigger()
	r.frame(draw)
	exit, still = true, false
	r.frame(draw)
	r.now = r.now.Add(theme.MotionEnter)
	_, woke = r.frame(draw)
	r.wantScalar("settled exit", woke, false, opacity, 0)
}
