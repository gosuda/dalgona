package failure

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

type Options struct {
	Home    string
	Product string
	Version string
	Masker  Masker
	Now     func() time.Time
	Notice  io.Writer
}

type Query struct {
	ID        string
	Limit     int
	OlderThan *Position
}

type Position struct {
	Time time.Time
	ID   string
}

type Summary struct {
	Count  int
	Bytes  int64
	Latest time.Time
}

type frozenRecord struct {
	record  Record
	encoded []byte
	local   []byte
}

type Store struct {
	dir       string
	product   string
	version   string
	masker    Masker
	now       func() time.Time
	notice    io.Writer
	recordsMu sync.Mutex
	frozen    map[string]frozenRecord
	notified  map[string]bool
}

func Open(ctx context.Context, options Options) (*Store, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if options.Home == "" {
		return nil, errors.New("failure: home is empty")
	}
	if info, err := os.Lstat(options.Home); err == nil {
		if info.Mode()&fs.ModeSymlink != 0 {
			return nil, errors.New("failure: directory is not private")
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("failure: directory is not private: %w", err)
	}
	dir := filepath.Join(options.Home, "failures")
	if err := ensurePrivateDir(dir); err != nil {
		return nil, err
	}
	now := options.Now
	if now == nil {
		now = time.Now
	}
	store := &Store{
		dir:      dir,
		product:  options.Product,
		version:  options.Version,
		masker:   options.Masker,
		now:      now,
		notice:   options.Notice,
		frozen:   map[string]frozenRecord{},
		notified: map[string]bool{},
	}
	store.removeStaging()
	return store, nil
}

func ownedFile(dir, name string) bool {
	info, err := os.Lstat(filepath.Join(dir, name))
	if err != nil {
		return false
	}
	if info.Mode()&fs.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return false
	}
	return true
}

var errOccurrenceConflict = errors.New("failure: occurrence id conflict")

var ErrRecordNotFound = errors.New("failure: record not found")

func isStorageError(err error) bool {
	return err != nil && strings.HasPrefix(err.Error(), "failure: write local record")
}

func ensurePrivateDir(dir string) error {
	info, err := os.Lstat(dir)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("failure: directory is not private: %w", err)
		}
		info, err = createPrivateDir(dir)
		if err != nil {
			return err
		}
	}
	return checkPrivateDirInfo(info)
}

func createPrivateDir(dir string) (os.FileInfo, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("failure: directory is not private: %w", err)
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, fmt.Errorf("failure: directory is not private: %w", err)
	}
	return info, nil
}

func checkPrivateDirInfo(info os.FileInfo) error {
	if info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() {
		return errors.New("failure: directory is not private")
	}
	if runtime.GOOS != "windows" {
		return checkPrivateDirPerm(info)
	}
	return nil
}

func checkPrivateDirPerm(info os.FileInfo) error {
	if info.Mode().Perm()&0o077 != 0 {
		return errors.New("failure: directory is not private")
	}
	if stat, ok := info.Sys().(interface{ Uid() uint32 }); ok {
		if int(stat.Uid()) != os.Getuid() {
			return errors.New("failure: directory is not private")
		}
	}
	return nil
}

func recordFilename(id string) string {
	return "failure-" + id + ".json"
}

func localFilename(id string) string {
	return "failure-" + id + ".local.json"
}

func (s *Store) Capture(ctx context.Context, input Input) (Record, error) {
	if err := ctx.Err(); err != nil {
		return Record{}, err
	}
	s.recordsMu.Lock()
	defer s.recordsMu.Unlock()
	return s.captureLocked(ctx, input)
}

