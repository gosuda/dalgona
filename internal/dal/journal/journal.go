package journal

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cockroachdb/pebble/v2"
)

const backupInterval = 30 * time.Minute

type SessionStatus string

const (
	SessionOK      SessionStatus = "ok"
	SessionDamaged SessionStatus = "damaged"
)

type SessionHead struct {
	ID         string
	HeadSeq    uint64
	Status     SessionStatus
	DamagedSeq uint64
}

type DamageError struct {
	Session string
	Seq     uint64
}

func (e *DamageError) Error() string {
	return fmt.Sprintf("journal: %s: damaged at seq %d", e.Session, e.Seq)
}

type sessionState struct {
	seq        uint64
	hash       string
	file       *os.File
	info       os.FileInfo
	damaged    bool
	damagedSeq uint64
	dirSynced  bool
	unmirrored uint64
}

type emitRec struct {
	seq  uint64
	hash string
	ev   []byte
}

type Store struct {
	dir         string
	mirror      *mirrorDB
	idx         *dbIndex
	sessions    map[string]*sessionState
	slocks      map[string]*sync.Mutex
	lock        *os.File
	users       *os.File
	shared      bool
	syncfsRoot  string
	dirSync     func(string) error
	rename      func(oldpath, newpath string) error
	mu          sync.Mutex
	blobMu      sync.Mutex
	syncedBlobs map[string]blobFingerprint
	backupStop  chan struct{}
	backupWg    sync.WaitGroup
	closed      bool
	ownedMu     sync.Mutex
	owned       map[string]int
}

var syncfsHook = syncfsDir

func validSessionID(id string) bool {
	if id == "" || id == "." || id == ".." || len(id) > 255 {
		return false
	}
	return !strings.ContainsAny(id, "/\\\x00")
}

func (s *Store) sessionDir(id string) string {
	return filepath.Join(s.dir, "sessions", id)
}

func (s *Store) journalPath(id string) string {
	return filepath.Join(s.sessionDir(id), "journal.jsonl")
}

func (s *Store) quarantineDir() string {
	return filepath.Join(s.dir, "quarantine")
}

func (s *Store) blobsDir() string {
	return filepath.Join(s.dir, "blobs")
}

func Open(dir string) (*Store, error) {
	return open(dir, false)
}

func OpenShared(dir string) (*Store, error) {
	return open(dir, true)
}

func open(dir string, shared bool) (_ *Store, retErr error) {
	if dir == "" {
		return nil, errors.New("journal: empty home dir")
	}
	s := &Store{
		dir:         dir,
		shared:      shared,
		sessions:    map[string]*sessionState{},
		slocks:      map[string]*sync.Mutex{},
		owned:       map[string]int{},
		dirSync:     syncDir,
		rename:      os.Rename,
		syncedBlobs: map[string]blobFingerprint{},
	}
	defer func() {
		if retErr != nil {
			retErr = errors.Join(retErr, s.closeLocked())
		}
	}()
	for _, sub := range []string{s.sessionDir(""), s.blobsDir(), s.quarantineDir()} {
		if err := os.MkdirAll(sub, 0o700); err != nil {
			return nil, fmt.Errorf("journal: create %s: %w", sub, err)
		}
	}
	s.syncfsRoot = os.Getenv("DALGONA_SYNCFS")
	if err := s.attach(); err != nil {
		if errors.Is(err, errMirrorBusy) || isLockBusy(err) {
			return nil, &homeOwnedError{home: dir, cause: err}
		}
		return nil, err
	}
	s.startBackup()
	return s, nil
}

func (s *Store) attach() error {
	if s.shared {
		return s.attachShared()
	}
	lock, err := acquireHomeLock(s.dir)
	if err != nil {
		return err
	}
	s.lock = lock
	if _, err := s.openMirrorSnapshot(); err != nil {
		return err
	}
	return s.reconcileStore()
}

type homeOwnedError struct {
	home  string
	cause error
}

func (e *homeOwnedError) Error() string {
	return "another dalgona process owns " + e.home
}

func (e *homeOwnedError) Unwrap() error {
	return e.cause
}

func acquireHomeLock(dir string) (*os.File, error) {
	lock, err := openLockFile(filepath.Join(dir, "daemon.lock"))
	if err != nil {
		return nil, err
	}
	owned, err := tryLock(lock)
	if err == nil && owned {
		return lock, nil
	}
	if err == nil {
		err = &homeOwnedError{home: dir}
	}
	return nil, errors.Join(err, lock.Close())
}

