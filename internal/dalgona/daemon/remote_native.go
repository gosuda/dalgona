package daemon

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/rpcserver"
	"github.com/gosuda/dalgona/internal/dalgona/battery"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/remote"
)

const (
	remoteOutputLimit   = 64 << 10
	remotePathLimit     = 1000
	remoteStatusDefault = 100
	remoteStatusMax     = 500
	remoteProgressGap   = 250 * time.Millisecond
)

func remoteExtensions(d *battery.Daemon) map[string]rpcserver.Extension {
	return map[string]rpcserver.Extension{
		rpc.MethodRemotePull:   remoteExtension(d, remotePull),
		rpc.MethodRemoteGC:     remoteExtension(d, remoteGC),
		rpc.MethodRemoteStatus: rpcserver.WithDeadline(rpcserver.MetadataDeadline, remoteExtension(d, nativeStatus)),
	}
}

func remoteExtension[P any](d *battery.Daemon, run func(context.Context, remote.Options, P) (jsontext.Value, error)) rpcserver.Extension {
	return func(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
		call, err := decodeNative[P](params)
		if err != nil {
			return nil, err
		}
		return run(ctx, d.Remote, call)
	}
}

func remotePull(ctx context.Context, opts remote.Options, call rpc.RemotePullParams) (jsontext.Value, error) {
	if rpcserver.NativeFeature(ctx, rpc.FeatureRunnerManagement) == 1 {
		return nativePull(ctx, opts, call)
	}
	return runCaptured(func(out remote.IO) int { return remote.PullMain(ctx, opts, []string{call.ThreadID}, out) })
}

func remoteGC(ctx context.Context, opts remote.Options, call rpc.RemoteGCParams) (jsontext.Value, error) {
	legacyConfirmed := call.Yes && call.PreviewRevision == ""
	if rpcserver.NativeFeature(ctx, rpc.FeatureRunnerManagement) == 1 && !legacyConfirmed {
		return nativeGC(ctx, opts, call)
	}
	opts.Confirm = func(string) (bool, error) { return call.Yes, nil }
	return runCaptured(func(out remote.IO) int { return remote.RunnerMain(ctx, opts, []string{"gc"}, out) })
}

func runCaptured(run func(remote.IO) int) (jsontext.Value, error) {
	var output bytes.Buffer
	code := run(remote.IO{Stdin: strings.NewReader(""), Stdout: &output, Stderr: &output})
	return rpc.Marshal(rpc.CommandResult{ExitCode: code, Output: output.String()})
}

func boundedOutput(output string) string {
	if len(output) <= remoteOutputLimit {
		return output
	}
	return strings.ToValidUTF8(output[:remoteOutputLimit], "")
}

func boundedPaths(paths []string) ([]string, bool) {
	if paths == nil {
		return []string{}, false
	}
	return paths[:min(len(paths), remotePathLimit)], len(paths) > remotePathLimit
}

func progressSink(ctx context.Context, operationID string) remote.Progress {
	if operationID == "" {
		return nil
	}
	var last time.Time
	return func(phase client.ProgressPhase, completed uint64, total *uint64) {
		if wait := remoteProgressGap - time.Since(last); !last.IsZero() && wait > 0 {
			select {
			case <-time.After(wait):
			case <-ctx.Done():
				return
			}
		}
		last = time.Now()
		step := rpc.RemoteProgressNotification{OperationID: operationID, Phase: string(phase), Completed: rpc.FormatDecimal(completed)}
		if total != nil {
			step.Total = rpc.FormatDecimal(*total)
		}
		params, err := json.Marshal(step)
		if err == nil {
			_ = rpcserver.Notify(ctx, rpc.MethodRemoteProgress, params)
		}
	}
}

func nativePull(ctx context.Context, opts remote.Options, call rpc.RemotePullParams) (jsontext.Value, error) {
	pulled, outcome := remote.NativePull(ctx, opts, call.ThreadID, progressSink(ctx, call.OperationID))
	changed, changedCut := boundedPaths(pulled.ChangedPaths)
	conflicts, conflictCut := boundedPaths(pulled.ConflictPaths)
	return json.Marshal(rpc.RemotePullResult{
		ExitCode: outcome.ExitCode, Output: boundedOutput(outcome.Output), ChangedPaths: changed, ConflictPaths: conflicts,
		BindingRevision: pulled.BindingRevision, Truncated: changedCut || conflictCut,
	})
}

