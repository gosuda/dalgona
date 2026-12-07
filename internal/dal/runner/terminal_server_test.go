package runner

import (
	"encoding/json/jsontext"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

type releaseSignalFakeTerminal struct {
	mu      sync.Mutex
	signals []Signal
	done    chan struct{}
	exit    Exit
}

func newReleaseSignalFakeTerminal(exited bool) *releaseSignalFakeTerminal {
	f := &releaseSignalFakeTerminal{done: make(chan struct{})}
	if exited {
		close(f.done)
	}
	return f
}

func (f *releaseSignalFakeTerminal) Read(p []byte) (int, error) {
	return 0, io.EOF
}

func (f *releaseSignalFakeTerminal) Write(p []byte) (int, error) {
	return len(p), nil
}

func (f *releaseSignalFakeTerminal) Launch() TerminalLaunch {
	return TerminalLaunch{Shell: "/bin/sh", Sandbox: SandboxOff}
}

func (f *releaseSignalFakeTerminal) Resize(columns, rows int) error {
	return nil
}

func (f *releaseSignalFakeTerminal) Signal(signal Signal) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.signals = append(f.signals, signal)
	return nil
}

func (f *releaseSignalFakeTerminal) Done() <-chan struct{} {
	return f.done
}

func (f *releaseSignalFakeTerminal) Exit() Exit {
	<-f.done
	return f.exit
}

func (f *releaseSignalFakeTerminal) Close() error {
	return nil
}

func (f *releaseSignalFakeTerminal) killSignals() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, s := range f.signals {
		if s == SignalKill {
			n++
		}
	}
	return n
}

func serveReleaseSignalFake(t *testing.T, term Terminal) string {
	t.Helper()
	id, err := servedTerminalID()
	if err != nil {
		t.Fatal(err)
	}
	serveTerminal(id, term)
	t.Cleanup(func() { releaseServedTerminal(id) })
	return id
}

func servedTerminalOpen(id string) bool {
	servedTerminals.mu.Lock()
	defer servedTerminals.mu.Unlock()
	_, ok := servedTerminals.byID[id]
	return ok
}

type floodTerminal struct {
	*releaseSignalFakeTerminal
	read atomic.Int64
}

func (f *floodTerminal) Read(p []byte) (int, error) {
	start := f.read.Add(int64(len(p))) - int64(len(p))
	for i := range p {
		p[i] = floodByte(start + int64(i))
	}
	return len(p), nil
}

const floodAlphabet = "0123456789abcdefghijklmnopqrstuvwxyz"

func floodByte(position int64) byte {
	return floodAlphabet[position%int64(len(floodAlphabet))]
}

func readServedTerminal(t *testing.T, id string, offset int64) Output {
	t.Helper()
	params, err := encodeObject(func(enc *jsontext.Encoder) error {
		if err := writeString(enc, "terminalId", id); err != nil {
			return err
		}
		return writeInt(enc, "offset", offset)
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := rpcTerminalRead(t.Context(), nil, params)
	if err != nil {
		t.Fatalf("terminal/read at %d: %v", offset, err)
	}
	out, err := decodeOutput(result)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func requireFloodPage(t *testing.T, out Output, offset int64) {
	t.Helper()
	const page = 262144
	if len(out.Data) != page || out.Next != offset+page || !out.Alive {
		t.Fatalf("page at %d: %d bytes, next %d, alive %v; want %d bytes, next %d, alive", offset, len(out.Data), out.Next, out.Alive, page, offset+page)
	}
	for i, got := range out.Data {
		if want := floodByte(offset + int64(i)); got != want {
			t.Fatalf("page at %d: byte %d = %d, want %d", offset, i, got, want)
		}
	}
}

func TestServedTerminalHoldsOneMebibyteOfUnreadOutput(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const limit, page = 1048576, 262144
		term := &floodTerminal{releaseSignalFakeTerminal: newReleaseSignalFakeTerminal(false)}
		id := serveReleaseSignalFake(t, term)
		synctest.Wait()
		if got := term.read.Load(); got != limit {
			t.Fatalf("bytes read from the terminal with no terminal/read = %d, want %d", got, limit)
		}
		requireFloodPage(t, readServedTerminal(t, id, 0), 0)
		synctest.Wait()
		if got := term.read.Load(); got != limit {
			t.Fatalf("bytes read after a read that confirmed no byte = %d, want %d", got, limit)
		}
		requireFloodPage(t, readServedTerminal(t, id, page), page)
		synctest.Wait()
		if got := term.read.Load(); got != limit+page {
			t.Fatalf("bytes read after a read that confirmed %d bytes = %d, want %d", page, got, limit+page)
		}
		requireFloodPage(t, readServedTerminal(t, id, limit), limit)
		synctest.Wait()
		if got := term.read.Load(); got != 2*limit {
			t.Fatalf("bytes read after a read that confirmed %d bytes = %d, want %d", limit, got, 2*limit)
		}
	})
}

func requireServedTerminal(t *testing.T, id string, term *releaseSignalFakeTerminal, open bool, when string) {
	t.Helper()
	synctest.Wait()
	kills := 1
	if open {
		kills = 0
	}
	if servedTerminalOpen(id) != open || term.killSignals() != kills {
		t.Fatalf("%s: open %v, kill signals %d; want open %v, kill signals %d", when, servedTerminalOpen(id), term.killSignals(), open, kills)
	}
}

func TestServedTerminalClosesAfterTwoMinutesWithoutACall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		silent, called := newReleaseSignalFakeTerminal(false), newReleaseSignalFakeTerminal(false)
		silentID, calledID := serveReleaseSignalFake(t, silent), serveReleaseSignalFake(t, called)
		time.Sleep(119 * time.Second)
		requireServedTerminal(t, silentID, silent, true, "119 s after open with no call")
		readServedTerminal(t, calledID, 0)
		time.Sleep(time.Second)
		requireServedTerminal(t, silentID, silent, false, "120 s after open with no call")
		time.Sleep(118 * time.Second)
		requireServedTerminal(t, calledID, called, true, "119 s after the last call")
		time.Sleep(time.Second)
		requireServedTerminal(t, calledID, called, false, "120 s after the last call")
		params, err := encodeTerminalID(calledID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := rpcTerminalSignal(t.Context(), nil, params); !errors.Is(err, ErrProcessNotFound) {
			t.Fatalf("call on the closed terminal = %v, want ErrProcessNotFound", err)
		}
	})
}