func (s *Store) setMirror(m *mirrorDB) {
	if s.shared {
		_ = m.detach()
	}
	s.mirror = m
}

func (s *Store) setMirrorSnapshot(snap mirrorSnapshot) {
	s.idx = snap.idx
	s.setMirror(snap.mirror)
}

func (s *Store) quarantineDamagedMirror(path string, err error) error {
	if errors.Is(err, errMirrorBusy) || isLockBusy(err) || errors.Is(err, os.ErrPermission) {
		return err
	}
	info, statErr := os.Lstat(path)
	wrongFormat := statErr == nil && info.Mode().IsRegular()
	if !wrongFormat && !pebble.IsCorruptionError(err) && !strings.HasPrefix(err.Error(), "journal: state.db version ") {
		return err
	}
	if moveErr := quarantineDB(s.dir, s.quarantineDir()); moveErr != nil {
		return errors.Join(err, moveErr)
	}
	return nil
}

func (s *Store) openMirrorSnapshot() (map[string]*sessIndex, error) {
	path := filepath.Join(s.dir, "state.db")
	gate, err := lockGateBounded(path+".lock", mirrorOpenWait)
	if err != nil {
		return nil, err
	}
	snap, err := s.recoverMirror(path)
	if err != nil {
		return nil, errors.Join(err, releaseGate(gate))
	}
	snap.mirror.guard.file = gate
	s.setMirrorSnapshot(snap)
	return snap.events, nil
}

func (s *Store) recoverMirror(path string) (mirrorSnapshot, error) {
	snap, openErr := snapshotUnderGate(path, s.shared)
	if openErr == nil {
		return snap, nil
	}
	if err := s.quarantineDamagedMirror(path, openErr); err != nil {
		return mirrorSnapshot{}, err
	}
	sources, sourceErr := backupSources(s.dir)
	if sourceErr != nil {
		slog.Warn("journal: list mirror backups", "error", sourceErr)
	}
	for _, source := range sources {
		if err := restoreBackupSource(s.dir, source); err != nil {
			slog.Warn("journal: restore mirror backup", "source", source, "error", err)
			continue
		}
		if err := syncDir(s.dir); err != nil {
			return mirrorSnapshot{}, err
		}
		snap, openErr = snapshotUnderGate(path, s.shared)
		if openErr == nil {
			return snap, nil
		}
		if err := s.quarantineDamagedMirror(path, openErr); err != nil {
			return mirrorSnapshot{}, err
		}
		slog.Warn("journal: unusable mirror backup", "source", source, "error", openErr)
	}
	return snapshotUnderGate(path, s.shared)
}

func (s *Store) reconcileStore() error {
	needsRebuild, err := s.reconcileAll()
	if err != nil || !needsRebuild {
		return err
	}
	rebuildErr := s.rebuildMirror()
	if rebuildErr != nil {
		return rebuildErr
	}
	s.sessions = map[string]*sessionState{}
	needsRebuild, err = s.reconcileAll()
	if needsRebuild {
		return errors.New("journal: rebuilt mirror still disagrees with journals")
	}
	return err
}

func (s *Store) rebuildMirror() error {
	gate := s.mirror.guard.file
	s.mirror.guard.file = nil
	if err := s.mirror.Close(); err != nil {
		return errors.Join(err, releaseGate(gate))
	}
	s.mirror = nil
	if err := quarantineDB(s.dir, s.quarantineDir()); err != nil {
		return errors.Join(fmt.Errorf("journal: quarantine state.db: %w", err), releaseGate(gate))
	}
	db, err := openDBUnderGate(filepath.Join(s.dir, "state.db"), gate)
	if err != nil {
		return err
	}
	s.setMirror(db)
	s.idx = &dbIndex{events: map[string]*sessIndex{}, sessions: map[string]sessionRow{}}
	return nil
}

func (s *Store) reloadIndex() error {
	idx, err := loadSessionRows(s.mirror)
	if err != nil {
		return fmt.Errorf("journal: load mirror index: %w", err)
	}
	s.idx = idx
	return nil
}

type appendBatch struct {
	buf  []byte
	recs []emitRec
	seq  uint64
	hash string
}