func (s *Store) captureLocked(ctx context.Context, input Input) (Record, error) {
	id := input.ID
	if id == "" {
		generated, err := NewID()
		if err != nil {
			return Record{}, err
		}
		id = generated
	}
	if kept, ok := s.frozen[id]; ok {
		return s.replayFrozen(id, kept), nil
	}
	input.ID = id
	built, err := s.build(ctx, input)
	if err != nil {
		if isStorageError(err) {
			s.notify("failure log unavailable; details were not written")
		}
		return Record{}, err
	}
	if handled, record, reuseErr := s.reuseCommitted(id, built); reuseErr != nil || handled {
		return record, reuseErr
	}
	if rotateErr := s.rotate(built.encoded, built.local); rotateErr != nil {
		s.notify("failure log unavailable; details were not written")
		return Record{}, fmt.Errorf("failure: write local record: %w", rotateErr)
	}
	return s.commitPublished(id, built)
}

func (s *Store) replayFrozen(id string, kept frozenRecord) Record {
	s.writeFileIfMissing(recordFilename(id), kept.encoded)
	s.writeFileIfMissing(localFilename(id), kept.local)
	return kept.record
}

func (s *Store) reuseCommitted(id string, built builtStoreRecord) (bool, Record, error) {
	existing, readErr := os.ReadFile(filepath.Join(s.dir, recordFilename(id)))
	if readErr != nil {
		return false, Record{}, nil
	}
	if string(existing) == string(built.encoded) {
		s.frozen[id] = frozenRecord(built)
		s.writeFileIfMissing(localFilename(id), built.local)
		return true, built.record, nil
	}
	return true, Record{}, errOccurrenceConflict
}

func (s *Store) commitPublished(id string, built builtStoreRecord) (Record, error) {
	if err := s.publish(built); err != nil {
		if errors.Is(err, errOccurrenceConflict) {
			return Record{}, err
		}
		s.notify("failure log unavailable; details were not written")
		return Record{}, fmt.Errorf("failure: write local record: %w", err)
	}
	s.frozen[id] = frozenRecord(built)
	s.notify("failure recorded; run " + s.product + " failures")
	s.notified[id] = true
	return built.record, nil
}

func (s *Store) notify(message string) {
	if s.notice == nil {
		return
	}
	_, _ = io.WriteString(s.notice, message+"\n")
}

type builtStoreRecord struct {
	record  Record
	encoded []byte
	local   []byte
}

func (s *Store) build(ctx context.Context, input Input) (builtStoreRecord, error) {
	if input.Time.IsZero() {
		input.Time = s.now().UTC()
	}
	record, err := Build(ctx, input, s.masker)
	if err != nil {
		return builtStoreRecord{}, err
	}
	encoded, err := json.Marshal(record)
	if err != nil {
		return builtStoreRecord{}, fmt.Errorf("failure: write local record: %w", err)
	}
	if len(encoded) > maxRecordBytes {
		fallback, fallbackEncoded, fallbackErr := s.contentFreeEncoded(record)
		if fallbackErr != nil {
			return builtStoreRecord{}, fallbackErr
		}
		record, encoded = fallback, fallbackEncoded
	}
	local, err := s.localBytes(record, input)
	if err != nil {
		return builtStoreRecord{}, err
	}
	return builtStoreRecord{record: record, encoded: encoded, local: local}, nil
}

func (s *Store) contentFreeEncoded(record Record) (Record, []byte, error) {
	fallback := contentFree(contentFreeParams{product: record.Product, version: record.Version, name: record.Tool, class: record.Class, id: record.ID, at: record.Time, origin: OriginMain})
	fallback.Reportable = record.Reportable
	encoded, err := json.Marshal(fallback)
	if err != nil {
		return Record{}, nil, fmt.Errorf("failure: write local record: %w", err)
	}
	return fallback, encoded, nil
}

func (s *Store) localBytes(record Record, input Input) ([]byte, error) {
	argsSum := sha256.Sum256([]byte(input.Args))
	outSum := sha256.Sum256([]byte(input.Output))
	local := LocalRecord{
		SchemaVersion:      schemaVersion,
		FailureID:          record.ID,
		Correlation:        input.Correlation,
		RepairedArgsSHA256: hex.EncodeToString(argsSum[:]),
		OutputBytes:        int64(len(input.Output)),
		OutputSHA256:       hex.EncodeToString(outSum[:]),
		OS:                 runtime.GOOS,
		Arch:               runtime.GOARCH,
	}
	encoded, err := json.Marshal(local)
	if err != nil {
		return nil, fmt.Errorf("failure: write local record: %w", err)
	}
	if len(encoded) > maxSidecarBytes {
		return nil, fmt.Errorf("failure: write local record: sidecar exceeds its limit")
	}
	return encoded, nil
}

