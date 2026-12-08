package journal

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/cockroachdb/pebble/v2"
)

func sessionLockKey(sdir string) string {
	if abs, err := filepath.Abs(sdir); err == nil {
		sdir = abs
	}
	return filepath.Clean(sdir)
}

func (s *Store) noteSessionLocked(sdir string) {
	key := sessionLockKey(sdir)
	s.ownedMu.Lock()
	defer s.ownedMu.Unlock()
	if s.owned == nil {
		s.owned = make(map[string]int)
	}
	s.owned[key]++
}

func (s *Store) forgetSessionLocked(sdir string) {
	key := sessionLockKey(sdir)
	s.ownedMu.Lock()
	defer s.ownedMu.Unlock()
	if s.owned[key] <= 1 {
		delete(s.owned, key)
		return
	}
	s.owned[key]--
}

func (s *Store) sessionLockedByUs(sdir string) bool {
	key := sessionLockKey(sdir)
	s.ownedMu.Lock()
	defer s.ownedMu.Unlock()
	return s.owned[key] > 0
}

func (s *Store) attachShared() error {
	snapshot, err := s.joinMirror()
	if err != nil {
		return err
	}
	return s.reconcileShared(snapshot)
}

func (s *Store) joinMirror() (_ map[string]*sessIndex, retErr error) {
	release, err := holdLock(filepath.Join(s.dir, "repair.lock"))
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, release()) }()
	users, err := openLockFile(filepath.Join(s.dir, "users.lock"))
	if err != nil {
		return nil, err
	}
	s.users = users
	sole, err := tryLock(users)
	if err != nil {
		return nil, err
	}
	var snapshot map[string]*sessIndex
	if sole {
		snapshot, err = s.openMirrorSnapshot()
		if err != nil {
			return nil, err
		}
		if err := unlockFile(users); err != nil {
			return nil, fmt.Errorf("journal: unlock %s: %w", users.Name(), err)
		}
	}
	if err := waitFileShared(users); err != nil {
		return nil, fmt.Errorf("journal: lock %s: %w", users.Name(), err)
	}
	if sole {
		return snapshot, nil
	}
	return s.attachMirrorSnapshot()
}

func (s *Store) attachMirrorSnapshot() (map[string]*sessIndex, error) {
	snap, err := openUsableDBSnapshot(filepath.Join(s.dir, "state.db"), true)
	if err != nil {
		return nil, fmt.Errorf("journal: state.db is unusable while another process uses %s: %w", s.dir, err)
	}
	s.setMirrorSnapshot(snap)
	return snap.events, nil
}

func (s *Store) reconcileShared(snapshot map[string]*sessIndex) error {
	entries, err := os.ReadDir(s.sessionDir(""))
	if err != nil {
		return fmt.Errorf("journal: read sessions: %w", err)
	}
	for _, entry := range entries {
		if !entry.IsDir() || !validSessionID(entry.Name()) {
			continue
		}
		if err := s.reconcileSharedSession(entry.Name(), snapshot[entry.Name()]); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) reconcileSharedSession(sid string, si *sessIndex) error {
	_, err := os.Stat(s.journalPath(sid)) //nolint:gosec // session journal path is validated
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("journal: stat %s: %w", sid, err)
	}
	return s.lockAndReloadUnowned(sid, true, si)
}

func (s *Store) tryFastReconcile(sid string, si *sessIndex) (bool, error) {
	s.mu.Lock()
	row, hasRow := s.idx.sessions[sid]
	s.mu.Unlock()
	if !hasRow || row.status != string(SessionOK) {
		return false, nil
	}
	check, err := s.verifyCleanJournalInfo(sid, si)
	if err != nil || !check.ok {
		return false, err
	}
	if row.headSeq != check.result.head.HeadSeq {
		return false, nil
	}
	st := stateOf(check.result)
	st.info = check.info
	s.mu.Lock()
	s.sessions[sid] = st
	s.mu.Unlock()
	return true, nil
}

func (s *Store) refreshUnowned(sid string) error {
	if !s.shared {
		return nil
	}
	current, err := s.isCurrent(sid)
	if err != nil || current {
		return err
	}
	return s.lockAndReloadUnowned(sid, false, nil)
}

func (s *Store) lockAndReloadUnowned(sid string, fast bool, si *sessIndex) (retErr error) {
	sdir, err := sessionDirFor(s.dir, sid)
	if err != nil {
		return err
	}
	releaseGate, err := holdLock(filepath.Join(sdir, "repair.lock"))
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, releaseGate()) }()
	return s.reloadUnownedWithSnapshot(sid, sdir, fast, si)
}

func (s *Store) reloadUnownedWithSnapshot(sid, sdir string, fast bool, si *sessIndex) (retErr error) {
	file, err := openLockFile(filepath.Join(sdir, "lock"))
	if err != nil {
		return err
	}
	if s.sessionLockedByUs(sdir) {
		if cerr := file.Close(); cerr != nil {
			return cerr
		}
		return s.loadSession(sid)
	}
	owned, lockErr := tryLock(file)
	if lockErr != nil || !owned {
		return errors.Join(lockErr, file.Close())
	}
	defer func() { retErr = errors.Join(retErr, releaseLock(file)) }()
	if fast {
		ok, ferr := s.tryFastReconcile(sid, si)
		if ferr != nil || ok {
			return ferr
		}
	}
	return s.loadSession(sid)
}

func (s *Store) refreshOwned(sid string) error {
	current, err := s.isCurrent(sid)
	if err != nil || current {
		return err
	}
	return s.loadSession(sid)
}

