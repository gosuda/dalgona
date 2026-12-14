package journal

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cockroachdb/pebble/v2"
	"github.com/cockroachdb/pebble/v2/vfs"
)

const (
	mirrorSchemaVersion = "1"
	mirrorOpenWait      = 5 * time.Second
)

type pebbleRunner struct {
	req  chan func() error
	res  chan error
	done chan struct{}
}

func startPebbleRunner() *pebbleRunner {
	r := &pebbleRunner{
		req:  make(chan func() error),
		res:  make(chan error),
		done: make(chan struct{}),
	}
	go func() {
		defer close(r.done)
		for fn := range r.req {
			r.res <- fn()
		}
	}()
	return r
}

func (r *pebbleRunner) call(fn func() error) error {
	r.req <- fn
	return <-r.res
}

func (r *pebbleRunner) close() {
	close(r.req)
	<-r.done
}

type mirrorDB struct {
	mu     sync.Mutex
	path   string
	db     *pebble.DB
	guard  *mirrorGuard
	runner *pebbleRunner
	closed bool
}

func (m *mirrorDB) apply(fn func(*pebble.DB) error) error {
	if m.db != nil {
		return m.runner.call(func() error { return fn(m.db) })
	}
	guard, err := lockMirrorDir(m.path)
	if err != nil {
		return fmt.Errorf("journal: open state.db: %w", err)
	}
	db, err := openMirrorHook(m.path, guard.lock)
	if err != nil {
		_ = guard.Close()
		return fmt.Errorf("journal: open state.db: %w", err)
	}
	defer func() { _ = guard.Close() }()
	defer func() { _ = db.Close() }()
	return fn(db)
}

var errMirrorClosed = errors.New("journal: state.db is closed")

func (m *mirrorDB) Close() error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil
	}
	m.closed = true
	return m.dropDBLocked()
}

func (m *mirrorDB) dropDBLocked() error {
	db, guard, runner := m.db, m.guard, m.runner
	m.db, m.guard, m.runner = nil, nil, nil
	var result error
	if db != nil {
		if runner != nil {
			result = runner.call(db.Close)
		} else {
			result = db.Close()
		}
	}
	if runner != nil {
		runner.close()
	}
	if guard != nil {
		result = errors.Join(result, guard.Close())
	}
	return result
}

func (m *mirrorDB) detach() error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil
	}
	return m.dropDBLocked()
}

type mirrorLogger struct{}

func (mirrorLogger) Infof(string, ...any)  {}
func (mirrorLogger) Fatalf(string, ...any) {}
func (mirrorLogger) Errorf(string, ...any) {}

var errMirrorBusy = errors.New("journal: state.db is busy")

type mirrorGuard struct {
	lock *pebble.Lock
	file *os.File
}

func (g *mirrorGuard) Close() error {
	return errors.Join(g.lock.Close(), releaseGate(g.file))
}

func lockMirrorDir(path string) (*mirrorGuard, error) {
	gate, err := lockGateBounded(path+".lock", mirrorOpenWait)
	if err != nil {
		return nil, err
	}
	return lockPebbleDir(path, gate)
}

func lockPebbleDir(path string, gate *os.File) (*mirrorGuard, error) {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return nil, errors.Join(err, releaseGate(gate))
	}
	lock, err := pebble.LockDirectory(path, vfs.Default)
	if err != nil {
		return nil, errors.Join(err, releaseGate(gate))
	}
	return &mirrorGuard{lock: lock, file: gate}, nil
}

var openMirrorHook = openMirror