func (s *Store) publish(built builtStoreRecord) error {
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	random, err := publishRandom()
	if err != nil {
		return err
	}
	staging := ".pending-" + built.record.ID + "-" + hex.EncodeToString(random[:])
	if err := writeStagedRecord(root, staging, built.encoded); err != nil {
		return err
	}
	return s.linkStagedRecord(root, staging, built)
}

func publishRandom() ([8]byte, error) {
	var random [8]byte
	if _, err := rand.Read(random[:]); err != nil {
		return [8]byte{}, err
	}
	return random, nil
}

func writeStagedRecord(root *os.Root, staging string, encoded []byte) error {
	staged, err := root.OpenFile(staging, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, writeErr := staged.Write(encoded)
	syncErr := staged.Sync()
	closeErr := staged.Close()
	if writeErr != nil || syncErr != nil {
		_ = root.Remove(staging)
		return errors.Join(writeErr, syncErr, closeErr)
	}
	if closeErr != nil {
		_ = root.Remove(staging)
		return closeErr
	}
	return nil
}

func (s *Store) linkStagedRecord(root *os.Root, staging string, built builtStoreRecord) error {
	target := filepath.Join(s.dir, recordFilename(built.record.ID))
	if err := os.Link(filepath.Join(s.dir, staging), target); err != nil {
		_ = root.Remove(staging)
		return s.linkConflict(target, root, built, err)
	}
	_ = root.Remove(staging)
	s.syncParent()
	return s.publishSidecar(root, built.record.ID, built.local)
}

func (s *Store) linkConflict(target string, root *os.Root, built builtStoreRecord, linkErr error) error {
	if !errors.Is(linkErr, fs.ErrExist) {
		return linkErr
	}
	existing, readErr := os.ReadFile(target)
	if readErr != nil {
		return readErr
	}
	if string(existing) != string(built.encoded) {
		return errOccurrenceConflict
	}
	return s.publishSidecar(root, built.record.ID, built.local)
}

func (s *Store) publishSidecar(root *os.Root, id string, local []byte) error {
	name := localFilename(id)
	existing, err := os.ReadFile(filepath.Join(s.dir, name))
	if err == nil {
		if string(existing) == string(local) {
			return nil
		}
	}
	staged, err := root.OpenFile(name+".tmp", os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := staged.Write(local); err != nil {
		_ = staged.Close()
		return err
	}
	if err := staged.Sync(); err != nil {
		_ = staged.Close()
		return err
	}
	if err := staged.Close(); err != nil {
		return err
	}
	if err := os.Chmod(filepath.Join(s.dir, name+".tmp"), 0o600); err != nil {
		return err
	}
	return os.Rename(filepath.Join(s.dir, name+".tmp"), filepath.Join(s.dir, name))
}

func (s *Store) writeFileIfMissing(name string, data []byte) {
	path := filepath.Join(s.dir, name)
	if _, err := os.Lstat(path); err == nil {
		return
	}
	_ = os.WriteFile(path, data, 0o600)
}

func (s *Store) syncParent() {
	dir, err := os.Open(s.dir)
	if err != nil {
		return
	}
	defer func() { _ = dir.Close() }()
	_ = dir.Sync()
}

type committedRecord struct {
	id    string
	at    time.Time
	bytes int64
}

func (s *Store) rotate(encoded, local []byte) error {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return err
	}
	now := s.now()
	kept, total := s.scanCommitted(entries, now)
	incoming := int64(len(encoded) + len(local))
	kept = s.evictOverflow(kept, total, incoming)
	s.evictAged(kept, now)
	return nil
}

func (s *Store) scanCommitted(entries []os.DirEntry, now time.Time) ([]committedRecord, int64) {
	var kept []committedRecord
	var total int64
	for _, entry := range entries {
		if !recordName.MatchString(entry.Name()) {
			continue
		}
		if !ownedFile(s.dir, entry.Name()) {
			continue
		}
		id := entry.Name()[len("failure-") : len(entry.Name())-len(".json")]
		info, infoErr := entry.Info()
		if infoErr != nil {
			continue
		}
		kept, total = s.appendCommitted(kept, total, id, info, now)
	}
	slices.SortFunc(kept, func(a, b committedRecord) int {
		if a.at.Equal(b.at) {
			return strings.Compare(a.id, b.id)
		}
		if a.at.Before(b.at) {
			return -1
		}
		return 1
	})
	return kept, total
}

func (s *Store) appendCommitted(kept []committedRecord, total int64, id string, info os.FileInfo, now time.Time) ([]committedRecord, int64) {
	at := info.ModTime()
	if raw, readErr := os.ReadFile(filepath.Join(s.dir, recordFilename(id))); readErr == nil {
		if at.IsZero() {
			at = now
		}
		var decoded Record
		if decodeErr := json.Unmarshal(raw, &decoded); decodeErr == nil && !decoded.Time.IsZero() {
			at = decoded.Time
		}
	}
	size := info.Size()
	if side, sideErr := os.Lstat(filepath.Join(s.dir, localFilename(id))); sideErr == nil {
		size += side.Size()
	}
	return append(kept, committedRecord{id: id, at: at, bytes: size}), total + size
}

func (s *Store) evictOverflow(kept []committedRecord, total, incoming int64) []committedRecord {
	for len(kept) > 0 && (len(kept) >= maxRecords || total+incoming > maxCommitted) {
		oldest := kept[0]
		kept = kept[1:]
		total -= s.removeRecord(oldest.id)
	}
	return kept
}

func (s *Store) evictAged(kept []committedRecord, now time.Time) {
	for len(kept) > 0 && now.Sub(kept[0].at) > maxAge {
		oldest := kept[0]
		kept = kept[1:]
		s.removeRecord(oldest.id)
	}
}

func (s *Store) removeRecord(id string) int64 {
	var freed int64
	for _, name := range []string{recordFilename(id), localFilename(id)} {
		path := filepath.Join(s.dir, name)
		info, err := os.Lstat(path)
		if err != nil {
			continue
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			continue
		}
		if freedSize := info.Size(); freedSize >= 0 {
			freed += freedSize
		}
		_ = os.Remove(path)
	}
	return freed
}

func (s *Store) removeStaging() {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return
	}
	cutoff := s.now().Add(-stagingMaxAge)
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), ".pending-") {
			continue
		}
		info, err := entry.Info()
		if err != nil || info.ModTime().After(cutoff) {
			continue
		}
		_ = os.Remove(filepath.Join(s.dir, entry.Name()))
	}
}

