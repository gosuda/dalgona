package tui

import (
	"bufio"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"fmt"
	"net"
	"testing"
	"testing/synctest"
	"time"
)

func TestApprovalPendingExitClosesTransportWithoutConsent(t *testing.T) {
	t.Parallel()
	warmSignalPackage()
	synctest.Test(t, func(t *testing.T) {
		output := newOutputBuffer()
		var disconnected time.Time
		run := startTUI(t, output, nil, func(conn net.Conn) error {
			err := servePendingExit(conn)
			disconnected = time.Now()
			return err
		})
		defer run.cancel()
		output.waitFor(run.ctx, t, "Approval", "Run command", "echo pending")
		quit := time.Now()
		writeKeys(t, run.keyboard, "\x03\x03")
		run.wait(t)
		if disconnected.Sub(quit) >= 4*time.Second {
			t.Errorf("double Ctrl+C left the approval blocking exit for %s", disconnected.Sub(quit))
		}
	})
}

func servePendingExit(conn net.Conn) error {
	defer conn.Close()
	reader := bufio.NewReader(conn)
	if err := serveThreadStart(conn, reader); err != nil {
		return err
	}
	if err := writeMessages(conn, []string{
		`{"jsonrpc":"2.0","method":"turn/started","params":{"threadId":"t1","turn":{"id":"turn1","items":[],"status":"inProgress"}}}`,
		`{"jsonrpc":"2.0","id":"pending","method":"item/commandExecution/requestApproval","params":{"threadId":"t1","turnId":"turn1","itemId":"cmd1","startedAtMs":2,"command":"echo pending"}}`,
	}); err != nil {
		return err
	}
	scanner := bufio.NewScanner(reader)
	for scanner.Scan() {
		var message struct {
			ID     jsontext.Value `json:"id"`
			Result jsontext.Value `json:"result"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &message); err != nil {
			return fmt.Errorf("decode exit message: %w", err)
		}
		if string(message.ID) == `"pending"` && len(message.Result) != 0 {
			return fmt.Errorf("exit decided pending approval: %s", message.Result)
		}
	}
	return scanner.Err()
}