func buildBatch(st *sessionState, events [][]byte) (appendBatch, error) {
	batch := appendBatch{
		recs: make([]emitRec, 0, len(events)),
		seq:  st.seq,
		hash: st.hash,
	}
	for _, ev := range events {
		if err := validEventJSON(ev); err != nil {
			return appendBatch{}, err
		}
		batch.seq++
		hash := hexOfSum(hashRecord(batch.hash, batch.seq, ev))
		lineStart := len(batch.buf)
		batch.buf = encodeLine(batch.buf, batch.seq, batch.hash, hash, ev)
		if len(batch.buf)-lineStart > maxLine {
			return appendBatch{}, errors.New("journal: event exceeds 16 MiB line limit")
		}
		batch.recs = append(batch.recs, emitRec{seq: batch.seq, hash: hash, ev: ev})
		batch.hash = hash
	}
	return batch, nil
}

func (s *Store) lockFor(session string) *sync.Mutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.slocks == nil {
		s.slocks = map[string]*sync.Mutex{}
	}
	l, ok := s.slocks[session]
	if !ok {
		l = &sync.Mutex{}
		s.slocks[session] = l
	}
	return l
}

func (s *Store) Append(ctx context.Context, session string, events ...[]byte) (uint64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if !validSessionID(session) {
		return 0, fmt.Errorf("journal: invalid session id %q", session)
	}
	l := s.lockFor(session)
	l.Lock()
	defer l.Unlock()
	if s.shared {
		if err := s.refreshOwned(session); err != nil {
			return 0, err
		}
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return 0, errors.New("journal: store is closed")
	}
	st := s.sessions[session]
	if st == nil {
		st = &sessionState{hash: genesisPrev}
		s.sessions[session] = st
	}
	s.mu.Unlock()
	if st.damaged {
		return st.seq, fmt.Errorf("journal: thread %s is damaged at seq %d", session, st.damagedSeq)
	}
	if len(events) == 0 {
		return st.seq, nil
	}
	return s.writeBatch(session, st, events)
}

func (s *Store) writeBatch(session string, st *sessionState, events [][]byte) (uint64, error) {
	batch, err := buildBatch(st, events)
	if err != nil {
		return st.seq, err
	}
	file, err := s.appendFile(session, st)
	if err != nil {
		return st.seq, err
	}
	return s.persistBatch(session, st, batch, file)
}

type AppendError struct{ Err error }

func (e *AppendError) Error() string { return e.Err.Error() }

func (e *AppendError) Unwrap() error { return e.Err }

type appendWriter interface {
	io.Writer
	Sync() error
}

func (s *Store) persistBatch(session string, st *sessionState, batch appendBatch, file appendWriter) (uint64, error) {
	if err := writeAppend(file, batch.buf, session); err != nil {
		previous := st.seq
		readErr := s.readFailedAppend(session, st)
		if st.seq > previous && st.unmirrored == 0 {
			st.unmirrored = previous + 1
		}
		return st.seq, &AppendError{Err: errors.Join(err, readErr)}
	}
	st.seq, st.hash = batch.seq, batch.hash
	if s.shared {
		st.observe(st.file)
	}
	syncErr := s.syncfs()
	mirrorErr := s.publishBatch(session, st, batch)
	return batch.seq, errors.Join(syncErr, mirrorErr)
}

func (s *Store) publishBatch(session string, st *sessionState, batch appendBatch) error {
	recs := batch.recs
	if st.unmirrored != 0 {
		file, err := os.Open(s.journalPath(session))
		if err != nil {
			return err
		}
		defer func() { _ = file.Close() }()
		cursor := replayCursor{session: session, seq: 1, prevHash: genesisPrev, collectFrom: st.unmirrored}
		if err := replayFile(file, math.MaxInt64, &cursor); err != nil {
			return err
		}
		if cursor.seq-1 != batch.seq || cursor.prevHash != batch.hash {
			return errors.New("journal: journal changed during mirror retry")
		}
		recs = cursor.records
	}
	if err := mirrorAppend(s.mirror, session, recs, batch.seq); err != nil {
		st.unmirrored = recs[0].seq
		return err
	}
	st.unmirrored = 0
	return nil
}

