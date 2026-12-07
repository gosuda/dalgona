package figure

import (
	"slices"
	"sync"
)

const outcomeLimit = 64

type Hub struct {
	Supervisor *Supervisor
	mu         sync.Mutex
	results    map[string]Outcome
	order      []string
}

type hubTiles struct {
	hub *Hub
	key string
}

func NewHub(sup *Supervisor, wake func()) *Hub {
	if sup == nil {
		return nil
	}
	h := &Hub{Supervisor: sup, results: map[string]Outcome{}}
	go func() {
		for o := range sup.Outcomes() {
			h.publish(o)
			if wake != nil {
				wake()
			}
		}
	}()
	return h
}

func (h *Hub) publish(o Outcome) {
	ledger, charge := h.Supervisor.pixels.ledger, hubTiles{hub: h, key: o.Key}
	h.store(o)
	bytes := o.List.TileBytes()
	if bytes > 0 {
		err := ledger.Charge(charge, bytes, func() { h.forget(o.Key) })
		if err == nil {
			return
		}
		h.store(Outcome{Job: o.Job, Key: o.Key, Err: FailureOf(err)})
	}
	ledger.Discharge(charge)
}

func (h *Hub) store(o Outcome) {
	h.mu.Lock()
	if _, ok := h.results[o.Key]; !ok {
		h.order = append(h.order, o.Key)
	}
	h.results[o.Key] = o
	dropped := ""
	if len(h.order) > outcomeLimit {
		dropped = h.order[0]
		delete(h.results, dropped)
		h.order = h.order[1:]
	}
	h.mu.Unlock()
	if dropped != "" {
		h.Supervisor.pixels.ledger.Discharge(hubTiles{hub: h, key: dropped})
	}
}

func (h *Hub) forget(key string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.results[key]; ok {
		delete(h.results, key)
		h.order = slices.DeleteFunc(h.order, func(k string) bool { return k == key })
	}
}

func (h *Hub) Holds(key string) bool {
	h.mu.Lock()
	_, ok := h.results[key]
	if i := slices.Index(h.order, key); ok && i >= 0 {
		h.order = append(slices.Delete(h.order, i, i+1), key)
	}
	h.mu.Unlock()
	if ok {
		h.Supervisor.pixels.ledger.Touch(hubTiles{hub: h, key: key})
	}
	return ok
}

func (h *Hub) Result(key string) (Outcome, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	o, ok := h.results[key]
	return o, ok
}
