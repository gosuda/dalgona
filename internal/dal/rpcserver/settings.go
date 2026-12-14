package rpcserver

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/rpc"

	"github.com/gosuda/dalgona/internal/dal/config"
)

type settingEditParams struct {
	keyPath       string
	value         any
	mergeStrategy string
}

type batchWriteParams struct {
	edits           []settingEditParams
	filePath        *string
	expectedVersion *string
}

var wireSettingNames = map[string]string{
	"status_hide":         "statusHide",
	"edit_review.enabled": "editReview",
}

func (s *server) writeEdits(edits ...config.SettingEdit) error {
	ctx, cancel := context.WithTimeout(context.Background(), MetadataDeadline)
	defer cancel()
	_, err := s.writeConfigEdits(ctx, "", edits)
	return err
}

func (s *server) writeConfigEdits(ctx context.Context, expectedVersion string, edits []config.SettingEdit) (string, error) {
	scoped, release := rpc.RequestScope(ctx)
	defer release()
	check, err := s.effortCheck(scoped, edits)
	if err != nil {
		return "", err
	}
	version, err := s.host.WriteCheckedSettings(expectedVersion, check, edits...)
	if _, ok := errors.AsType[*rpc.RPCError](err); ok {
		return "", err
	}
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return "", settingsLookupError(err)
	case errors.Is(err, config.ErrSettingsChanged):
		return "", invalidRequest(err.Error())
	case err != nil:
		return "", invalidParams(err.Error())
	}
	return version, nil
}

func explicitEfforts(edits []config.SettingEdit) []string {
	var efforts []string
	for _, edit := range edits {
		effort, ok := edit.Value.(string)
		if ok && edit.Key == "reasoning" && effort != "" && effort != string(config.ReasoningAuto) {
			efforts = append(efforts, effort)
		}
	}
	return efforts
}

func (s *server) effortCheck(ctx context.Context, edits []config.SettingEdit) (func(string) error, error) {
	efforts := explicitEfforts(edits)
	if len(efforts) == 0 {
		return func(string) error { return ctx.Err() }, nil
	}
	models, err := s.host.Models(ctx)
	if ctx.Err() != nil {
		return nil, settingsLookupError(ctx.Err())
	}
	if err != nil {
		return nil, settingsLookupError(err)
	}
	return func(id string) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		for _, item := range models {
			if item.ID == id {
				return checkEfforts(item, efforts)
			}
		}
		return rpc.NativeKind(rpc.ErrorUnavailable)
	}, nil
}

func settingsLookupError(err error) error {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return rpc.NativeError(rpc.ErrorData{Kind: rpc.ErrorCancelled, Stage: deadlineStage})
	case errors.Is(err, context.Canceled):
		return rpc.NativeKind(rpc.ErrorCancelled)
	default:
		return rpc.NativeKind(rpc.ErrorUnavailable)
	}
}

func checkEfforts(item model.Model, efforts []string) error {
	for _, effort := range efforts {
		if err := agent.ValidateReasoningEffort(effort, item.Efforts); err != nil {
			return fmt.Errorf("unsupported reasoning effort: %s", effort)
		}
	}
	return nil
}

func (s *server) configBatchWrite(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	request, err := decodeBatchWrite(params)
	if err != nil {
		return nil, err
	}
	edits, err := request.settingEdits()
	if err != nil {
		return nil, err
	}
	if len(edits) == 0 {
		return nil, invalidParams("edits must not be empty")
	}
	cfg := s.host.Config()
	path := cfg.SettingsPath()
	if request.filePath != nil && *request.filePath != path {
		return nil, invalidParams("filePath must be " + path)
	}
	var expectedVersion string
	if request.expectedVersion != nil {
		expectedVersion = *request.expectedVersion
	}
	version, err := s.writeConfigEdits(ctx, expectedVersion, edits)
	if err != nil {
		return nil, err
	}
	return rpc.Marshal(rpc.ConfigWriteResponse{FilePath: path, Status: "ok", Version: version})
}

func decodeBatchWrite(params jsontext.Value) (batchWriteParams, error) {
	var request batchWriteParams
	err := decodeParams(params, func(name string, d *jsontext.Decoder) error {
		var err error
		switch name {
		case "edits":
			request.edits, err = readEditList(d)
		case "filePath":
			request.filePath, err = readBatchString(d)
		case "expectedVersion":
			request.expectedVersion, err = readBatchString(d)
		default:
			err = d.SkipValue()
		}
		return err
	})
	if err == nil && request.expectedVersion != nil && *request.expectedVersion == "" {
		return request, invalidRequest("expectedVersion must not be empty")
	}
	return request, err
}

func readBatchString(d *jsontext.Decoder) (*string, error) {
	value, err := rpc.ReadString(d)
	return &value, err
}

func readEditList(d *jsontext.Decoder) ([]settingEditParams, error) {
	var edits []settingEditParams
	err := rpc.ReadArray(d, func() error {
		edit, err := readEdit(d)
		edits = append(edits, edit)
		return err
	})
	return edits, err
}

func readEdit(d *jsontext.Decoder) (settingEditParams, error) {
	var edit settingEditParams
	err := rpc.ReadMembers(d, func(name string, d *jsontext.Decoder) error {
		var err error
		switch name {
		case "keyPath":
			edit.keyPath, err = rpc.ReadString(d)
		case "value":
			edit.value, err = readPlain(d)
		case "mergeStrategy":
			edit.mergeStrategy, err = rpc.ReadString(d)
		default:
			err = d.SkipValue()
		}
		return err
	})
	return edit, err
}

func (r batchWriteParams) settingEdits() ([]config.SettingEdit, error) {
	edits := make([]config.SettingEdit, 0, len(r.edits))
	for _, edit := range r.edits {
		if edit.mergeStrategy != "replace" && edit.mergeStrategy != "upsert" {
			return nil, invalidParams("unsupported mergeStrategy " + edit.mergeStrategy)
		}
		key, value, err := settingKey(edit.keyPath, edit.value)
		if err != nil {
			return nil, err
		}
		edits = append(edits, config.SettingEdit{Key: key, Value: value})
	}
	return edits, nil
}

func (s *server) settingsRead(context.Context, jsontext.Value) (jsontext.Value, error) {
	cfg, version, err := s.host.SettingsSnapshot()
	if err != nil {
		return nil, internalError(err)
	}
	response := rpc.SettingsReadResponse{
		Version:  version,
		Settings: make([]rpc.Setting, 0, len(config.InteractiveSettings)),
	}
	for _, spec := range config.InteractiveSettings {
		if !spec.Available(cfg.Product) {
			continue
		}
		response.Settings = append(response.Settings, rpc.Setting{
			Key: wireName(spec.Key), Value: cfg.Setting(spec.Key), Default: spec.Default, Options: spec.Options,
		})
	}
	return rpc.Marshal(response)
}

func wireName(key string) string {
	if name, ok := wireSettingNames[key]; ok {
		return name
	}
	return key
}