func (s *Store) readFailedAppend(session string, st *sessionState) error {
	st.damaged, st.damagedSeq = true, st.seq+1
	info, err := st.file.Stat()
	if err != nil {
		return err
	}
	file, err := os.Open(s.journalPath(session))
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	current, err := file.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(info, current) || info.Size() != current.Size() {
		return errors.New("journal: file changed during failed append")
	}
	cursor := replayCursor{session: session, seq: 1, prevHash: genesisPrev}
	replayErr := replayFile(file, info.Size(), &cursor)
	st.seq, st.hash = cursor.seq-1, cursor.prevHash
	st.damaged, st.damagedSeq = replayErr != nil, 0
	if st.damaged {
		st.damagedSeq = cursor.seq
		st.info = info
	}
	return replayErr
}

func writeAppend(file appendWriter, data []byte, session string) error {
	n, err := file.Write(data)
	if err != nil {
		return fmt.Errorf("journal: append %s: %w", session, err)
	}
	if n != len(data) {
		return fmt.Errorf("journal: append %s: short write %d of %d", session, n, len(data))
	}
	if err := file.Sync(); err != nil {
		return fmt.Errorf("journal: fsync %s: %w", session, err)
	}
	return nil
}

func (s *Store) syncfs() error {
	if s.syncfsRoot == "" {
		return nil
	}
	if err := syncfsHook(s.syncfsRoot); err != nil {
		return fmt.Errorf("journal: syncfs %s: %w", s.syncfsRoot, err)
	}
	return nil
}

func (s *Store) appendFile(session string, st *sessionState) (*os.File, error) {
	if st.file != nil {
		return st.file, nil
	}
	dir := s.sessionDir(session)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(s.journalPath(session), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("journal: open %s: %w", s.journalPath(session), err)
	}
	if !st.dirSynced {
		if syncErr := s.dirSync(dir); syncErr != nil {
			_ = file.Close()
			return nil, syncErr
		}
		if syncErr := s.dirSync(filepath.Dir(dir)); syncErr != nil {
			_ = file.Close()
			return nil, syncErr
		}
		st.dirSynced = true
	}
	st.file = file
	return file, nil
}

func (s *Store) Replay(session string, fn func(seq uint64, ev []byte) error) error {
	snap, err := s.beginReplay(session)
	if err != nil {
		return err
	}
	if snap.file == nil {
		return nil
	}
	cursor := replayCursor{session: session, seq: 1, prevHash: genesisPrev, fn: fn, openTail: s.shared}
	replayErr := replayFile(snap.file, snap.limit, &cursor)
	if closeErr := snap.file.Close(); closeErr != nil || replayErr != nil {
		return errors.Join(replayErr, closeErr)
	}
	if snap.damaged {
		return &DamageError{Session: session, Seq: snap.damagedSeq}
	}
	return nil
}

type replaySnapshot struct {
	file       *os.File
	limit      int64
	damaged    bool
	damagedSeq uint64
}

func (s *Store) beginReplay(session string) (replaySnapshot, error) {
	l := s.lockFor(session)
	l.Lock()
	defer l.Unlock()
	if err := s.refreshUnowned(session); err != nil {
		return replaySnapshot{}, err
	}
	s.mu.Lock()
	st := s.sessions[session]
	var seq uint64
	var damaged bool
	var damagedSeq uint64
	if st != nil {
		seq, damaged, damagedSeq = st.seq, st.damaged, st.damagedSeq
	}
	s.mu.Unlock()
	file, err := os.Open(s.journalPath(session))
	if errors.Is(err, fs.ErrNotExist) {
		if st == nil || seq == 0 {
			return replaySnapshot{}, nil
		}
		return replaySnapshot{}, fmt.Errorf("journal: session %s journal missing", session)
	}
	if err != nil {
		return replaySnapshot{}, err
	}
	info, err := file.Stat()
	if err != nil {
		return replaySnapshot{}, errors.Join(err, file.Close())
	}
	return replaySnapshot{file: file, limit: info.Size(), damaged: damaged, damagedSeq: damagedSeq}, nil
}

type replayCursor struct {
	session     string
	seq         uint64
	prevHash    string
	fn          func(uint64, []byte) error
	openTail    bool
	collectFrom uint64
	records     []emitRec
}

type replayScanner struct {
	file    *os.File
	limit   int64
	cursor  *replayCursor
	reader  *bufio.Reader
	scratch []byte
}

