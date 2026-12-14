package runner

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sync"

	"golang.org/x/sys/unix"
)

func init() {
	watchWorkspaceRoot = watchDarwinWorkspaceRoot
}

type darwinWorkspaceWatch struct {
	mu      sync.Mutex
	dir     *os.File
	queue   int
	removed bool
}

func watchDarwinWorkspaceRoot(root *os.Root) (workspaceRootWatch, error) {
	dir, err := root.OpenFile(".", unix.O_EVTONLY, 0)
	if err != nil {
		return nil, err
	}
	queue, err := unix.Kqueue()
	if err != nil {
		_ = dir.Close()
		return nil, fmt.Errorf("kqueue: %w", err)
	}
	unix.CloseOnExec(queue)
	watch := &darwinWorkspaceWatch{dir: dir, queue: queue}
	var change unix.Kevent_t
	unix.SetKevent(&change, int(dir.Fd()), unix.EVFILT_VNODE, unix.EV_ADD|unix.EV_ONESHOT)
	change.Fflags = unix.NOTE_DELETE | unix.NOTE_REVOKE
	if _, err := unix.Kevent(queue, []unix.Kevent_t{change}, nil, nil); err != nil {
		_ = watch.close()
		return nil, fmt.Errorf("kevent register: %w", err)
	}
	return watch, nil
}

func (w *darwinWorkspaceWatch) check() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.dir == nil {
		return fs.ErrClosed
	}
	if w.removed {
		return fs.ErrNotExist
	}
	var event [1]unix.Kevent_t
	for {
		n, err := unix.Kevent(w.queue, nil, event[:], &unix.Timespec{})
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return fmt.Errorf("runner: check workspace root: %w", err)
		}
		if n != 0 {
			w.removed = true
			return fs.ErrNotExist
		}
		return nil
	}
}

func (w *darwinWorkspaceWatch) close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.dir == nil {
		return nil
	}
	err := errors.Join(unix.Close(w.queue), w.dir.Close())
	w.dir = nil
	return err
}
