package agent

import (
	"context"
	"errors"
	"sync"
)

type childSlots struct {
	stateMu  sync.Mutex
	groups   map[string]*slotGroup
	watchers sync.WaitGroup
}

func (s *childSlots) releaseWhenIdle(group *slotGroup, child *Thread) {
	s.watchers.Go(func() { group.giveWhenIdle(child) })
}

func (s *childSlots) join() { s.watchers.Wait() }

type slotGroup struct {
	admit   chan struct{}
	free    chan struct{}
	stateMu sync.Mutex
	refs    map[string]int
}

func (h *Host) slotGroup(root string) *slotGroup {
	h.slots.stateMu.Lock()
	defer h.slots.stateMu.Unlock()
	group, ok := h.slots.groups[root]
	if !ok {
		group = &slotGroup{admit: make(chan struct{}, 1), free: make(chan struct{}, maxChildren), refs: make(map[string]int)}
		h.slots.groups[root] = group
	}
	return group
}

func (t *Thread) slots() *slotGroup { return t.host.slotGroup(t.id) }

func (g *slotGroup) take(ctx context.Context, child string) error {
	if g.share(child) {
		return nil
	}
	if err := waitSlotToken(ctx, g.admit); err != nil {
		return err
	}
	defer func() { <-g.admit }()
	if g.share(child) {
		return nil
	}
	if err := waitSlotToken(ctx, g.free); err != nil {
		return err
	}
	g.stateMu.Lock()
	g.refs[child] = 1
	g.stateMu.Unlock()
	return nil
}

func waitSlotToken(ctx context.Context, ch chan struct{}) error {
	if err := ctx.Err(); err != nil {
		return context.Cause(ctx)
	}
	select {
	case ch <- struct{}{}:
	case <-ctx.Done():
		return context.Cause(ctx)
	}
	if err := ctx.Err(); err != nil {
		<-ch
		return context.Cause(ctx)
	}
	return nil
}

func (g *slotGroup) share(child string) bool {
	g.stateMu.Lock()
	defer g.stateMu.Unlock()
	refs := g.refs[child]
	if refs > 0 {
		g.refs[child] = refs + 1
	}
	return refs > 0
}

func (g *slotGroup) give(child string) {
	g.stateMu.Lock()
	defer g.stateMu.Unlock()
	switch refs := g.refs[child]; {
	case refs > 1:
		g.refs[child] = refs - 1
	case refs == 1:
		delete(g.refs, child)
		<-g.free
	}
}

func (g *slotGroup) giveWhenIdle(child *Thread) {
	updates := child.Subscribe()
	defer func() {
		if updates != nil {
			child.Unsubscribe(updates)
		}
		g.give(child.id)
	}()
	for {
		status, err := child.Status()
		if err != nil || !status.Busy {
			return
		}
		var next <-chan Update
		next, err = awaitSlotIdleStep(child, updates, status.Closing)
		updates = next
		if err != nil {
			return
		}
	}
}

func awaitSlotIdleStep(child *Thread, updates <-chan Update, closing bool) (<-chan Update, error) {
	if closing && updates != nil {
		child.Unsubscribe(updates)
		updates = nil
	}
	select {
	case _, open := <-updates:
		if !open {
			if child.isClosing() {
				return nil, nil
			}
			return child.Subscribe(), nil
		}
		return updates, nil
	case <-child.stopped:
		return updates, ErrClosed
	}
}

func (h *Host) openRecovering(ctx context.Context, loaded loadedSession, overrides Overrides, release func() error) (*Thread, error) {
	created := loaded.created
	if created.Parent == "" || created.Advisor != "" || loaded.state.TurnID == "" || loaded.damage != nil {
		return h.openLocked(ctx, loaded, overrides, release)
	}
	slots := h.slotGroup(created.Parent)
	if err := slots.take(ctx, created.ID); err != nil {
		return nil, errors.Join(err, release())
	}
	t, err := h.openLocked(ctx, loaded, overrides, release)
	if err != nil {
		slots.give(created.ID)
		return nil, err
	}
	h.slots.releaseWhenIdle(slots, t)
	return t, nil
}