func openMirror(path string, lock *pebble.Lock) (*pebble.DB, error) {
	dirs := &openDirs{FS: vfs.Default, dirs: map[*openDir]struct{}{}}
	db, err := pebble.Open(path, &pebble.Options{FS: dirs, Lock: lock, Logger: mirrorLogger{}})
	if err != nil {
		if closeErr := dirs.closeAll(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}
	if err != nil && damagedPebbleMetadata(path, err) {
		return nil, fmt.Errorf("%w: %w", pebble.ErrCorruption, err)
	}
	return db, err
}

type openDirs struct {
	vfs.FS
	mu   sync.Mutex
	dirs map[*openDir]struct{}
}

type openDir struct {
	vfs.File
	owner *openDirs
}

func (d *openDirs) OpenDir(name string) (vfs.File, error) {
	f, err := d.FS.OpenDir(name)
	if err != nil {
		return nil, err
	}
	dir := &openDir{File: f, owner: d}
	d.mu.Lock()
	d.dirs[dir] = struct{}{}
	d.mu.Unlock()
	return dir, nil
}

func (d *openDir) Close() error {
	d.owner.mu.Lock()
	delete(d.owner.dirs, d)
	d.owner.mu.Unlock()
	return d.File.Close()
}

func (d *openDirs) closeAll() error {
	d.mu.Lock()
	open := slices.Collect(maps.Keys(d.dirs))
	d.mu.Unlock()
	var result error
	for _, dir := range open {
		result = errors.Join(result, dir.Close())
	}
	return result
}

func damagedPebbleMetadata(path string, err error) bool {
	msg := err.Error()
	if errors.Is(err, os.ErrNotExist) {
		return strings.HasPrefix(msg, "pebble: could not open manifest file ")
	}
	if strings.HasPrefix(msg, "parsing format major version: ") || strings.HasPrefix(msg, "pebble: default format major version should not persisted") {
		return true
	}
	detail, ok := strings.CutPrefix(msg, fmt.Sprintf("pebble: database %q ", path))
	return ok && (strings.HasPrefix(detail, "was written in format major version ") || strings.HasPrefix(detail, "written in format major version ") || strings.HasPrefix(detail, "written in unknown format major version "))
}

func (m *mirrorDB) withDB(fn func(*pebble.DB) error) error {
	if m == nil {
		return errMirrorClosed
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return errMirrorClosed
	}
	return m.apply(fn)
}

func openDB(path string) (*mirrorDB, error) {
	gate, err := lockGateBounded(path+".lock", mirrorOpenWait)
	if err != nil {
		return nil, err
	}
	return openDBUnderGate(path, gate)
}

func openDBUnderGate(path string, gate *os.File) (*mirrorDB, error) {
	guard, err := lockPebbleDir(path, gate)
	if err != nil {
		return nil, fmt.Errorf("journal: open state.db: %w", err)
	}
	runner := startPebbleRunner()
	var db *pebble.DB
	if err := runner.call(func() error {
		var openErr error
		db, openErr = openMirrorHook(path, guard.lock)
		if openErr != nil {
			return openErr
		}
		if verErr := checkMirrorVersion(db); verErr != nil {
			return errors.Join(verErr, db.Close())
		}
		return nil
	}); err != nil {
		runner.close()
		return nil, errors.Join(err, guard.Close())
	}
	return &mirrorDB{db: db, guard: guard, runner: runner, path: path}, nil
}

var keyVersion = []byte("v")

func checkMirrorVersion(db *pebble.DB) error {
	value, closer, err := db.Get(keyVersion)
	switch {
	case errors.Is(err, pebble.ErrNotFound):
		return db.Set(keyVersion, []byte(mirrorSchemaVersion), pebble.Sync)
	case err != nil:
		return err
	}
	defer func() { _ = closer.Close() }()
	if string(value) != mirrorSchemaVersion {
		return fmt.Errorf("journal: state.db version %s exceeds supported version %s", value, mirrorSchemaVersion)
	}
	return nil
}

type mirrorSnapshot struct {
	mirror *mirrorDB
	idx    *dbIndex
	events map[string]*sessIndex
}

func openUsableDB(path string) (*mirrorDB, error) {
	snap, err := openUsableDBSnapshot(path, false)
	if err != nil {
		return nil, err
	}
	return snap.mirror, nil
}

func openUsableDBSnapshot(path string, wantEvents bool) (mirrorSnapshot, error) {
	m, err := openDB(path)
	if err != nil {
		return mirrorSnapshot{}, err
	}
	return m.snapshot(wantEvents)
}

func snapshotUnderGate(path string, wantEvents bool) (mirrorSnapshot, error) {
	m, err := openDBUnderGate(path, nil)
	if err != nil {
		return mirrorSnapshot{}, err
	}
	return m.snapshot(wantEvents)
}

func (m *mirrorDB) snapshot(wantEvents bool) (mirrorSnapshot, error) {
	var idx *dbIndex
	var events map[string]*sessIndex
	if err := m.withDB(func(db *pebble.DB) error {
		var serr error
		idx, events, serr = scanMirrorState(db, wantEvents)
		return serr
	}); err != nil {
		return mirrorSnapshot{}, errors.Join(err, m.Close())
	}
	return mirrorSnapshot{mirror: m, idx: idx, events: events}, nil
}

func scanMirrorState(db *pebble.DB, wantEvents bool) (*dbIndex, map[string]*sessIndex, error) {
	idx := &dbIndex{
		events:   map[string]*sessIndex{},
		sessions: map[string]sessionRow{},
	}
	var events map[string]*sessIndex
	if wantEvents {
		events = map[string]*sessIndex{}
	}
	it, err := db.NewIter(nil)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = it.Close() }()
	for valid := it.First(); valid; valid = it.Next() {
		recordMirrorKey(it.Key(), it.Value(), idx.sessions, events)
	}
	if err := it.Error(); err != nil {
		return nil, nil, err
	}
	return idx, events, nil
}

