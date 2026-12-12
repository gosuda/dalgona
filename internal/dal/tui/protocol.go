package tui

import (
	"bytes"
	"cmp"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func decodeParams[T any](params jsontext.Value) (T, error) {
	var out T
	if err := json.Unmarshal(params, &out); err != nil {
		return out, fmt.Errorf("decode params: %w", err)
	}
	return out, nil
}

func decodeTopologyUpdated(params jsontext.Value) (rpc.TopologyUpdatedNotification, error) {
	return decodeParams[rpc.TopologyUpdatedNotification](params)
}

func newNotification(method string, params jsontext.Value) notificationMsg {
	msg := notificationMsg{method: method, params: params.Clone(), threadID: notifyThreadID(params)}
	if method == "item/completed" {
		msg.completed = decodeCompletion(params)
	}
	return msg
}

func decodeCompletion(params jsontext.Value) *itemCompletion {
	event, err := decodeParams[rpc.ItemCompletedNotification](params)
	if err != nil {
		return &itemCompletion{err: err}
	}
	return &itemCompletion{event: event, final: sanitizeItem(event.Item)}
}

func notifyThreadID(params jsontext.Value) string {
	var top, nested string
	decoder := jsontext.NewDecoder(bytes.NewReader(params))
	err := rpc.ReadMembers(decoder, func(name string, d *jsontext.Decoder) (err error) {
		switch name {
		case "threadId":
			top, err = rpc.ReadString(d)
		case "thread":
			err = rpc.ReadMembers(d, func(name string, d *jsontext.Decoder) (err error) {
				if name != "id" {
					return d.SkipValue()
				}
				nested, err = rpc.ReadString(d)
				return err
			})
		default:
			err = d.SkipValue()
		}
		return err
	})
	if err != nil {
		return ""
	}
	if _, err := decoder.ReadToken(); !errors.Is(err, io.EOF) {
		return ""
	}
	return cmp.Or(top, nested)
}

type deltaDecoder struct {
	reader   bytes.Reader
	decoder  jsontext.Decoder
	threadID string
	turnID   string
	itemID   string
	text     []byte
}

func (d *deltaDecoder) decode(params jsontext.Value) error {
	d.reader.Reset(params)
	d.decoder.Reset(&d.reader)
	d.threadID, d.turnID, d.itemID, d.text = "", "", "", d.text[:0]
	if err := d.expect('{'); err != nil {
		return err
	}
	for d.decoder.PeekKind() == '"' {
		token, err := d.decoder.ReadToken()
		if err != nil {
			return fmt.Errorf("decode delta field: %w", err)
		}
		field := token.String()
		if err := d.readField(field); err != nil {
			return fmt.Errorf("decode delta %s: %w", field, err)
		}
	}
	return d.expect('}')
}

func (d *deltaDecoder) readField(field string) error {
	var err error
	switch field {
	case "threadId":
		d.threadID, err = d.readString()
	case "itemId":
		d.itemID, err = d.readString()
	case "turnId":
		d.turnID, err = d.readString()
	case "delta":
		err = d.readDelta()
	default:
		err = d.decoder.SkipValue()
	}
	return err
}

func (d *deltaDecoder) expect(kind jsontext.Kind) error {
	token, err := d.decoder.ReadToken()
	if err != nil {
		return fmt.Errorf("decode delta: %w", err)
	}
	if token.Kind() != kind {
		return fmt.Errorf("decode delta: expected %s, got %s", kind, token.Kind())
	}
	return nil
}

func (d *deltaDecoder) readString() (string, error) {
	token, err := d.decoder.ReadToken()
	if err != nil {
		return "", err
	}
	if token.Kind() != '"' {
		return "", fmt.Errorf("expected string, got %s", token.Kind())
	}
	return token.String(), nil
}

func (d *deltaDecoder) readDelta() error {
	value, err := d.decoder.ReadValue()
	if err != nil {
		return err
	}
	if value.Kind() != '"' {
		return fmt.Errorf("expected string, got %s", value.Kind())
	}
	d.text, err = jsontext.AppendUnquote(d.text, value)
	return err
}

func decodeApproval(method string, params jsontext.Value) (approval, error) {
	switch method {
	case "item/commandExecution/requestApproval":
		request, err := decodeParams[rpc.CommandExecutionRequestApprovalParams](params)
		return approval{
			method: method, threadID: request.ThreadID, turnID: request.TurnID, itemID: request.ItemID,
			command: request.Command, cwd: request.Cwd, reason: request.Reason, escalated: request.Escalated,
		}, err
	case "item/fileChange/requestApproval":
		request, err := decodeParams[rpc.FileChangeRequestApprovalParams](params)
		return approval{method: method, threadID: request.ThreadID, turnID: request.TurnID, itemID: request.ItemID, reason: request.Reason}, err
	default:
		return approval{}, fmt.Errorf("unsupported server request %s", method)
	}
}
