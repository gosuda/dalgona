package patch

import (
	"slices"
	"sync"
)

type pathLock struct {
	sync.Mutex
	users int
}

type pathLockSet struct {
	mu    sync.Mutex
	locks map[string]*pathLock
}

var pathLocks = &pathLockSet{locks: make(map[string]*pathLock)}

func lockPaths(files []*stagedFile) []string {
	paths := make([]string, 0, len(files)*2)
	for _, file := range files {
		paths = append(paths, file.absolute)
		if file.renameTo != "" {
			paths = append(paths, file.renameAbs)
		}
	}
	slices.Sort(paths)
	return slices.Compact(paths)
}

func (l *pathLockSet) acquire(paths []string) {
	for _, path := range paths {
		l.claim(path).Lock()
	}
}

func (l *pathLockSet) claim(path string) *pathLock {
	l.mu.Lock()
	defer l.mu.Unlock()
	lock := l.locks[path]
	if lock == nil {
		lock = new(pathLock)
		l.locks[path] = lock
	}
	lock.users++
	return lock
}

func (l *pathLockSet) release(paths []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, path := range paths {
		lock := l.locks[path]
		lock.users--
		if lock.users == 0 {
			delete(l.locks, path)
		}
		lock.Unlock()
	}
}