func recordMirrorKey(key, value []byte, sessions map[string]sessionRow, events map[string]*sessIndex) {
	if len(key) < 3 {
		return
	}
	switch key[0] {
	case 's':
		recordSessionKey(key[1:], value, sessions)
	case 'e':
		if events != nil {
			recordEventKey(key[1:], value, events)
		}
	}
}

func recordSessionKey(key, value []byte, sessions map[string]sessionRow) {
	sidLen := int(binary.BigEndian.Uint16(key[:2]))
	if 2+sidLen != len(key) {
		return
	}
	sessions[string(key[2:])] = coerceSessionRow(value)
}

func recordEventKey(key, value []byte, events map[string]*sessIndex) {
	if len(key) < 10 {
		return
	}
	sidLen := int(binary.BigEndian.Uint16(key[:2]))
	if 2+sidLen+8 != len(key) {
		return
	}
	sid := string(key[2 : 2+sidLen])
	seq := binary.BigEndian.Uint64(key[2+sidLen:])
	hash, _, _ := bytes.Cut(value, []byte{0})
	indexEvent(events, sid, seq, string(hash))
}

func backupSources(dir string) (sources []string, err error) {
	for _, name := range []string{"state.db.bak", "state.db.bak.old"} {
		candidate := filepath.Join(dir, name)
		if _, serr := os.Stat(candidate); serr == nil {
			sources = append(sources, candidate)
		} else if !errors.Is(serr, os.ErrNotExist) {
			err = errors.Join(err, serr)
		}
	}
	tmps, terr := tmpBackupCandidates(dir)
	return append(sources, tmps...), errors.Join(err, terr)
}

var copyBackup = copyMirrorDir

func restoreBackupSource(dir, source string) error {
	tmp, err := os.MkdirTemp(dir, "state.db.recover.tmp.*")
	if err != nil {
		return err
	}
	if copyErr := copyBackup(source, tmp); copyErr != nil {
		return errors.Join(copyErr, os.RemoveAll(tmp))
	}
	if renameErr := os.Rename(tmp, filepath.Join(dir, "state.db")); renameErr != nil {
		return errors.Join(renameErr, os.RemoveAll(tmp))
	}
	return nil
}

func copyMirrorDir(source, destination string) (retErr error) {
	return filepath.WalkDir(source, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		target := filepath.Join(destination, rel)
		if entry.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		return copyMirrorFile(path, target)
	})
}

func copyMirrorFile(source, destination string) (retErr error) {
	src, err := os.Open(source)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, src.Close()) }()
	dst, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, dst.Close()) }()
	if _, err = io.Copy(dst, src); err != nil {
		return err
	}
	return dst.Sync()
}

type sessIndex struct {
	hashes map[uint64]string
	head   uint64
}

type dbIndex struct {
	events   map[string]*sessIndex
	sessions map[string]sessionRow
}

type sessionRow struct {
	status  string
	headSeq uint64
}

func loadSessionRows(m *mirrorDB) (*dbIndex, error) {
	idx := &dbIndex{
		events:   map[string]*sessIndex{},
		sessions: map[string]sessionRow{},
	}
	if err := m.withDB(func(db *pebble.DB) error {
		return loadSessionIndex(db, idx.sessions)
	}); err != nil {
		return nil, err
	}
	return idx, nil
}

func loadSessionEvents(m *mirrorDB, sid string) (_ *sessIndex, retErr error) {
	events := map[string]*sessIndex{}
	err := m.withDB(func(db *pebble.DB) error {
		return scanSessionEvents(db, sid, func(seq uint64, hash string) {
			indexEvent(events, sid, seq, hash)
		})
	})
	if err != nil {
		return nil, err
	}
	return events[sid], nil
}