func replayFile(file *os.File, limit int64, cursor *replayCursor) error {
	scanner := &replayScanner{
		file:   file,
		limit:  limit,
		cursor: cursor,
		reader: bufio.NewReaderSize(io.LimitReader(file, limit), 64*1024),
	}
	for {
		line, hadNL, readErr := readJournalLine(scanner.reader, &scanner.scratch)
		stop, err := scanner.chunk(line, hadNL, readErr)
		if err != nil {
			return err
		}
		if stop {
			return nil
		}
	}
}

func (s *replayScanner) chunk(line []byte, hadNL bool, readErr error) (bool, error) {
	if line != nil && (hadNL || !s.cursor.openTail) {
		if s.cutShort(hadNL, readErr) {
			return true, nil
		}
		if err := s.cursor.replayLine(line, hadNL); err != nil {
			return true, err
		}
	}
	if readErr == nil {
		return false, nil
	}
	if errors.Is(readErr, io.EOF) {
		return true, nil
	}
	return true, readErr
}

func (s *replayScanner) cutShort(hadNL bool, readErr error) bool {
	if hadNL || s.cursor.openTail || !errors.Is(readErr, io.EOF) {
		return false
	}
	grown, err := fileGrownBeyond(s.file, s.limit)
	return err == nil && grown
}

func fileGrownBeyond(file *os.File, limit int64) (bool, error) {
	info, err := file.Stat()
	if err != nil {
		return false, err
	}
	return info.Size() > limit, nil
}

func (c *replayCursor) replayLine(line []byte, hadNL bool) error {
	verified := verifyRecord(line, c.seq, c.prevHash)
	if verified.kind != lineOK || !hadNL {
		return &DamageError{Session: c.session, Seq: c.seq}
	}
	if c.fn != nil {
		if err := c.fn(verified.seq, verified.ev); err != nil {
			return err
		}
	}
	if c.collectFrom != 0 && verified.seq >= c.collectFrom {
		c.records = append(c.records, emitRec{seq: verified.seq, hash: verified.hash, ev: slices.Clone(verified.ev)})
	}
	c.prevHash = verified.hash
	c.seq++
	return nil
}

func readJournalLine(reader *bufio.Reader, scratch *[]byte) ([]byte, bool, error) {
	acc := (*scratch)[:0]
	for {
		frag, err := reader.ReadSlice('\n')
		acc = append(acc, frag...)
		if len(acc) > maxLine {
			return nil, false, errors.New("journal: line exceeds 16 MiB")
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			*scratch = acc
			return finishJournalLine(acc, err)
		}
	}
}

func finishJournalLine(line []byte, err error) ([]byte, bool, error) {
	hadNL := len(line) > 0 && line[len(line)-1] == '\n'
	if hadNL {
		line = line[:len(line)-1]
	}
	if err == nil {
		return line, hadNL, nil
	}
	if errors.Is(err, io.EOF) && len(line) > 0 {
		return line, hadNL, io.EOF
	}
	if errors.Is(err, io.EOF) {
		return nil, false, io.EOF
	}
	return nil, false, err
}

func (s *Store) PutBlob(data []byte) (string, error) {
	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:])
	path := filepath.Join(s.blobsDir(), sha)
	s.blobMu.Lock()
	defer s.blobMu.Unlock()
	reused, err := s.reuseBlob(path, sha, int64(len(data)))
	if err != nil {
		return "", err
	}
	if reused {
		return sha, nil
	}
	if err := s.writeBlob(path, sha, data); err != nil {
		return "", err
	}
	return sha, nil
}

func (s *Store) writeBlob(path, sha string, data []byte) (retErr error) {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	closed := false
	defer func() {
		if !closed {
			retErr = errors.Join(retErr, tmp.Close())
		}
		if retErr != nil {
			retErr = errors.Join(retErr, os.Remove(tmpName))
		}
	}()
	if err := writeAppend(tmp, data, tmpName); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	closed = true
	return s.renameBlobStage(tmpName, path, sha)
}

func (s *Store) Blob(sha string) ([]byte, error) {
	path, err := s.blobPath(sha)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("journal: blob %s not found", sha)
	}
	if err != nil {
		return nil, err
	}
	return data, nil
}