func nativeGC(ctx context.Context, opts remote.Options, call rpc.RemoteGCParams) (jsontext.Value, error) {
	collected, outcome, err := remote.NativeGC(ctx, opts, call.Yes, call.PreviewRevision)
	if err != nil {
		return nil, rpc.NativeError(rpc.ErrorData{Kind: rpc.ErrorStaleRevision, CurrentRevision: collected.PreviewRevision})
	}
	result := rpc.RemoteGCResult{
		ExitCode: outcome.ExitCode, Output: boundedOutput(outcome.Output), PreviewRevision: collected.PreviewRevision,
		Candidates: []rpc.RemoteGCCandidate{}, Destroyed: []string{}, Failures: []rpc.RemoteGCFailure{},
	}
	for _, box := range collected.Candidates[:min(len(collected.Candidates), remotePathLimit)] {
		result.Candidates = append(result.Candidates, rpc.RemoteGCCandidate{BoxID: box.ID, Service: box.Service, ThreadIDs: box.Threads, Reason: "every bound thread is archived"})
	}
	for _, box := range collected.Destroyed[:min(len(collected.Destroyed), remotePathLimit)] {
		result.Destroyed = append(result.Destroyed, box.ID)
	}
	for _, failure := range collected.Failures[:min(len(collected.Failures), remotePathLimit)] {
		result.Failures = append(result.Failures, rpc.RemoteGCFailure{BoxID: failure.BoxID, Kind: failure.Kind})
	}
	result.Truncated = len(collected.Candidates) > remotePathLimit || len(collected.Destroyed) > remotePathLimit || len(collected.Failures) > remotePathLimit
	return json.Marshal(result)
}

func nativeStatus(ctx context.Context, opts remote.Options, call rpc.RemoteStatusParams) (jsontext.Value, error) {
	limit := call.Limit
	if limit == 0 {
		limit = remoteStatusDefault
	}
	if limit < 0 || limit > remoteStatusMax {
		return nil, rpc.NativeKind(rpc.ErrorInvalidParams)
	}
	status, err := remote.NewBinder(opts).Status(ctx, call.ThreadID)
	if err != nil {
		return nil, statusError(err)
	}
	offset, err := statusOffset(call.Cursor, status.LedgerRevision)
	if err != nil {
		return nil, err
	}
	return json.Marshal(statusPage(status, offset, limit))
}

func statusError(err error) error {
	if errors.Is(err, remote.ErrUnknownThread) {
		return rpc.NativeKind(rpc.ErrorNotFound)
	}
	return rpc.NativeKind(rpc.ErrorUnavailable)
}

func statusOffset(cursor, revision string) (int, error) {
	if cursor == "" {
		return 0, nil
	}
	position, cursorRevision, ok := strings.Cut(cursor, ".")
	offset, err := strconv.Atoi(position)
	if !ok || err != nil || offset < 0 {
		return 0, rpc.NativeKind(rpc.ErrorInvalidParams)
	}
	if cursorRevision != revision {
		return 0, rpc.NativeError(rpc.ErrorData{Kind: rpc.ErrorStaleRevision, CurrentRevision: revision})
	}
	return offset, nil
}

func statusPage(status remote.Status, offset, limit int) rpc.RemoteStatusResult {
	page := rpc.RemoteStatusResult{Runners: []rpc.RemoteRunner{}, Bindings: []rpc.RemoteBinding{}, LedgerRevision: status.LedgerRevision}
	end := min(offset+limit, len(status.Runners)+len(status.Bindings))
	for index := offset; index < end; index++ {
		if index < len(status.Runners) {
			r := status.Runners[index]
			page.Runners = append(page.Runners, rpc.RemoteRunner{Name: r.Name, Service: r.Service, Available: r.Available, Capabilities: r.Capabilities})
			continue
		}
		b := status.Bindings[index-len(status.Runners)]
		page.Bindings = append(page.Bindings, rpc.RemoteBinding{
			ThreadID: b.ThreadID, RunnerID: b.RunnerID, BoxID: b.BoxID, SharedThreadIDs: append([]string{}, b.SharedThreadIDs...),
			State: b.State, BindingRevision: b.BindingRevision,
		})
	}
	if end < len(status.Runners)+len(status.Bindings) {
		page.NextCursor = strconv.Itoa(end) + "." + status.LedgerRevision
	}
	return page
}