func indexEvent(events map[string]*sessIndex, sid string, seq uint64, hash string) {
	si := events[sid]
	if si == nil {
		si = &sessIndex{hashes: map[uint64]string{}}
		events[sid] = si
	}
	si.hashes[seq] = hash
	si.head = max(si.head, seq)
}

func lenPrefix(s string) []byte {
	prefix := make([]byte, 2+len(s))
	binary.BigEndian.PutUint16(prefix, uint16(len(s))) //nolint:gosec // session ids are bounded by callers
	copy(prefix[2:], s)
	return prefix
}

func seqBytes(seq uint64) []byte {
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], seq)
	return buf[:]
}

func keySession(id string) []byte {
	return append([]byte("s"), lenPrefix(id)...)
}

func keyEvent(sid string, seq uint64) []byte {
	key := append([]byte("e"), lenPrefix(sid)...)
	return append(key, seqBytes(seq)...)
}

func keyIndex(sid string, seq uint64) []byte {
	key := append([]byte("i"), lenPrefix(sid)...)
	return append(key, seqBytes(seq)...)
}

func keyPosting(trigram, sid string, seq uint64) []byte {
	key := append([]byte("t"), trigram...)
	key = append(key, '\x1f')
	key = append(key, lenPrefix(sid)...)
	return append(key, seqBytes(seq)...)
}

func upperBound(prefix []byte) []byte {
	upper := bytes.Clone(prefix)
	for i := len(upper) - 1; i >= 0; i-- {
		if upper[i] != 0xff {
			upper[i]++
			return upper[:i+1]
		}
	}
	return nil
}

func sessionPrefix(kind byte, sid string) []byte {
	return append([]byte{kind}, lenPrefix(sid)...)
}

func scanSessionEvents(db *pebble.DB, sid string, fn func(seq uint64, hash string)) error {
	prefix := sessionPrefix('e', sid)
	it, err := db.NewIter(&pebble.IterOptions{LowerBound: prefix, UpperBound: upperBound(prefix)})
	if err != nil {
		return err
	}
	defer func() { _ = it.Close() }()
	for valid := it.First(); valid; valid = it.Next() {
		key := it.Key()
		seq := binary.BigEndian.Uint64(key[len(key)-8:])
		hash, _, _ := bytes.Cut(it.Value(), []byte{0})
		fn(seq, string(hash))
	}
	return it.Error()
}

func loadSessionIndex(db *pebble.DB, sessions map[string]sessionRow) (retErr error) {
	it, err := db.NewIter(&pebble.IterOptions{LowerBound: []byte("s"), UpperBound: []byte("t")})
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, it.Close()) }()
	for valid := it.First(); valid; valid = it.Next() {
		key := it.Key()[1:]
		id := string(key[2 : 2+binary.BigEndian.Uint16(key)])
		sessions[id] = coerceSessionRow(it.Value())
	}
	return it.Error()
}

func coerceSessionRow(value []byte) sessionRow {
	status, rest, _ := strings.Cut(string(value), "\x1f")
	head, _, _ := strings.Cut(rest, "\x1f")
	row := sessionRow{status: status}
	if row.status != string(SessionOK) && row.status != string(SessionDamaged) {
		row.status = string(SessionDamaged)
	}
	seq, err := strconv.ParseInt(head, 10, 64)
	if err != nil || seq < 0 {
		seq = 0
	}
	row.headSeq = uint64(seq) //nolint:gosec // seq is clamped to >= 0
	return row
}

type fetchResult struct {
	hash string
	ev   []byte
	ok   bool
}

func fetchRow(m *mirrorDB, sid string, seq uint64) (fetchResult, error) {
	var result fetchResult
	err := m.withDB(func(db *pebble.DB) error {
		var ferr error
		result, ferr = fetchRowDB(db, sid, seq)
		return ferr
	})
	return result, err
}

func fetchRowDB(db *pebble.DB, sid string, seq uint64) (fetchResult, error) {
	value, closer, err := db.Get(keyEvent(sid, seq))
	if errors.Is(err, pebble.ErrNotFound) {
		return fetchResult{}, nil
	}
	if err != nil {
		return fetchResult{}, err
	}
	defer func() { _ = closer.Close() }()
	hash, ev, _ := bytes.Cut(value, []byte{0})
	return fetchResult{hash: string(hash), ev: bytes.Clone(ev), ok: true}, nil
}

