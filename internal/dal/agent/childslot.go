package agent

import (
	"context"
	"errors"
	"slices"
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

type slotWaiter struct {
	child   string
	granted chan struct{}
}

type slotGroup struct {
	stateMu sync.Mutex
	refs    map[string]int
	waiters []*slotWaiter
}

func newSlotGroup() *slotGroup {
	return &slotGroup{refs: make(map[string]int)}
}

func (h *Host) slotGroup(root string) *slotGroup {
	h.slots.stateMu.Lock()
	defer h.slots.stateMu.Unlock()
	group, ok := h.slots.groups[root]
	if !ok {
		group = newSlotGroup()
		h.slots.groups[root] = group
	}
	return group
}

func (t *Thread) slots() *slotGroup { return t.host.slotGroup(t.id) }

func (g *slotGroup) take(ctx context.Context, child string) error {
	waiter, err := g.enqueueOrTake(ctx, child)
	if err != nil || waiter == nil {
		return err
	}
	select {
	case <-waiter.granted:
		if ctx.Err() != nil {
			g.give(child)
			return context.Cause(ctx)
		}
		return nil
	case <-ctx.Done():
		return g.cancelWaiter(ctx, waiter)
	}
}

func (g *slotGroup) enqueueOrTake(ctx context.Context, child string) (*slotWaiter, error) {
	g.stateMu.Lock()
	defer g.stateMu.Unlock()
	if refs := g.refs[child]; refs > 0 {
		g.refs[child] = refs + 1
		return nil, nil
	}
	if ctx.Err() != nil {
		return nil, context.Cause(ctx)
	}
	if len(g.refs) < maxChildren && len(g.waiters) == 0 {
		g.refs[child] = 1
		return nil, nil
	}
	waiter := &slotWaiter{child: child, granted: make(chan struct{})}
	g.waiters = append(g.waiters, waiter)
	return waiter, nil
}

func (g *slotGroup) cancelWaiter(ctx context.Context, waiter *slotWaiter) error {
	g.stateMu.Lock()
	defer g.stateMu.Unlock()
	if idx := slices.Index(g.waiters, waiter); idx >= 0 {
		g.waiters = slices.Delete(g.waiters, idx, idx+1)
		g.dispatchLocked()
		return context.Cause(ctx)
	}
	g.giveLocked(waiter.child)
	return context.Cause(ctx)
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
	g.giveLocked(child)
}

func (g *slotGroup) giveLocked(child string) {
	switch refs := g.refs[child]; {
	case refs > 1:
		g.refs[child] = refs - 1
	case refs == 1:
		delete(g.refs, child)
		g.dispatchLocked()
	}
}

func (g *slotGroup) dispatchLocked() {
	for len(g.waiters) > 0 {
		next := g.waiters[0]
		if g.refs[next.child] == 0 && len(g.refs) >= maxChildren {
			return
		}
		g.waiters = slices.Delete(g.waiters, 0, 1)
		g.refs[next.child]++
		close(next.granted)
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