func (s *Store) isCurrent(sid string) (bool, error) {
	s.mu.Lock()
	st := s.sessions[sid]
	s.mu.Unlock()
	info, err := os.Stat(s.journalPath(sid)) //nolint:gosec // session journal path is validated
	if errors.Is(err, fs.ErrNotExist) {
		return st == nil || st.seq == 0, nil
	}
	if err != nil {
		return false, fmt.Errorf("journal: stat %s: %w", sid, err)
	}
	if st == nil || st.info == nil {
		return false, nil
	}
	same := os.SameFile(st.info, info) && st.info.Size() == info.Size() &&
		st.info.ModTime().Equal(info.ModTime())
	return same, nil
}

type loadSessionSpec struct {
	sid       string
	scan      *scanState
	badSeq    uint64
	hasMarker bool
	markerSeq uint64
}

func (s *Store) loadSession(sid string) error {
	data, err := os.ReadFile(s.journalPath(sid)) //nolint:gosec // session journal path is validated
	if err != nil {
		return fmt.Errorf("journal: read %s: %w", sid, err)
	}
	markerSeq, hasMarker, err := readMarker(s.sessionDir(sid))
	if err != nil {
		return err
	}
	scan, badSeq := scanJournalPrefix(data)
	spec := loadSessionSpec{sid: sid, scan: &scan, badSeq: badSeq, hasMarker: hasMarker, markerSeq: markerSeq}
	step, si, err := s.scanSharedSessionInDB(spec)
	if err != nil {
		return err
	}
	s.closeSessionAppendFile(sid)
	if !step.applied {
		if perr := s.persistRepair(sid, &scan, hasMarker); perr != nil {
			return perr
		}
		plan := reconcilePlan{scan: &scan, head: step.head, hasMarker: hasMarker, mirror: si}
		if _, ferr := s.finishMirrorReconcile(sid, plan); ferr != nil {
			return ferr
		}
	}
	return s.recordLoadedSession(sid, step.head, scan.lastHash)
}

func (s *Store) scanSharedSessionInDB(spec loadSessionSpec) (sessionStepResult, *sessIndex, error) {
	var step sessionStepResult
	var si *sessIndex
	if err := s.mirror.withDB(func(db *pebble.DB) error {
		var lerr error
		si, lerr = loadSharedSessionIndex(db, spec)
		if lerr != nil {
			return lerr
		}
		step, lerr = s.completeSessionStep(db, spec, si)
		return lerr
	}); err != nil {
		return sessionStepResult{}, nil, err
	}
	return step, si, nil
}

func loadSharedSessionIndex(db *pebble.DB, spec loadSessionSpec) (*sessIndex, error) {
	if spec.hasMarker {
		return nil, nil
	}
	events := map[string]*sessIndex{}
	if err := scanSessionEvents(db, spec.sid, func(seq uint64, hash string) {
		indexEvent(events, spec.sid, seq, hash)
	}); err != nil {
		return nil, fmt.Errorf("journal: load mirror index %s: %w", spec.sid, err)
	}
	return events[spec.sid], nil
}

func (s *Store) recordLoadedSession(sid string, head SessionHead, lastHash string) error {
	info, err := os.Stat(s.journalPath(sid)) //nolint:gosec // session journal path is validated
	if err != nil {
		return fmt.Errorf("journal: stat %s: %w", sid, err)
	}
	s.mu.Lock()
	st := stateOf(reconcileResult{head: head, lastHash: lastHash})
	st.info = info
	s.sessions[sid] = st
	s.mu.Unlock()
	return nil
}

func (s *Store) closeSessionAppendFile(sid string) {
	s.mu.Lock()
	old := s.sessions[sid]
	var oldFile *os.File
	if old != nil {
		oldFile = old.file
		old.file = nil
	}
	s.mu.Unlock()
	if oldFile != nil {
		_ = oldFile.Close()
	}
}

func (st *sessionState) observe(file *os.File) {
	info, err := file.Stat()
	if err != nil {
		st.info = nil
		return
	}
	st.info = info
}

func openLockFile(path string) (*os.File, error) {
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600) //nolint:gosec // lock path is validated
	if err != nil {
		return nil, fmt.Errorf("journal: open %s: %w", path, err)
	}
	return file, nil
}

func sessionDirFor(dir, session string) (string, error) {
	return sessionDirForSync(dir, session, syncDir)
}

func sessionDirForSync(dir, session string, dirSync func(string) error) (string, error) {
	if !validSessionID(session) {
		return "", fmt.Errorf("journal: invalid session id %q", session)
	}
	sdir := filepath.Join(dir, "sessions", session)
	if err := os.MkdirAll(sdir, 0o700); err != nil { //nolint:gosec // session directory path is validated
		return "", fmt.Errorf("journal: create %s: %w", sdir, err)
	}
	if err := dirSync(filepath.Dir(sdir)); err != nil {
		return "", err
	}
	return sdir, nil
}

func tryLock(file *os.File) (bool, error) {
	err := lockFile(file)
	if err == nil {
		return true, nil
	}
	if isLockBusy(err) {
		return false, nil
	}
	return false, fmt.Errorf("journal: lock %s: %w", file.Name(), err)
}

func holdLock(path string) (func() error, error) {
	file, err := openLockFile(path)
	if err != nil {
		return nil, err
	}
	if err := waitFile(file); err != nil {
		return nil, errors.Join(fmt.Errorf("journal: lock %s: %w", file.Name(), err), file.Close())
	}
	return func() error { return releaseLock(file) }, nil
}

func releaseLock(file *os.File) error {
	if file == nil {
		return nil
	}
	return errors.Join(unlockFile(file), file.Close())
}
