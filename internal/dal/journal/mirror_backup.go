package journal

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cockroachdb/pebble/v2"
)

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
