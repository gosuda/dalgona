package daemon

import (
	"context"
	"encoding/json/jsontext"
	"errors"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/rpcserver"
	"github.com/gosuda/dalgona/internal/dalgona/orchestrate"
)

type mailSurface struct {
	postbox func() *orchestrate.Postbox
}

type mailChange struct {
	threadID  string
	runOnMail *bool
}

func mailExtensions(postboxes func() *orchestrate.Postbox) map[string]rpcserver.Extension {
	surface := mailSurface{postbox: postboxes}
	return map[string]rpcserver.Extension{
		rpc.MethodMailStatus: rpcserver.WithDeadline(rpcserver.MetadataDeadline, surface.status),
		rpc.MethodMailSet:    surface.set,
	}
}

func (m mailSurface) status(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	change, err := decodeMailChange(params)
	if err != nil {
		return nil, err
	}
	service, err := m.service()
	if err != nil {
		return nil, err
	}
	return m.read(ctx, service, change.threadID)
}

func (m mailSurface) set(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	change, err := decodeMailChange(params)
	if err != nil {
		return nil, err
	}
	if change.runOnMail == nil {
		return nil, nativeFailure(rpc.ErrorInvalidParams, "runOnMail is required")
	}
	service, err := m.service()
	if err != nil {
		return nil, err
	}
	if err := service.SetRunOnMail(ctx, change.threadID, *change.runOnMail); err != nil {
		return nil, mailFailure(err)
	}
	return m.read(ctx, service, change.threadID)
}

func (m mailSurface) service() (*orchestrate.Postbox, error) {
	service := m.postbox()
	if service == nil {
		return nil, nativeFailure(rpc.ErrorUnavailable, "mail is unavailable: the postbox is not running")
	}
	return service, nil
}

func (mailSurface) read(ctx context.Context, service *orchestrate.Postbox, threadID string) (jsontext.Value, error) {
	status, err := service.Status(ctx, threadID)
	if err != nil {
		return nil, mailFailure(err)
	}
	return rpc.Marshal(rpc.MailStatus{
		RunOnMail: status.RunOnMail, Pending: status.Pending, AutoTurns: status.AutoTurns, HeldReason: status.HeldReason,
	})
}

func decodeMailChange(params jsontext.Value) (mailChange, error) {
	var change mailChange
	err := decodeMembers(params, func(name string, d *jsontext.Decoder) error {
		switch name {
		case "threadId":
			value, readErr := rpc.ReadString(d)
			change.threadID = value
			return readErr
		case "runOnMail":
			value, readErr := rpc.ReadBool(d)
			change.runOnMail = &value
			return readErr
		default:
			return d.SkipValue()
		}
	})
	if err != nil || change.threadID == "" {
		return change, nativeFailure(rpc.ErrorInvalidParams, "threadId is required")
	}
	return change, nil
}

func mailFailure(err error) error {
	if errors.Is(err, orchestrate.ErrNoMailbox) {
		return nativeFailure(rpc.ErrorNotFound, err.Error())
	}
	return err
}
