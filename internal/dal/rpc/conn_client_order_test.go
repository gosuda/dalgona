package rpc

import (
	"context"
	"encoding/json/jsontext"
	"net"
	"testing"
	"testing/synctest"
)

type handoffRecorder struct {
	seen    chan string
	deliver bool
}

func (h handoffRecorder) Notification(method string, _ jsontext.Value) { h.seen <- method }

func (h handoffRecorder) Request(ctx context.Context, method string, _ jsontext.Value) (any, error) {
	h.seen <- method
	if !h.deliver {
		return nil, nil
	}
	Delivered(ctx)
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestOrderedClientHandsEachRequestOnBeforeTheNextMessage(t *testing.T) {
	for _, deliver := range []bool{true, false} {
		synctest.Test(t, func(t *testing.T) {
			server, clientEnd := net.Pipe()
			handler := handoffRecorder{seen: make(chan string), deliver: deliver}
			client := Dial(WithOrderedRequests(t.Context()), clientEnd, handler)
			writeLine(t, server, envelope{JSONRPC: "2.0", ID: jsontext.Value(`"r1"`), Method: "test/request", Params: jsontext.Value(`{}`)})
			writeLine(t, server, envelope{JSONRPC: "2.0", Method: "test/after", Params: jsontext.Value(`{}`)})
			synctest.Wait()
			for _, want := range []string{"test/request", "test/after"} {
				if got := <-handler.seen; got != want {
					t.Fatalf("handler saw %s, want %s first", got, want)
				}
			}
			if err := client.Close(); err != nil {
				t.Fatal(err)
			}
			_ = server.Close()
		})
	}
}