func trigrams(body string) map[string]struct{} {
	set := map[string]struct{}{}
	runes := []rune(strings.ToLower(body))
	for i := 0; i+3 <= len(runes); i++ {
		set[string(runes[i:i+3])] = struct{}{}
	}
	return set
}

func setSessionRow(batch *pebble.Batch, db *pebble.DB, sid, status string, headSeq uint64) error {
	value, closer, err := db.Get(keySession(sid))
	switch {
	case err == nil:
		prior := coerceSessionRow(value)
		_ = closer.Close()
		if prior.status == string(SessionDamaged) {
			status = string(SessionDamaged)
		}
	case !errors.Is(err, pebble.ErrNotFound):
		return err
	}
	row := status + "\x1f" + strconv.FormatUint(headSeq, 10) + "\x1f" + time.Now().UTC().Format(time.RFC3339)
	return batch.Set(keySession(sid), []byte(row), nil)
}

func insertEvents(batch *pebble.Batch, db *pebble.DB, sid string, recs []emitRec) error {
	for _, rec := range recs {
		if err := batch.Set(keyEvent(sid, rec.seq), append([]byte(rec.hash), append([]byte{0}, rec.ev...)...), nil); err != nil {
			return err
		}
		kind, body, ok := searchText(rec.ev)
		if !ok {
			continue
		}
		if err := batch.Set(keyIndex(sid, rec.seq), []byte(kind+"\x00"+body), nil); err != nil {
			return err
		}
		for trigram := range trigrams(body) {
			if err := batch.Set(keyPosting(trigram, sid, rec.seq), nil, nil); err != nil {
				return err
			}
		}
	}
	return nil
}

func mirrorAppend(m *mirrorDB, sid string, recs []emitRec, headSeq uint64) error {
	return m.withDB(func(db *pebble.DB) error {
		batch := db.NewBatch()
		defer func() { _ = batch.Close() }()
		if err := insertEvents(batch, db, sid, recs); err != nil {
			return err
		}
		if err := setSessionRow(batch, db, sid, string(SessionOK), headSeq); err != nil {
			return err
		}
		return batch.Commit(pebble.Sync)
	})
}

func deleteSessionRows(batch *pebble.Batch, db *pebble.DB, sid string) error {
	prefix := sessionPrefix('i', sid)
	it, err := db.NewIter(&pebble.IterOptions{LowerBound: prefix, UpperBound: upperBound(prefix)})
	if err != nil {
		return err
	}
	defer func() { _ = it.Close() }()
	for valid := it.First(); valid; valid = it.Next() {
		key := it.Key()
		seq := binary.BigEndian.Uint64(key[len(key)-8:])
		_, body, _ := bytes.Cut(it.Value(), []byte{0})
		for trigram := range trigrams(string(body)) {
			if err := batch.Delete(keyPosting(trigram, sid, seq), nil); err != nil {
				return err
			}
		}
	}
	if err := it.Error(); err != nil {
		return err
	}
	for _, kind := range []byte{'e', 'i'} {
		prefix := sessionPrefix(kind, sid)
		if err := batch.DeleteRange(prefix, upperBound(prefix), nil); err != nil {
			return err
		}
	}
	return nil
}

func replaceSessionDB(db *pebble.DB, sid string, recs []emitRec, head SessionHead) error {
	batch := db.NewBatch()
	defer func() { _ = batch.Close() }()
	if err := deleteSessionRows(batch, db, sid); err != nil {
		return err
	}
	if err := insertEvents(batch, db, sid, recs); err != nil {
		return err
	}
	if err := setSessionRow(batch, db, sid, string(head.Status), head.HeadSeq); err != nil {
		return err
	}
	return batch.Commit(pebble.Sync)
}

func removeSession(m *mirrorDB, sid string) error {
	return m.withDB(func(db *pebble.DB) error {
		batch := db.NewBatch()
		defer func() { _ = batch.Close() }()
		if err := deleteSessionRows(batch, db, sid); err != nil {
			return err
		}
		if err := batch.Delete(keySession(sid), nil); err != nil {
			return err
		}
		return batch.Commit(pebble.Sync)
	})
}