func (s *Store) List(ctx context.Context, query Query) ([]Record, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.recordsMu.Lock()
	defer s.recordsMu.Unlock()
	if query.ID != "" {
		return s.findRecord(query.ID)
	}
	return s.listRecords(query)
}

func (s *Store) findRecord(id string) ([]Record, error) {
	raw, err := os.ReadFile(filepath.Join(s.dir, recordFilename(id)))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, ErrRecordNotFound
		}
		return nil, fmt.Errorf("failure: invalid stored record: %w", err)
	}
	var record Record
	if decodeErr := json.Unmarshal(raw, &record); decodeErr != nil {
		return nil, errors.New("failure: invalid stored record")
	}
	return []Record{record}, nil
}

func (s *Store) listRecords(query Query) ([]Record, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, fmt.Errorf("failure: invalid stored record: %w", err)
	}
	var records []Record
	for _, entry := range entries {
		record, skip, entryErr := s.readRecordEntry(entry.Name())
		if entryErr != nil {
			return nil, entryErr
		}
		if skip {
			continue
		}
		records = append(records, record)
	}
	slices.SortFunc(records, func(a, b Record) int { return newestFirst(a.position(), b.position()) })
	return applyRecordLimit(olderThan(records, query.OlderThan), query.Limit), nil
}

