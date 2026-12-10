package sandboxsvc

import (
	"context"
	"fmt"
	"io"
	"net"
	"strconv"
	"sync"
)

type FakeHandler func(net.Conn)

type FakeService struct {
	mu        sync.Mutex
	nextID    uint64
	boxes     map[string]Spec
	created   int
	destroyed int
	handler   FakeHandler
}

func NewFake(handlers ...FakeHandler) *FakeService {
	var handler FakeHandler
	if len(handlers) > 0 {
		handler = handlers[0]
	}
	return &FakeService{boxes: make(map[string]Spec), handler: handler}
}

func (s *FakeService) Create(_ context.Context, spec Spec) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextID++
	id := spec.Name
	if id == "" {
		id = "fake-" + strconv.FormatUint(s.nextID, 10)
	}
	s.boxes[id] = spec
	s.created++
	return id, nil
}

func (s *FakeService) Attach(_ context.Context, id string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.boxes[id]; !ok {
		return "", fmt.Errorf("fake: unknown box %s", id)
	}
	return id, nil
}

func (s *FakeService) Destroy(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.boxes[id]; !ok {
		return fmt.Errorf("fake: unknown box %s: %w", id, ErrGone)
	}
	delete(s.boxes, id)
	s.destroyed++
	return nil
}

func (s *FakeService) Connect(_ context.Context, id string, _ Endpoint) (io.ReadWriteCloser, error) {
	s.mu.Lock()
	_, ok := s.boxes[id]
	handler := s.handler
	s.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("fake: unknown box %s", id)
	}
	left, right := net.Pipe()
	if handler != nil {
		go func() {
			handler(right)
			_ = right.Close()
		}()
	} else {
		_ = right.Close()
	}
	return left, nil
}

func (s *FakeService) CreateCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.created
}

func (s *FakeService) DestroyCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.destroyed
}
