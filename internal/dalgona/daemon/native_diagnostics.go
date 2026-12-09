package daemon

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"net"
	"time"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/rpcserver"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/doctor"
)

const (
	diagnosticRowLimit  = 1000
	diagnosticByteLimit = 1 << 20
)

func diagnosticsExtensions(home string) map[string]rpcserver.Extension {
	run := func(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
		online, err := decodeDiagnosticsRun(params)
		if err != nil {
			return nil, err
		}
		rows := doctor.Diagnose(ctx, doctor.Env{
			Home:   home,
			Dial:   func(context.Context) (net.Conn, error) { return client.DialHome(home) },
			Own:    config.Build(),
			Now:    time.Now,
			Online: online,
		})
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return encodeDiagnostics(rows)
	}
	return map[string]rpcserver.Extension{rpc.MethodDiagnosticsRun: rpcserver.WithDeadline(rpcserver.PageDeadline, run)}
}

func decodeDiagnosticsRun(params jsontext.Value) (bool, error) {
	var online *bool
	err := decodeMembers(params, func(name string, d *jsontext.Decoder) error {
		if name != "online" {
			return d.SkipValue()
		}
		value, readErr := rpc.ReadBool(d)
		online = &value
		return readErr
	})
	if err != nil || online == nil {
		return false, rpc.NativeKind(rpc.ErrorInvalidParams)
	}
	return *online, nil
}

func decodeMembers(params jsontext.Value, member rpc.MemberFunc) error {
	if len(params) == 0 {
		return nil
	}
	return rpc.ReadMembers(jsontext.NewDecoder(bytes.NewReader(params)), member)
}

func encodeDiagnostics(rows []doctor.Row) (jsontext.Value, error) {
	if len(rows) > diagnosticRowLimit {
		return nil, rpc.NativeKind(rpc.ErrorLimitExceeded)
	}
	wireRows := make([]rpc.DiagnosticRow, 0, len(rows))
	for _, row := range rows {
		wireRows = append(wireRows, rpc.DiagnosticRow{Status: row.Status, Check: row.Check, Detail: row.Detail})
	}
	encoded, err := rpc.Marshal(rpc.DiagnosticsRunResult{Rows: wireRows, ExitCode: doctor.ExitCode(rows)})
	if err != nil {
		return nil, err
	}
	if len(encoded) > diagnosticByteLimit {
		return nil, rpc.NativeKind(rpc.ErrorLimitExceeded)
	}
	return encoded, nil
}
