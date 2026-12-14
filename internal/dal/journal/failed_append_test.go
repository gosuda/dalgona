package journal

import (
	"bytes"
	"errors"
	"io"
	"os"
	"testing"
)

type failedWriter struct {
	*os.File
	failure string
}

func (w failedWriter) Write(data []byte) (int, error) {
	first := bytes.IndexByte(data, '\n') + 1
	switch w.failure {
	case "zero":
		return 0, io.ErrShortWrite
	case "boundary":
		return w.File.Write(data[:first])
	case "partial":
		return w.File.Write(data[:first+1])
	default:
		return w.File.Write(data)
	}
}

func (w failedWriter) Sync() error { return io.ErrClosedPipe }

func TestFailedAppendTracksCompleteDiskRecords(t *testing.T) {
	for _, failure := range []string{"zero", "boundary", "partial", "sync"} {
		t.Run(failure, func(t *testing.T) {
			checkFailedAppend(t, failure)
		})
	}
}

func checkFailedAppend(t *testing.T, failure string) {
	dir := t.TempDir()
	s := mustOpen(t, dir)
	appendEvents(t, s, "s", 1)
	st := s.sessions["s"]
	batch, err := buildBatch(st, [][]byte{event(2), event(3)})
	if err != nil {
		t.Fatal(err)
	}
	seq, err := s.persistBatch("s", st, batch, failedWriter{st.file, failure})
	if err == nil || failure == "sync" && !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("append failure = %v", err)
	}
	data := readFile(t, journalFile(dir))
	var want uint64
	for _, b := range data {
		if b == '\n' {
			want++
		}
	}
	if seq != want || st.seq != want {
		t.Fatalf("returned %d, cached %d, disk has %d complete records", seq, st.seq, want)
	}
	checkAppendRetry(t, s, data, want)
}

func checkAppendRetry(t *testing.T, s *Store, data []byte, want uint64) {
	next, retryErr := s.Append(t.Context(), "s", event(4))
	if !bytes.HasSuffix(data, []byte{'\n'}) {
		if retryErr == nil || retryErr.Error() != "journal: thread s is damaged at seq 3" || !bytes.Equal(data, readFile(t, s.journalPath("s"))) {
			t.Fatalf("partial tail not protected: %v", retryErr)
		}
		return
	}
	if retryErr != nil || next != want+1 {
		t.Fatalf("intact retry = %d, %v", next, retryErr)
	}
	if got := replayEvents(t, s, "s"); !bytes.Equal(got[len(got)-1], event(4)) {
		t.Fatal("retry did not extend the verified chain")
	}
}
