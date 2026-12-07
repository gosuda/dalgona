package rpc

import (
	"context"
	"encoding/json/jsontext"
	"fmt"
	"net"
	"testing"
	"testing/synctest"
)

type gatedNotifications struct{ got chan string }

func (h gatedNotifications) Notification(method string, _ jsontext.Value) { h.got <- method }

func (gatedNotifications) Request(context.Context, string, jsontext.Value) (any, error) {
	return nil, nil
}

func TestClientDeliversEveryReceivedNotificationBeforeDone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		server, clientEnd := net.Pipe()
		handler := gatedNotifications{got: make(chan string)}
		client := Dial(t.Context(), clientEnd, handler)
		const sent = ClientDispatchQueueSize / 2
		for i := range sent {
			writeLine(t, server, envelope{JSONRPC: "2.0", Method: fmt.Sprintf("test/%d", i), Params: jsontext.Value(`{}`)})
		}
		if err := server.Close(); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		for i := range sent {
			select {
			case <-client.Done():
				t.Fatalf("Done closed before notification %d of %d reached the handler", i, sent)
			default:
			}
			if got, want := <-handler.got, fmt.Sprintf("test/%d", i); got != want {
				t.Fatalf("notification %d = %s, want %s", i, got, want)
			}
		}
		<-client.Done()
	})
}
