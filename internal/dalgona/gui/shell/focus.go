//go:build gui

package shell

import (
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"

	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
)

type focusTrack struct {
	seen        map[event.Tag]bool
	focusedNow  event.Tag
	focusedLast event.Tag
	pending     event.Tag
	opener      event.Tag
	restoring   bool
}

func newFocusTrack() focusTrack {
	return focusTrack{seen: map[event.Tag]bool{}}
}

func (t *focusTrack) begin(gtx layout.Context) {
	clear(t.seen)
	t.focusedNow = nil
	if t.pending != nil {
		gtx.Execute(key.FocusCmd{Tag: t.pending})
		t.pending = nil
	}
}

func (t *focusTrack) drawn(gtx layout.Context, tag event.Tag) {
	t.seen[tag] = true
	if gtx.Focused(tag) {
		t.focusedNow = tag
	}
}

func (t *focusTrack) request(tag event.Tag) {
	t.pending, t.opener, t.restoring = tag, nil, false
}

func (t *focusTrack) restore(opener event.Tag) {
	t.pending, t.opener, t.restoring = nil, opener, true
}

func (t *focusTrack) cancelRestore() {
	t.opener, t.restoring = nil, false
}

func (t *focusTrack) usable(tag event.Tag) bool {
	return tag != nil && t.seen[tag]
}

func (t *focusTrack) end(gtx layout.Context, fallback event.Tag, modal bool) {
	if !modal {
		if t.focusedLast != nil && !t.seen[t.focusedLast] && gtx.Focused(t.focusedLast) && fallback != nil {
			gtx.Execute(key.FocusCmd{Tag: fallback})
		}
		t.focusedLast = t.focusedNow
	}
	if t.restoring {
		t.applyRestore(gtx, fallback, modal)
	}
	if t.pending != nil {
		gtx.Execute(op.InvalidateCmd{})
	}
}

func (t *focusTrack) applyRestore(gtx layout.Context, fallback event.Tag, modal bool) {
	target := fallback
	if t.usable(t.opener) {
		target = t.opener
	}
	t.restoring, t.opener = false, nil
	if target == nil {
		return
	}
	if !modal && t.usable(target) {
		gtx.Execute(key.FocusCmd{Tag: target})
		t.pending = nil
		return
	}
	t.pending = target
}

type channels struct {
	announcer platform.Announcer
	status    string
	alert     string
	last      platform.Announcement
}

func (s *Shell) announce(n platform.Announcement) {
	s.deliver(s.channels.announcer.Announce(s.now, n))
}

func (s *Shell) flushAnnouncements() {
	s.deliver(s.channels.announcer.Flush(s.now))
}

func (s *Shell) deliver(n platform.Announcement, ok bool) {
	if !ok || n == s.channels.last {
		return
	}
	s.channels.last = n
	if n.Kind == platform.AnnounceFailure {
		s.channels.alert = n.Text
	} else {
		s.channels.status = n.Text
	}
	if s.announced != nil {
		s.announced(n)
	}
}
