package tui

import (
	"bufio"
	"context"
	"encoding/json/jsontext"
	"errors"
	"io"
	"testing"
	"time"
)

type pipeEnd struct {
	*io.PipeReader
	*io.PipeWriter
}

func (p pipeEnd) Close() error {
	return errors.Join(p.PipeReader.Close(), p.PipeWriter.Close())
}

func answerHandshake(requests io.Reader, replies io.Writer) error {
	reader := bufio.NewReader(requests)
	id, err := readRequest(reader, "initialize")
	if err != nil {
		return err
	}
	if err := writeServerLine(replies, `{"jsonrpc":"2.0","id":`+id+`,"result":{"userAgent":"dalgona/test"}}`); err != nil {
		return err
	}
	return readNotification(reader, "initialized")
}

func nextPhase(t *testing.T, phases <-chan MachinePhase) MachinePhase {
	t.Helper()
	select {
	case got := <-phases:
		return got
	case <-time.After(10 * time.Second):
		t.Fatal("no machine phase arrived")
		return MachinePhase{}
	}
}

func TestLocalMachineReportsTheReadErrorWhenTheConnectionDrops(t *testing.T) {
	t.Parallel()
	reset := errors.New("read unix @dal: connection reset by peer")
	fromServer, serverWrites := io.Pipe()
	fromClient, clientWrites := io.Pipe()
	phases := make(chan MachinePhase, 4)
	set, err := Local(func(context.Context) (io.ReadWriteCloser, error) {
		return pipeEnd{PipeReader: fromServer, PipeWriter: clientWrites}, nil
	})(MachineEvents{
		Phase:   func(change MachinePhase) { phases <- change },
		Notify:  func(Link, string, jsontext.Value) {},
		Request: func(context.Context, Link, string, jsontext.Value) (any, error) { return nil, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = set.Close() }()
	served := make(chan error, 1)
	go func() { served <- answerHandshake(fromClient, serverWrites) }()
	if err := errors.Join(set.Connect(localMachineID), <-served); err != nil {
		t.Fatal(err)
	}
	if got := nextPhase(t, phases); got.Phase != "connected" || got.Err != nil {
		t.Fatalf("first phase = %q with error %v, want connected", got.Phase, got.Err)
	}
	_ = serverWrites.CloseWithError(reset)
	if got := nextPhase(t, phases); got.Phase != "offline" || !errors.Is(got.Err, reset) {
		t.Fatalf("phase after the read failed = %q with error %v, want offline with %v", got.Phase, got.Err, reset)
	}
}
