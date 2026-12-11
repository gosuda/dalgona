package compat

import (
	"context"
	"io"
	"strings"
	"sync"

	"github.com/gosuda/dalgona/dal/model"
)

type EventTransform struct {
	Transform func(event model.Event) []model.Event
	Flush     func() []model.Event
}

type StreamFilter struct {
	inner     model.Stream
	events    chan model.Event
	transform EventTransform
	closing   chan struct{}
	done      chan struct{}
	closeOnce sync.Once
}

func NewStreamFilter(inner model.Stream, transform EventTransform) *StreamFilter {
	s := &StreamFilter{
		inner:     inner,
		events:    make(chan model.Event, 64),
		transform: transform,
		closing:   make(chan struct{}),
		done:      make(chan struct{}),
	}
	go s.pump()
	return s
}

func (s *StreamFilter) pump() {
	defer close(s.done)
	defer close(s.events)
	for event := range s.inner.Events() {
		if !s.emitAll(s.apply(event)) {
			return
		}
	}
	if s.transform.Flush != nil {
		s.emitAll(s.transform.Flush())
	}
}

func (s *StreamFilter) apply(event model.Event) []model.Event {
	if s.transform.Transform == nil {
		return []model.Event{event}
	}
	return s.transform.Transform(event)
}

func (s *StreamFilter) emitAll(items []model.Event) bool {
	for _, item := range items {
		select {
		case s.events <- item:
		case <-s.closing:
			return false
		}
	}
	return true
}

func (s *StreamFilter) Next(ctx context.Context) (model.Event, error) {
	select {
	case event, ok := <-s.events:
		if !ok {
			if err := s.inner.Err(); err != nil {
				return nil, err
			}
			return nil, io.EOF
		}
		return event, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *StreamFilter) Events() <-chan model.Event { return s.events }
func (s *StreamFilter) Err() error                 { return s.inner.Err() }

func (s *StreamFilter) Close() error {
	s.closeOnce.Do(func() { close(s.closing) })
	err := s.inner.Close()
	<-s.done
	return err
}

func CumulativeReasoningDedupFilter() EventTransform {
	var lastSnapshot string
	return EventTransform{
		Transform: func(event model.Event) []model.Event {
			delta, ok := event.(model.ReasoningDelta)
			if !ok {
				return []model.Event{event}
			}
			if delta.Text == "" {
				return nil
			}
			emitted := delta.Text
			if lastSnapshot != "" && strings.HasPrefix(delta.Text, lastSnapshot) {
				emitted = delta.Text[len(lastSnapshot):]
			}
			lastSnapshot = delta.Text
			if emitted == "" {
				return nil
			}
			return []model.Event{model.ReasoningDelta{Text: emitted}}
		},
	}
}