func (s *Store) blobPath(sha string) (string, error) {
	if len(sha) != hexHashLen || sha != strings.ToLower(sha) {
		return "", fmt.Errorf("journal: bad blob id %q", sha)
	}
	if _, err := hexDecode(sha); err != nil {
		return "", fmt.Errorf("journal: bad blob id %q", sha)
	}
	return filepath.Join(s.blobsDir(), sha), nil
}

func (s *Store) Status(session string) (SessionHead, error) {
	l := s.lockFor(session)
	l.Lock()
	defer l.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.shared {
		if err := s.reloadIndex(); err != nil {
			return SessionHead{}, err
		}
	}
	st := s.sessions[session]
	if st == nil {
		if row, ok := s.idx.sessions[session]; ok {
			return mirrorRowHead(session, row), nil
		}
		return SessionHead{}, fmt.Errorf("journal: unknown session %s", session)
	}
	return s.freshHead(session, st), nil
}

func (s *Store) headOf(id string, st *sessionState) SessionHead {
	head := SessionHead{ID: id, HeadSeq: st.seq, Status: SessionOK}
	if st.damaged {
		head.Status = SessionDamaged
		head.DamagedSeq = st.damagedSeq
	}
	return head
}

func (s *Store) sessionIDs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessionIDsLocked()
}