func upsertSession(m *mirrorDB, sid string, status string, headSeq uint64) error {
	return m.withDB(func(db *pebble.DB) error {
		return upsertSessionDB(db, sid, status, headSeq)
	})
}

func upsertSessionDB(db *pebble.DB, sid string, status string, headSeq uint64) error {
	batch := db.NewBatch()
	defer func() { _ = batch.Close() }()
	if err := setSessionRow(batch, db, sid, status, headSeq); err != nil {
		return err
	}
	return batch.Commit(pebble.Sync)
}

func (s *Store) backupDB() error {
	ids := s.sessionIDs()
	unlock := s.lockSessions(ids)
	defer unlock()
	s.mu.Lock()
	m, dir, dirSync := s.mirror, s.dir, s.dirSync
	s.mu.Unlock()
	if m == nil {
		return nil
	}
	return backupDBFiles(m, dir, dirSync)
}

var (
	backupPublishMu sync.Mutex
	backupStageSeq  atomic.Uint64
)

func nextBackupPath(dir, kind string) string {
	for {
		path := filepath.Join(dir, fmt.Sprintf("state.db.bak.tmp.%s.%d.%d", kind, os.Getpid(), backupStageSeq.Add(1)))
		if _, err := os.Stat(path); err != nil {
			return path
		}
	}
}

func checkpointMirror(m *mirrorDB, staging string) error {
	if err := m.withDB(func(db *pebble.DB) error {
		return db.Checkpoint(staging)
	}); err != nil {
		return fmt.Errorf("journal: backup state.db: %w", err)
	}
	return nil
}

func closeBackup(m *mirrorDB, dir string, dirSync func(string) error) error {
	return publishStagedBackup(m, dir, dirSync, m.detach)
}

func backupDBFiles(m *mirrorDB, dir string, dirSync func(string) error) error {
	return publishStagedBackup(m, dir, dirSync, nil)
}

func publishStagedBackup(m *mirrorDB, dir string, dirSync func(string) error, between func() error) (retErr error) {
	backupPublishMu.Lock()
	defer backupPublishMu.Unlock()
	staging := nextBackupPath(dir, "staged")
	defer func() { retErr = errors.Join(retErr, os.RemoveAll(staging)) }()
	if err := checkpointMirror(m, staging); err != nil {
		return err
	}
	if between != nil {
		retErr = errors.Join(retErr, between())
	}
	return errors.Join(retErr, installBackup(dir, staging, filepath.Join(dir, "state.db.bak.tmp"), dirSync))
}

func tmpBackupCandidates(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("journal: list backup candidates: %w", err)
	}
	var candidates []tmpBackup
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || (name != "state.db.bak.tmp" && !strings.HasPrefix(name, "state.db.bak.tmp.staged.")) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		candidates = append(candidates, tmpBackup{path: filepath.Join(dir, name), modTime: info.ModTime()})
	}
	slices.SortStableFunc(candidates, func(a, b tmpBackup) int {
		return b.modTime.Compare(a.modTime)
	})
	paths := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		paths = append(paths, candidate.path)
	}
	return paths, nil
}

type tmpBackup struct {
	path    string
	modTime time.Time
}

func retireDir(dir, path string) (string, error) {
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", fmt.Errorf("journal: check stale backup: %w", err)
	}
	retired := nextBackupPath(dir, "trash")
	if err := renameBackupDir(path, retired); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", fmt.Errorf("journal: retire stale backup: %w", err)
	}
	return retired, nil
}

const peerStagingGrace = 5 * time.Minute

func liveStagingDir(entry os.DirEntry) bool {
	info, err := entry.Info()
	return err != nil || time.Since(info.ModTime()) < peerStagingGrace
}

func retireStaleStaging(dir, keep string) (trash []string, err error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("journal: list stale backups: %w", err)
	}
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), "state.db.bak.tmp.") {
			continue
		}
		stale := filepath.Join(dir, entry.Name())
		if stale == keep || liveStagingDir(entry) {
			continue
		}
		retired, err := retireDir(dir, stale)
		if err != nil {
			return trash, err
		}
		if retired != "" {
			trash = append(trash, retired)
		}
	}
	return trash, nil
}

