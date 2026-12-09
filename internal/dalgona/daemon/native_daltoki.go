package daemon

import (
	"context"
	"encoding/json/jsontext"
	"errors"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/rpcserver"
	"github.com/gosuda/dalgona/internal/dalgona/daltoki"
)

const (
	daltokiDraftLimit = 100
	decisionApprove   = "approve"
	decisionReject    = "reject"
)

type daltokiSurface struct {
	service *daltoki.Service
}

type draftChange struct {
	id       string
	revision string
	decision string
	title    string
	body     string
}

func registerDaltoki(service *daltoki.Service, extensions, operations map[string]rpcserver.Extension) {
	surface := daltokiSurface{service: service}
	extensions[rpc.MethodDaltokiRead] = surface.read
	operations[rpc.MethodDaltokiDecide] = surface.decide
	operations[rpc.MethodDaltokiEdit] = surface.edit
	operations[rpc.MethodDaltokiResume] = surface.resume
}

func openDraft(draft daltoki.Draft) bool {
	return draft.State != daltoki.DraftPosted && draft.State != daltoki.DraftRejected
}

func (d daltokiSurface) read(context.Context, jsontext.Value) (jsontext.Value, error) {
	if d.service == nil {
		return rpc.Marshal(rpc.DaltokiReadResult{})
	}
	status := d.service.Status()
	var open []daltoki.Draft
	for _, draft := range d.service.Drafts() {
		if openDraft(draft) {
			open = append(open, draft)
		}
	}
	limit := min(len(open), daltokiDraftLimit)
	drafts := make([]rpc.DaltokiDraft, 0, limit)
	for _, draft := range open[:limit] {
		drafts = append(drafts, daltokiDraftView(draft))
	}
	return rpc.Marshal(rpc.DaltokiReadResult{
		Enabled:           status.Enabled,
		Running:           status.Running,
		PublicationPaused: status.PublicationPaused,
		LastError:         status.LastError,
		OpenDrafts:        len(open),
		Drafts:            drafts,
	})
}

func decodeDraftChange(params jsontext.Value) (draftChange, error) {
	var change draftChange
	err := decodeMembers(params, change.readField)
	if err != nil || change.id == "" || change.revision == "" {
		return change, rpc.NativeKind(rpc.ErrorInvalidParams)
	}
	return change, nil
}

func (c *draftChange) readField(name string, d *jsontext.Decoder) error {
	var target *string
	switch name {
	case "draftId":
		target = &c.id
	case "expectedRevision":
		target = &c.revision
	case "decision":
		target = &c.decision
	case "title":
		target = &c.title
	case "body":
		target = &c.body
	default:
		return d.SkipValue()
	}
	value, readErr := rpc.ReadString(d)
	*target = value
	return readErr
}

func (d daltokiSurface) decide(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	change, err := decodeDraftChange(params)
	if err != nil {
		return nil, err
	}
	if change.decision != decisionApprove && change.decision != decisionReject {
		return nil, rpc.NativeKind(rpc.ErrorInvalidParams)
	}
	if d.service == nil {
		return nil, rpc.NativeKind(rpc.ErrorUnavailable)
	}
	if err := d.service.DecideDraft(ctx, change.id, change.revision, change.decision == decisionApprove); err != nil {
		return nil, daltokiError(err)
	}
	return d.draft(change.id)
}

func (d daltokiSurface) edit(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	change, err := decodeDraftChange(params)
	if err != nil {
		return nil, err
	}
	if d.service == nil {
		return nil, rpc.NativeKind(rpc.ErrorUnavailable)
	}
	if err := d.service.EditDraft(ctx, change.id, change.revision, change.title, change.body); err != nil {
		return nil, daltokiError(err)
	}
	return d.draft(change.id)
}

func (d daltokiSurface) resume(ctx context.Context, _ jsontext.Value) (jsontext.Value, error) {
	if d.service == nil {
		return nil, rpc.NativeKind(rpc.ErrorUnavailable)
	}
	if err := d.service.Resume(ctx); err != nil {
		return nil, daltokiError(err)
	}
	return rpc.Marshal(rpc.DaltokiResumeResult{PublicationPaused: false})
}

func (d daltokiSurface) draft(id string) (jsontext.Value, error) {
	for _, draft := range d.service.Drafts() {
		if draft.ID == id {
			return rpc.Marshal(daltokiDraftView(draft))
		}
	}
	return nil, rpc.NativeKind(rpc.ErrorNotFound)
}

func daltokiDraftView(draft daltoki.Draft) rpc.DaltokiDraft {
	return rpc.DaltokiDraft{
		ID:         draft.ID,
		JobID:      draft.JobID,
		Kind:       string(draft.Kind),
		Repository: draft.Repository.Owner + "/" + draft.Repository.Name,
		Issue:      draft.Issue,
		Title:      draft.Title,
		Body:       draft.Body,
		Head:       draft.Head,
		Base:       draft.Base,
		State:      string(draft.State),
		Reason:     draft.Reason,
		URL:        draft.URL,
		Revision:   draft.Revision(),
	}
}

func daltokiError(err error) error {
	if stale, ok := errors.AsType[*daltoki.StaleDraftError](err); ok {
		return rpc.NativeError(rpc.ErrorData{Kind: rpc.ErrorStaleRevision, CurrentRevision: stale.Current})
	}
	switch {
	case errors.Is(err, daltoki.ErrUnknownDraft):
		return rpc.NativeKind(rpc.ErrorNotFound)
	case errors.Is(err, daltoki.ErrDraftState), errors.Is(err, daltoki.ErrEmptyDraft):
		return rpc.NativeKind(rpc.ErrorInvalidParams)
	case errors.Is(err, daltoki.ErrServiceDisabled), errors.Is(err, daltoki.ErrServiceStopped):
		return rpc.NativeKind(rpc.ErrorUnavailable)
	}
	return err
}
