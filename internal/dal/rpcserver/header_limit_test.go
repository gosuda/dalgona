package rpcserver

import (
	json "encoding/json/v2"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func testHeader(it rpc.Item) (rpc.ItemHeader, error) {
	return itemHeader(it, nil, func(field itemField) (rpc.ContentReference, error) {
		return fieldReference(rpc.ContentSource{Kind: sourceLive, StreamID: "stream"}, "content-"+field.name, field)
	})
}

func TestMetadataStringAbove4096BytesBecomesAReference(t *testing.T) {
	command := rpc.Item{Type: rpc.KindCommand, ID: "c1", Command: "ls", Status: rpc.StatusCompleted}
	command.Cwd = strings.Repeat("d", 4096)
	header, err := testHeader(command)
	if err != nil {
		t.Fatalf("header with a 4096-byte cwd: %v", err)
	}
	if string(header.Metadata["cwd"]) != `"`+command.Cwd+`"` {
		t.Fatalf("a 4096-byte cwd left the metadata: %v", header.Contents)
	}
	command.Cwd = strings.Repeat("d", 4097)
	header, err = testHeader(command)
	if err != nil {
		t.Fatalf("header with a 4097-byte cwd: %v", err)
	}
	if _, ok := header.Metadata["cwd"]; ok {
		t.Fatal("a 4097-byte cwd stayed in the metadata")
	}
	if ref, ok := contentField(header, "cwd"); !ok || ref.Total != "4097" {
		t.Fatalf("cwd reference = %+v, want total 4097", ref)
	}
}

func TestHeaderWithMembersAtTheStringLimitStaysInside64KiB(t *testing.T) {
	near := strings.Repeat("s", 4096)
	header, err := testHeader(rpc.Item{Type: rpc.KindMCP, ID: "m1", Server: near, Tool: near, Arguments: []byte("{}"), Status: rpc.StatusInProgress})
	if err != nil {
		t.Fatalf("header with two 4096-byte members: %v", err)
	}
	if len(header.Metadata["server"]) != 4098 || len(header.Metadata["tool"]) != 4098 {
		t.Fatalf("members at the string limit left the metadata: %v", header.Contents)
	}
	encoded, err := json.Marshal(header)
	if err != nil || len(encoded) > 64<<10 {
		t.Fatalf("header encodes to %d bytes (%v), want at most 65536", len(encoded), err)
	}
}

func TestHeaderAbove64KiBFailsWithoutTruncation(t *testing.T) {
	images := make([]rpc.ItemImage, 0, 20)
	for range 20 {
		images = append(images, rpc.ItemImage{Type: "localImage", Path: strings.Repeat("p", 4000)})
	}
	header, err := testHeader(rpc.Item{Type: rpc.KindUser, ID: "u1", Text: "look", Images: images})
	if data, ok := rpc.ErrorDataOf(err); !ok || data.Kind != rpc.ErrorLimitExceeded {
		t.Fatalf("user header with 80000 bytes of image paths: %d metadata members, error %v, want limit_exceeded", len(header.Metadata), err)
	}
}
