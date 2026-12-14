package journal

import (
	"bytes"
	"errors"
	"testing"
)

func TestReplayStopsAtConsumerFailureWithoutPoisoningNextReplay(t *testing.T) {
	store := mustOpen(t, t.TempDir())
	events := appendEvents(t, store, "s", 3)
	refused := errors.New("consumer cannot restore snapshot")
	for stop := uint64(1); stop <= 3; stop++ {
		var seen uint64
		err := store.Replay("s", func(seq uint64, raw []byte) error {
			seen++
			if seq != seen || seq > stop || !bytes.Equal(raw, events[seq-1]) {
				t.Fatalf("stop at %d: unexpected delivery %d at position %d", stop, seq, seen)
			}
			if seq == stop {
				return refused
			}
			return nil
		})
		if !errors.Is(err, refused) || seen != stop {
			t.Fatalf("stop at %d: delivered %d records, consumer error = %v", stop, seen, err)
		}
		requireEvents(t, replayEvents(t, store, "s"), events)
	}
}
