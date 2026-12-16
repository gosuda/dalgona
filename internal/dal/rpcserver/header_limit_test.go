package rpcserver

import (
	json "encoding/json/v2"
	"strconv"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func testHeader(it rpc.Item) (rpc.ItemHeader, error) {
	return (&server{}).itemHeader(it, nil, func(field itemField) (rpc.ContentReference, error) {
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

func userImageHeader(t *testing.T, images ...rpc.ItemImage) rpc.ItemHeader {
	t.Helper()
	header, err := testHeader(rpc.Item{Type: rpc.KindUser, ID: "u1", Text: "look", Images: images})
	if err != nil {
		t.Fatalf("user header with %d images: %v", len(images), err)
	}
	return header
}

func TestUserImageEntriesAbove4096BytesBecomeAJSONReference(t *testing.T) {
	overhead := len(userImageHeader(t, rpc.ItemImage{Type: "localImage", Path: "p"}).Metadata["content"]) - 1
	at := userImageHeader(t, rpc.ItemImage{Type: "localImage", Path: strings.Repeat("p", 4096-overhead)})
	if len(at.Metadata["content"]) != 4096 {
		t.Fatalf("image entries of %d bytes, want 4096 bytes in the metadata", len(at.Metadata["content"]))
	}
	if ref, ok := contentField(at, "content"); ok {
		t.Fatalf("image entries of 4096 bytes became the reference %+v", ref)
	}
	over := userImageHeader(t, rpc.ItemImage{Type: "localImage", Path: strings.Repeat("p", 4097-overhead)})
	if _, ok := over.Metadata["content"]; ok {
		t.Fatal("image entries of 4097 bytes stayed in the metadata")
	}
	if ref, ok := contentField(over, "content"); !ok || ref.Total != "4097" || ref.Encoding != "json" {
		t.Fatalf("image entries reference = %+v, want a json reference of 4097 bytes", ref)
	}
	if ref, ok := contentField(over, "text"); !ok || ref.Total != "4" {
		t.Fatalf("text reference = %+v, want the 4-byte text", ref)
	}
}

func TestUserHeaderWithLargeImageEntriesStaysInside64KiB(t *testing.T) {
	images := make([]rpc.ItemImage, 0, 20)
	for range 20 {
		images = append(images, rpc.ItemImage{Type: "localImage", Path: strings.Repeat("p", 4000)})
	}
	header := userImageHeader(t, images...)
	ref, ok := contentField(header, "content")
	if !ok {
		t.Fatalf("user header with 80000 bytes of image paths has no content reference: %v", header.Contents)
	}
	if total, err := strconv.Atoi(ref.Total); err != nil || total < 80000 {
		t.Fatalf("image entries reference total %q, want at least 80000 bytes", ref.Total)
	}
	encoded, err := json.Marshal(header)
	if err != nil || len(encoded) > 64<<10 {
		t.Fatalf("header encodes to %d bytes (%v), want at most 65536", len(encoded), err)
	}
}
