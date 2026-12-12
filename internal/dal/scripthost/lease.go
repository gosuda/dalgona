package scripthost

import (
	"errors"
	"fmt"
	"sync"
	"time"
)

const (
	defaultMaxLeaseIdle          = 5 * time.Minute
	defaultHeartbeatInterval     = 30 * time.Second
	defaultMaxStagnationFailures = 3
)

var (
	ErrLeaseHeld  = errors.New("scripthost: task lease held by another worker")
	ErrStagnation = errors.New("scripthost: stagnation loop detected")
)

type LeasePolicy struct {
	MaxLeaseIdle          time.Duration `json:"maxLeaseIdle,omitzero"`
	HeartbeatInterval     time.Duration `json:"heartbeatInterval,omitzero"`
	MaxStagnationFailures int           `json:"maxStagnationFailures,omitzero"`
}

func (p LeasePolicy) normalized() LeasePolicy {
	if p.MaxLeaseIdle <= 0 {
		p.MaxLeaseIdle = defaultMaxLeaseIdle
	}
	if p.HeartbeatInterval <= 0 {
		p.HeartbeatInterval = defaultHeartbeatInterval
	}
	if p.MaxStagnationFailures <= 0 {
		p.MaxStagnationFailures = defaultMaxStagnationFailures
	}
	return p
}

type taskLease struct {
	owner    string
	lastBeat time.Time
}

type failureStreak struct {
	signature string
	count     int
}

type LeaseTable struct {
	policy   LeasePolicy
	mu       sync.Mutex
	leases   map[string]taskLease
	failures map[string]failureStreak
}

func NewLeaseTable(policy LeasePolicy) *LeaseTable {
	return &LeaseTable{
		policy:   policy.normalized(),
		leases:   map[string]taskLease{},
		failures: map[string]failureStreak{},
	}
}

func (t *LeaseTable) Policy() LeasePolicy {
	return t.policy
}

func (t *LeaseTable) Claim(taskID, owner string, now time.Time) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if cur, ok := t.leases[taskID]; ok && cur.owner != owner {
		if now.Sub(cur.lastBeat) < t.policy.MaxLeaseIdle {
			return fmt.Errorf("%w: %s owned by %s", ErrLeaseHeld, taskID, cur.owner)
		}
	}
	t.leases[taskID] = taskLease{owner: owner, lastBeat: now}
	return nil
}

func (t *LeaseTable) Heartbeat(taskID, owner string, now time.Time) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	cur, ok := t.leases[taskID]
	if !ok || cur.owner != owner {
		return fmt.Errorf("%w: %s not owned by %s", ErrLeaseHeld, taskID, owner)
	}
	cur.lastBeat = now
	t.leases[taskID] = cur
	return nil
}

func (t *LeaseTable) Release(taskID, owner string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if cur, ok := t.leases[taskID]; ok && cur.owner == owner {
		delete(t.leases, taskID)
	}
}

func (t *LeaseTable) RecordFailure(taskID, signature string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	prev := t.failures[taskID]
	if prev.signature == signature {
		prev.count++
	} else {
		prev = failureStreak{signature: signature, count: 1}
	}
	t.failures[taskID] = prev
	if prev.count >= t.policy.MaxStagnationFailures {
		return fmt.Errorf("%w: task %s repeated failure %d times", ErrStagnation, taskID, prev.count)
	}
	return nil
}

func (t *LeaseTable) ClearFailure(taskID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.failures, taskID)
}