func (s *Store) sessionIDsLocked() []string {
	seen := map[string]bool{}
	ids := make([]string, 0, len(s.sessions)+len(s.idx.sessions))
	for id := range s.sessions {
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	for id := range s.idx.sessions {
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}

func (s *Store) lockSessions(ids []string) func() {
	locks := make([]*sync.Mutex, 0, len(ids))
	for _, id := range ids {
		locks = append(locks, s.lockFor(id))
	}
	for _, l := range locks {
		l.Lock()
	}
	return func() {
		for _, l := range locks {
			l.Unlock()
		}
	}
}

func (s *Store) Sessions() ([]SessionHead, error) {
	s.mu.Lock()
	if s.shared {
		if err := s.reloadIndex(); err != nil {
			s.mu.Unlock()
			return nil, err
		}
	}
	ids := s.sessionIDsLocked()
	s.mu.Unlock()
	unlock := s.lockSessions(ids)
	defer unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	heads := make([]SessionHead, 0, len(ids))
	for _, id := range ids {
		if st := s.sessions[id]; st != nil {
			heads = append(heads, s.freshHead(id, st))
			continue
		}
		if row, ok := s.idx.sessions[id]; ok {
			heads = append(heads, mirrorRowHead(id, row))
		}
	}
	return heads, nil
}

func (s *Store) freshHead(id string, st *sessionState) SessionHead {
	if s.shared {
		if row, ok := s.idx.sessions[id]; ok && !st.damaged {
			return mirrorRowHead(id, row)
		}
	}
	return s.headOf(id, st)
}

func mirrorRowHead(id string, row sessionRow) SessionHead {
	status := SessionStatus(row.status)
	if status != SessionOK && status != SessionDamaged {
		status = SessionDamaged
	}
	return SessionHead{ID: id, HeadSeq: row.headSeq, Status: status}
}

func (s *Store) startBackup() {
	s.backupStop = make(chan struct{})
	s.backupWg.Go(func() {
		ticker := time.NewTicker(backupInterval)
		defer ticker.Stop()
		for {
			select {
			case <-s.backupStop:
				return
			case <-ticker.C:
				if err := s.backupDB(); err != nil {
					slog.Warn("journal: backup failed", "error", err)
				}
			}
		}
	})
}

func (s *Store) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	stopBackup := s.backupStop != nil
	if stopBackup {
		close(s.backupStop)
	}
	s.mu.Unlock()
	if stopBackup {
		s.backupWg.Wait()
	}
	s.mu.Lock()
	ids := s.sessionIDsLocked()
	s.mu.Unlock()
	unlock := s.lockSessions(ids)
	defer unlock()
	s.mu.Lock()
	m := s.mirror
	dir := s.dir
	dirSync := s.dirSync
	var fileErr error
	for _, st := range s.sessions {
		if st.file != nil {
			fileErr = errors.Join(fileErr, st.file.Close())
			st.file = nil
		}
	}
	s.mu.Unlock()
	result := fileErr
	if m != nil {
		result = errors.Join(result, closeBackup(m, dir, dirSync), m.Close())
	}
	return errors.Join(result, releaseLock(s.users), releaseLock(s.lock))
}

func (s *Store) closeLocked() error {
	var result error
	if s.mirror != nil {
		result = errors.Join(result, s.mirror.Close())
	}
	return errors.Join(result, releaseLock(s.users), releaseLock(s.lock))
}

const (
	repairGateWait       = 5000 * time.Millisecond
	repairGateMinBackoff = time.Millisecond
	repairGateMaxBackoff = 100 * time.Millisecond
)

var errRepairGateBusy = errors.New("journal: repair gate is busy")

func LockSession(dir, session string) (func() error, error) {
	sdir, err := sessionDirFor(dir, session)
	if err != nil {
		return nil, err
	}
	releaseGate, err := holdLock(filepath.Join(sdir, "repair.lock"))
	if err != nil {
		return nil, err
	}
	file, err := lockSessionFile(sdir, session)
	if err != nil {
		return nil, errors.Join(err, releaseGate())
	}
	gateErr := releaseGate()
	if gateErr != nil {
		return nil, errors.Join(gateErr, releaseLock(file))
	}
	return sync.OnceValue(func() error {
		return releaseLock(file)
	}), nil
}

func (s *Store) LockSession(session string) (func() error, error) {
	sdir, err := sessionDirFor(s.dir, session)
	if err != nil {
		return nil, err
	}
	releaseGate, err := holdLock(filepath.Join(sdir, "repair.lock"))
	if err != nil {
		return nil, err
	}
	file, err := lockSessionFile(sdir, session)
	if err != nil {
		return nil, errors.Join(err, releaseGate())
	}
	s.noteSessionLocked(sdir)
	gateErr := releaseGate()
	if gateErr != nil {
		lockErr := releaseLock(file)
		s.forgetSessionLocked(sdir)
		return nil, errors.Join(gateErr, lockErr)
	}
	return s.sessionUnlock(sdir, file), nil
}

func lockSessionFile(sdir, session string) (*os.File, error) {
	file, err := openLockFile(filepath.Join(sdir, "lock"))
	if err != nil {
		return nil, err
	}
	owned, err := tryLock(file)
	if err == nil && owned {
		return file, nil
	}
	if err == nil {
		err = fmt.Errorf("another dal process owns session %s", session)
	}
	return nil, errors.Join(err, file.Close())
}

func (s *Store) sessionUnlock(sdir string, file *os.File) func() error {
	var mu sync.Mutex
	released := false
	return func() error {
		mu.Lock()
		defer mu.Unlock()
		if released {
			return nil
		}
		releaseGate, gateErr := holdRepairGate(sdir)
		if gateErr != nil {
			return gateErr
		}
		lockErr := releaseLock(file)
		s.forgetSessionLocked(sdir)
		released = true
		return errors.Join(lockErr, releaseGate())
	}
}

func holdRepairGate(sdir string) (func() error, error) {
	return holdRepairGateFor(sdir, repairGateWait)
}

func holdRepairGateFor(sdir string, wait time.Duration) (func() error, error) {
	wait = min(max(wait, 0), repairGateWait)
	path := filepath.Join(sdir, "repair.lock")
	file, err := openGateRetry(path)
	if err != nil {
		return nil, err
	}
	if err := waitLockBackoff(file, wait); err != nil {
		return nil, errors.Join(err, file.Close())
	}
	return sync.OnceValue(func() error {
		return releaseLock(file)
	}), nil
}

func openGateRetry(path string) (*os.File, error) {
	var err error
	backoff := repairGateMinBackoff
	for attempt := range 3 {
		var file *os.File
		file, err = openLockFile(path)
		if err == nil {
			return file, nil
		}
		if attempt < 2 {
			time.Sleep(backoff)
			backoff *= 2
		}
	}
	return nil, err
}

func waitLockBackoff(file *os.File, wait time.Duration) error {
	deadline := time.Now().Add(wait)
	backoff := repairGateMinBackoff
	for {
		owned, err := tryLock(file)
		if err != nil {
			return err
		}
		if owned {
			return nil
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return fmt.Errorf("journal: lock %s: %w", file.Name(), errRepairGateBusy)
		}
		time.Sleep(min(backoff, remaining))
		backoff = min(backoff*2, repairGateMaxBackoff)
	}
}