func (r Record) position() Position { return Position{Time: r.Time, ID: r.ID} }

func newestFirst(a, b Position) int {
	if a.Time.Equal(b.Time) {
		return strings.Compare(b.ID, a.ID)
	}
	if a.Time.After(b.Time) {
		return -1
	}
	return 1
}

func olderThan(records []Record, boundary *Position) []Record {
	if boundary == nil {
		return records
	}
	start := slices.IndexFunc(records, func(record Record) bool { return newestFirst(record.position(), *boundary) > 0 })
	if start < 0 {
		return nil
	}
	return records[start:]
}

func (s *Store) readRecordEntry(name string) (Record, bool, error) {
	if !recordName.MatchString(name) {
		return Record{}, true, nil
	}
	if !ownedFile(s.dir, name) {
		return Record{}, true, nil
	}
	raw, err := os.ReadFile(filepath.Join(s.dir, name))
	if err != nil {
		return Record{}, false, fmt.Errorf("failure: invalid stored record: %w", err)
	}
	var record Record
	if decodeErr := json.Unmarshal(raw, &record); decodeErr != nil {
		return Record{}, false, errors.New("failure: invalid stored record")
	}
	return record, false, nil
}

func applyRecordLimit(records []Record, limit int) []Record {
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	if len(records) > limit {
		records = records[:limit]
	}
	return records
}

func (s *Store) Summary(ctx context.Context) (Summary, error) {
	if err := ctx.Err(); err != nil {
		return Summary{}, err
	}
	s.recordsMu.Lock()
	defer s.recordsMu.Unlock()
	summary := Summary{}
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return Summary{}, fmt.Errorf("failure: invalid stored record: %w", err)
	}
	for _, entry := range entries {
		s.accountSummaryEntry(&summary, entry)
	}
	return summary, nil
}

func isSummaryEntry(name string) bool {
	if recordName.MatchString(name) {
		return true
	}
	const prefix = "failure-"
	const suffix = ".local.json"
	if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, suffix) {
		return false
	}
	return idPattern.MatchString(name[len(prefix) : len(name)-len(suffix)])
}

func (s *Store) accountSummaryEntry(summary *Summary, entry os.DirEntry) {
	name := entry.Name()
	if !isSummaryEntry(name) {
		return
	}
	if !ownedFile(s.dir, name) {
		return
	}
	info, err := entry.Info()
	if err != nil {
		return
	}
	summary.Bytes += info.Size()
	if !recordName.MatchString(name) {
		return
	}
	summary.Count++
	raw, err := os.ReadFile(filepath.Join(s.dir, name))
	if err != nil {
		return
	}
	var record Record
	if decodeErr := json.Unmarshal(raw, &record); decodeErr != nil {
		return
	}
	if record.Time.After(summary.Latest) {
		summary.Latest = record.Time
	}
}

func (s *Store) Close(_ context.Context) error {
	return nil
}

func (s *Store) Local(ctx context.Context, id string) (LocalRecord, error) {
	if err := ctx.Err(); err != nil {
		return LocalRecord{}, err
	}
	if !idPattern.MatchString(id) {
		return LocalRecord{}, errors.New(ReasonMissingCorrelation)
	}
	s.recordsMu.Lock()
	defer s.recordsMu.Unlock()
	raw, err := os.ReadFile(filepath.Join(s.dir, localFilename(id)))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return LocalRecord{}, errors.New(ReasonMissingCorrelation)
		}
		return LocalRecord{}, errors.New(ReasonMissingCorrelation)
	}
	var local LocalRecord
	if err := json.Unmarshal(raw, &local); err != nil {
		return LocalRecord{}, errors.New(ReasonMissingLocal)
	}
	if local.SchemaVersion != schemaVersion || local.FailureID != id {
		return LocalRecord{}, errors.New(ReasonMissingLocal)
	}
	return local, nil
}