func installBackup(dir, staging, tmp string, dirSync func(string) error) (retErr error) {
	release, err := holdLock(filepath.Join(dir, "repair.lock"))
	if err != nil {
		return err
	}
	trash, lockedErr := installBackupLocked(dir, staging, tmp, dirSync)
	retErr = errors.Join(retErr, release())
	for _, path := range trash {
		retErr = errors.Join(retErr, os.RemoveAll(path))
	}
	return errors.Join(retErr, lockedErr)
}

func retireSuperseded(dir, tmp, keep string) (trash []string, retiredOld string, err error) {
	trash, err = retireStaleStaging(dir, keep)
	if err != nil {
		return trash, "", err
	}
	old := filepath.Join(dir, "state.db.bak.old")
	for _, path := range []string{tmp, old} {
		retired, rerr := retireDir(dir, path)
		if rerr != nil {
			return trash, "", rerr
		}
		if path == old {
			retiredOld = retired
		} else if retired != "" {
			trash = append(trash, retired)
		}
	}
	return trash, retiredOld, nil
}

func installBackupLocked(dir, staging, tmp string, dirSync func(string) error) (trash []string, err error) {
	final := filepath.Join(dir, "state.db.bak")
	if skip, serr := stagedOutdated(final, staging); serr != nil || skip {
		return nil, serr
	}
	trash, retiredOld, err := retireSuperseded(dir, tmp, staging)
	if err != nil {
		return trash, err
	}
	moreTrash, serr := swapStagedBackup(dir, staging, tmp, retiredOld, dirSync)
	return append(trash, moreTrash...), serr
}

func stagedOutdated(final, staged string) (bool, error) {
	fin, ferr := os.Stat(final)
	if ferr != nil && !errors.Is(ferr, os.ErrNotExist) {
		return false, ferr
	}
	st, serr := os.Stat(staged)
	if serr != nil {
		return false, serr
	}
	if fin == nil || fin.ModTime().After(time.Now().Add(peerStagingGrace)) {
		return false, nil
	}
	return fin.ModTime().After(st.ModTime()), nil
}

func swapStagedBackup(dir, staging, tmp, retiredOld string, dirSync func(string) error) (trash []string, err error) {
	final := filepath.Join(dir, "state.db.bak")
	old := filepath.Join(dir, "state.db.bak.old")
	restore := func() {
		if retiredOld != "" {
			_ = renameBackupDir(retiredOld, old)
		}
	}
	if rerr := renameBackupDir(staging, tmp); rerr != nil {
		restore()
		return trash, fmt.Errorf("journal: stage backup: %w", rerr)
	}
	swapped, serr := swapBackup(tmp, final, old)
	if serr != nil {
		restore()
		return trash, serr
	}
	retiredSwap, rerr := retireDir(dir, swapped)
	if rerr != nil {
		return trash, rerr
	}
	if retiredSwap != "" {
		trash = append(trash, retiredSwap)
	}
	if retiredOld != "" {
		trash = append(trash, retiredOld)
	}
	if serr := dirSync(dir); serr != nil {
		return trash, fmt.Errorf("journal: sync backup dir %s: %w", dir, serr)
	}
	return trash, nil
}

func swapBackup(tmp, final, old string) (string, error) {
	if err := renameBackupDir(final, old); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("journal: swap old backup: %w", err)
	}
	if err := renameBackupDir(tmp, final); err != nil {
		return "", fmt.Errorf("journal: install state.db.bak: %w", err)
	}
	return old, nil
}

var (
	quarantineNow = time.Now
	quarantineSeq atomic.Uint64
)

func quarantineDB(dir, quarantine string) error {
	stem, stemErr := quarantineStem(quarantine)
	if stemErr != nil {
		return stemErr
	}
	var result error
	for _, suffix := range []string{"", "-wal", "-shm"} {
		src := filepath.Join(dir, "state.db"+suffix)
		if _, statErr := os.Stat(src); statErr != nil {
			continue
		}
		if renameErr := renameBackupDir(src, stem+suffix); renameErr != nil {
			result = errors.Join(result, renameErr)
		}
	}
	return result
}

func quarantineStem(quarantine string) (string, error) {
	stamp := quarantineNow().UnixNano()
	pid := os.Getpid()
	seq := quarantineSeq.Add(1)
	base := fmt.Sprintf("state-%d-%d-%d", stamp, pid, seq)
	for attempt := range 100 {
		name := base + ".db"
		if attempt > 0 {
			name = fmt.Sprintf("%s-%d.db", base, attempt)
		}
		free, freeErr := quarantineFree(quarantine, name)
		if freeErr != nil {
			return "", freeErr
		}
		if !free {
			continue
		}
		return filepath.Join(quarantine, name), nil
	}
	return "", fmt.Errorf("journal: quarantine names exhausted in %s", quarantine)
}

