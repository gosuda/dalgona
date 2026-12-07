package rpcserver

import (
	"strconv"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func pendingHeaders(count int) []rpc.PendingRequest {
	requests := make([]rpc.PendingRequest, 0, count)
	for i := range count {
		requests = append(requests, rpc.PendingRequest{RequestID: strconv.Itoa(i), Method: "m", Details: rpc.ContentSummary{Total: "0", Digest: "d"}})
	}
	return requests
}

func TestPendingRequestsHoldAtMost64Headers(t *testing.T) {
	if err := checkPending(pendingHeaders(64)); err != nil {
		t.Fatalf("64 pending headers: %v, want accepted", err)
	}
	refusedWith(t, checkPending(pendingHeaders(65)), rpc.ErrorLimitExceeded)
}

func TestPendingRequestsHoldAtMost256KiB(t *testing.T) {
	header := func(idLength int) []rpc.PendingRequest {
		return []rpc.PendingRequest{{RequestID: strings.Repeat("r", idLength), Method: "m", Details: rpc.ContentSummary{Total: "0", Digest: "d"}}}
	}
	if err := checkPending(header(262076)); err != nil {
		t.Fatalf("pending headers of exactly 262144 encoded bytes: %v, want accepted", err)
	}
	refusedWith(t, checkPending(header(262077)), rpc.ErrorLimitExceeded)
}
