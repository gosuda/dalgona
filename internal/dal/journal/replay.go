package journal

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
)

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