func quarantineFree(quarantine, name string) (bool, error) {
	for _, suffix := range []string{"", "-wal", "-shm"} {
		_, err := os.Stat(filepath.Join(quarantine, name+suffix))
		if err == nil {
			return false, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
	}
	return true, nil
}

func queryIndexRowsDB(ctx context.Context, db *pebble.DB, terms []string) ([]SearchHit, error) {
	var rows []SearchHit
	var candidates map[postingKey]struct{}
	for i, term := range terms {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		set, err := termCandidates(db, term)
		if err != nil {
			return nil, err
		}
		if i == 0 {
			candidates = set
			continue
		}
		intersectSet(candidates, set)
	}
	if err := collectIndexRows(ctx, db, candidates, terms, &rows); err != nil {
		return nil, err
	}
	return rows, nil
}

func termCandidates(db *pebble.DB, term string) (map[postingKey]struct{}, error) {
	var candidates map[postingKey]struct{}
	for i, trigram := range trigramList(term) {
		set, err := postingSet(db, trigram)
		if err != nil {
			return nil, err
		}
		if i == 0 {
			candidates = set
			continue
		}
		intersectSet(candidates, set)
	}
	return candidates, nil
}

func intersectSet(candidates, set map[postingKey]struct{}) {
	for key := range candidates {
		if _, ok := set[key]; !ok {
			delete(candidates, key)
		}
	}
}

func trigramList(term string) []string {
	runes := []rune(strings.ToLower(term))
	list := make([]string, 0, len(runes))
	for i := 0; i+3 <= len(runes); i++ {
		list = append(list, string(runes[i:i+3]))
	}
	return list
}

type postingKey struct {
	sid string
	seq uint64
}

func postingSet(db *pebble.DB, trigram string) (map[postingKey]struct{}, error) {
	prefix := append([]byte("t"), trigram...)
	prefix = append(prefix, '\x1f')
	it, err := db.NewIter(&pebble.IterOptions{LowerBound: prefix, UpperBound: upperBound(prefix)})
	if err != nil {
		return nil, err
	}
	defer func() { _ = it.Close() }()
	set := map[postingKey]struct{}{}
	for valid := it.First(); valid; valid = it.Next() {
		key := it.Key()[len(prefix):]
		sidLen := int(binary.BigEndian.Uint16(key))
		sid := string(key[2 : 2+sidLen])
		seq := binary.BigEndian.Uint64(key[2+sidLen:])
		set[postingKey{sid: sid, seq: seq}] = struct{}{}
	}
	return set, it.Error()
}

func collectIndexRows(ctx context.Context, db *pebble.DB, candidates map[postingKey]struct{}, terms []string, rows *[]SearchHit) error {
	keys := make([]postingKey, 0, len(candidates))
	for key := range candidates {
		keys = append(keys, key)
	}
	slices.SortFunc(keys, func(a, b postingKey) int {
		if a.sid != b.sid {
			return strings.Compare(a.sid, b.sid)
		}
		return cmp.Compare(a.seq, b.seq)
	})
	for _, key := range keys {
		if err := ctx.Err(); err != nil {
			return err
		}
		hit, ok, err := indexRowHit(db, key, terms)
		if err != nil {
			return err
		}
		if ok {
			*rows = append(*rows, hit)
		}
	}
	return nil
}

func indexRowHit(db *pebble.DB, key postingKey, terms []string) (SearchHit, bool, error) {
	value, closer, err := db.Get(keyIndex(key.sid, key.seq))
	if err != nil {
		if errors.Is(err, pebble.ErrNotFound) {
			return SearchHit{}, false, nil
		}
		return SearchHit{}, false, err
	}
	defer func() { _ = closer.Close() }()
	kind, body, _ := bytes.Cut(value, []byte{0})
	lower := strings.ToLower(string(body))
	for _, term := range terms {
		if !strings.Contains(lower, strings.ToLower(term)) {
			return SearchHit{}, false, nil
		}
	}
	return SearchHit{Session: key.sid, Seq: key.seq, Kind: string(kind), Body: string(body)}, true, nil
}
