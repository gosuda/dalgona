package mcp_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"

	"github.com/gosuda/dalgona/internal/dalgona/mcp"
)

func TestNewValidatesConfig(t *testing.T) {
	t.Parallel()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests.Add(1)
		message, err := decodeRequest(request.Body)
		if err != nil {
			writer.WriteHeader(http.StatusBadRequest)
			return
		}
		if message.Method == "initialize" {
			writeHTTPJSON(t, writer, message.ID, initResult)
			return
		}
		writer.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()
	marker := filepath.Join(t.TempDir(), "ran")
	cmdPath := writeValidationCommand(t, marker)
	cases := map[string]mcp.Config{
		"empty name":      {URL: server.URL},
		"both transports": {Name: "x", Command: cmdPath, URL: server.URL},
		"no transport":    {Name: "x"},
	}
	for name, cfg := range cases {
		if client, err := mcp.New(t.Context(), cfg); err == nil {
			_ = client.Close()
			t.Fatalf("%s: mcp.New succeeded, want validation error", name)
		}
	}
	if got := requests.Load(); got != 0 {
		t.Fatalf("invalid config reached server %d times, want 0", got)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("invalid config executed stdio command")
	}
}

func writeValidationCommand(t *testing.T, marker string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		return "cmd"
	}
	script := filepath.Join(t.TempDir(), "mcp-cmd")
	body := "#!/bin/sh\necho ran > " + marker + "\n"
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	return script
}
