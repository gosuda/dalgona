package main

import (
	"errors"
	"io"
	"strings"
	"testing"
)

func TestPasteInstructionMustPrintBeforeInputCanWin(t *testing.T) {
	t.Parallel()
	const link = "https://example.invalid/authorize"
	input := strings.NewReader("pending input\n")
	requireUnconsumedLoginLine(t, link, input)

	var output strings.Builder
	prompt := loginPrompt("notes", stdio{in: input, out: &output})
	if err := prompt.Open(link); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), link) || !strings.Contains(output.String(), "Or paste") {
		t.Fatal("the complete login instructions were not visible before input")
	}
	before := output.Len()
	got, err := prompt.Paste(t.Context())
	if err != nil || got != "pending input" || output.Len() != before {
		t.Fatalf("paste rewrote the prompt or lost input: %q, %v", got, err)
	}
}

func requireUnconsumedLoginLine(t *testing.T, link string, input *strings.Reader) {
	t.Helper()
	unread := input.Len()
	for _, match := range []string{link, "Or paste"} {
		out := failingCommandOutput{match: match, err: io.ErrClosedPipe}
		prompt := loginPrompt("notes", stdio{in: input, out: out})
		err := prompt.Open(link)
		if !errors.Is(err, io.ErrClosedPipe) || input.Len() != unread {
			t.Fatalf("write failure at %q: unread=%d error=%v", match, input.Len(), err)
		}
		if strings.Contains(err.Error(), io.ErrClosedPipe.Error()) || strings.Contains(err.Error(), link) {
			t.Fatalf("prompt failure exposed the link or writer message: %v", err)
		}
	}
}

func TestMCPLoginReceiptReportsCompletedOperation(t *testing.T) {
	t.Parallel()
	var output strings.Builder
	err := printMCPLogin(&output, "notes")
	if err != nil {
		t.Fatalf("printMCPLogin to builder: %v", err)
	}
	if got := output.String(); got != "logged in to MCP server notes\n" {
		t.Fatalf("printMCPLogin output = %q, want %q", got, "logged in to MCP server notes\n")
	}
	reader, writer := io.Pipe()
	if closeErr := reader.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	defer writer.Close()
	err = printMCPLogin(writer, "notes")
	if !errors.Is(err, io.ErrClosedPipe) || !strings.Contains(err.Error(), "logged in to MCP server notes") || strings.Contains(err.Error(), io.ErrClosedPipe.Error()) {
		t.Fatalf("printMCPLogin to closed pipe: %v", err)
	}
}
