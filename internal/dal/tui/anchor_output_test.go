package tui

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"testing"
	"testing/synctest"
)

func TestDockOutputStripsSplitMarkers(t *testing.T) {
	t.Parallel()
	payload := "frame" + dockWriteMarker(7) + "tail"
	for split := range len(payload) + 1 {
		t.Run(fmt.Sprint(split), func(t *testing.T) {
			t.Parallel()
			checkDockSplit(t, payload, split)
		})
	}
}

func checkDockSplit(t *testing.T, payload string, split int) {
	synctest.Test(t, func(t *testing.T) {
		var wire bytes.Buffer
		written := make(chan dockWrittenMsg, 1)
		output := newDockOutput(&wire, nil, func(msg dockWrittenMsg) { written <- msg })
		for _, part := range []string{payload[:split], payload[split:]} {
			if n, err := io.WriteString(output, part); n != len(part) || err != nil {
				t.Fatalf("Write = (%d, %v), want (%d, nil)", n, err, len(part))
			}
		}
		if message := <-written; message.revision != 7 {
			t.Fatalf("write receipt = %v", message)
		}
		if wire.String() != "frametail" {
			t.Fatalf("wire = %q, want frametail", wire.String())
		}
	})
}

func TestDockOutputAcknowledgesAfterWireWrite(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		reader, writer := io.Pipe()
		defer reader.Close()
		defer writer.Close()
		written := make(chan dockWrittenMsg, 1)
		output := newDockOutput(writer, nil, func(msg dockWrittenMsg) { written <- msg })
		done := make(chan error, 1)
		go func() {
			_, err := io.WriteString(output, "frame"+dockWriteMarker(7)+"tail")
			done <- err
		}()
		frame := make([]byte, 5)
		if _, err := io.ReadFull(reader, frame); err != nil {
			t.Fatal(err)
		}
		select {
		case message := <-written:
			t.Fatalf("premature wire receipt %v", message)
		default:
		}
		tail := make([]byte, 4)
		if _, err := io.ReadFull(reader, tail); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if string(frame)+string(tail) != "frametail" {
			t.Fatalf("wire contains marker bytes: %q %q", frame, tail)
		}
		if message := <-written; message.revision != 7 {
			t.Fatalf("wire receipt = %v", message)
		}
	})
}

type limitedDockWriter struct {
	remaining int
}

func (writer *limitedDockWriter) Write(p []byte) (int, error) {
	n := min(len(p), writer.remaining)
	writer.remaining -= n
	return n, nil
}

func TestDockOutputReturnsOriginalByteCountsOnShortWrite(t *testing.T) {
	t.Parallel()
	marker := dockWriteMarker(7)
	for _, limit := range []int{2, 7} {
		written := make(chan dockWrittenMsg, 1)
		output := newDockOutput(&limitedDockWriter{remaining: limit}, nil, func(msg dockWrittenMsg) { written <- msg })
		n, err := io.WriteString(output, "frame"+marker+"tail")
		want := limit
		if limit > len("frame") {
			want += len(marker)
		}
		if n != want || !errors.Is(err, io.ErrShortWrite) {
			t.Fatalf("limit %d: Write = (%d, %v), want (%d, short write)", limit, n, err, want)
		}
	}
}

func TestDockOutputQueriesOnlyEnabledInput(t *testing.T) {
	t.Parallel()
	for _, input := range []io.Reader{nil, bytes.NewReader(nil)} {
		var wire bytes.Buffer
		written := make(chan dockWrittenMsg, 1)
		output := newDockOutput(&wire, input, func(msg dockWrittenMsg) { written <- msg })
		if _, err := io.WriteString(output, dockQueryMarker); err != nil {
			t.Fatal(err)
		}
		want := ""
		if input != nil {
			want = dockQuery
		}
		if wire.String() != want {
			t.Fatalf("query wire = %q, want %q", wire.String(), want)
		}
	}
}

func TestDockOutputRecoversAfterBadMarker(t *testing.T) {
	t.Parallel()
	var wire bytes.Buffer
	written := make(chan dockWrittenMsg, 1)
	output := newDockOutput(&wire, nil, func(msg dockWrittenMsg) { written <- msg })
	overflow := "\x00" + string(bytes.Repeat([]byte("x"), 70))
	if n, err := io.WriteString(output, overflow); err == nil || n >= len(overflow) {
		t.Fatalf("overflow Write = (%d, %v), want an error before byte %d", n, err, len(overflow))
	}
	if n, err := io.WriteString(output, "plain"); n != len("plain") || err != nil {
		t.Fatalf("next Write = (%d, %v), want (%d, nil)", n, err, len("plain"))
	}
	if wire.String() != "plain" {
		t.Fatalf("wire = %q, want plain", wire.String())
	}
	if _, err := io.WriteString(output, "frame"+dockWriteMarker(9)+"tail"); err != nil {
		t.Fatal(err)
	}
	if message := <-written; message.revision != 9 {
		t.Fatalf("write receipt = %v", message)
	}
	if wire.String() != "plainframetail" {
		t.Fatalf("wire = %q, want plainframetail", wire.String())
	}
}

type chunkRecorder struct {
	chunks []int
	buf    bytes.Buffer
}

func (r *chunkRecorder) Write(p []byte) (int, error) {
	r.chunks = append(r.chunks, len(p))
	return r.buf.Write(p)
}

func TestDockOutputChunksAt16KiBUnderTMUX(t *testing.T) {
	t.Parallel()
	rec := new(chunkRecorder)
	written := make(chan dockWrittenMsg, 1)
	output := newDockOutputWithLimit(rec, nil, func(msg dockWrittenMsg) { written <- msg }, tmuxWriteChunk)
	body := bytes.Repeat([]byte("A"), 40<<10)
	payload := append(append([]byte(nil), body...), dockWriteMarker(3)...)
	n, err := output.Write(payload)
	if err != nil || n != len(payload) {
		t.Fatalf("Write = (%d, %v), want (%d, nil)", n, err, len(payload))
	}
	if msg := <-written; msg.revision != 3 {
		t.Fatalf("receipt = %v, want revision 3", msg)
	}
	if !bytes.Equal(rec.buf.Bytes(), body) {
		t.Fatalf("output len = %d, want %d", rec.buf.Len(), len(body))
	}
	if len(rec.chunks) != 3 || rec.chunks[0] != tmuxWriteChunk || rec.chunks[1] != tmuxWriteChunk || rec.chunks[2] != 8<<10 {
		t.Fatalf("tmux chunks = %v, want [16384 16384 8192]", rec.chunks)
	}
}
