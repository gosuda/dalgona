package runner

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

const (
	workspaceMethod         = "workspace/call"
	workspaceOpenMethod     = "workspace/open"
	workspaceCloseMethod    = "workspace/close"
	workspaceCheckMethod    = "workspace/check"
	rpcStaleRevision        = -32008
	rpcWorkspaceChanged     = -32012
	rpcWorkspaceUnsupported = -32013
)

var workspaceCodes = []struct {
	code int
	err  error
}{
	{-32003, ErrWorkspaceEscape},
	{-32004, ErrWorkspaceKind},
	{-32005, ErrWorkspaceExists},
	{-32006, ErrWorkspaceRoot},
	{-32007, ErrWorkspaceLimit},
	{-32009, ErrWorkspaceOffset},
	{-32010, ErrWorkspaceNotEmpty},
	{-32011, ErrWorkspaceRequest},
	{rpcWorkspaceChanged, ErrWorkspaceChanged},
	{rpcWorkspaceUnsupported, ErrWorkspaceUnsupported},
}

type workspaceRemoteError struct {
	kind error
	msg  string
}

func (e workspaceRemoteError) Error() string { return e.msg }

func (e workspaceRemoteError) Unwrap() error { return e.kind }

var _ Workspace = (*Remote)(nil)

var _ WorkspaceOpener = (*Remote)(nil)

var _ WorkspaceHandle = (*remoteWorkspaceHandle)(nil)

func (r *Remote) Workspace(ctx context.Context, req WorkspaceRequest) (WorkspaceResult, error) {
	params, err := encodeWorkspaceRequest(req)
	if err != nil {
		return WorkspaceResult{}, fmt.Errorf("runner: encode workspace request: %w", err)
	}
	raw, err := r.call(ctx, workspaceMethod, params)
	if err != nil {
		return WorkspaceResult{}, err
	}
	result, err := decodeWorkspaceResult(raw)
	if err != nil {
		return WorkspaceResult{}, fmt.Errorf("runner: decode workspace result: %w", err)
	}
	return result, nil
}

type workspaceOpenParams struct {
	Root string `json:"root"`
}

type workspaceOpened struct {
	Token string `json:"token"`
	Root  string `json:"root"`
}

type workspaceTokenParams struct {
	Token string `json:"token"`
}

type remoteWorkspaceHandle struct {
	remote  *Remote
	token   string
	display string
}

func (r *Remote) OpenWorkspace(ctx context.Context, cwd string) (WorkspaceHandle, error) {
	params, err := encodeWorkspaceOpen(workspaceOpenParams{Root: cwd})
	if err != nil {
		return nil, fmt.Errorf("runner: encode workspace open: %w", err)
	}
	raw, err := r.call(ctx, workspaceOpenMethod, params)
	if err != nil {
		if strings.Contains(err.Error(), "method not found") {
			return nil, ErrWorkspaceUnsupported
		}
		return nil, err
	}
	opened, err := decodeWorkspaceOpened(raw)
	if err != nil {
		return nil, fmt.Errorf("runner: decode workspace open: %w", err)
	}
	if opened.Token == "" {
		return nil, ErrWorkspaceUnsupported
	}
	return &remoteWorkspaceHandle{remote: r, token: opened.Token, display: opened.Root}, nil
}

func (h *remoteWorkspaceHandle) Workspace(ctx context.Context, req WorkspaceRequest) (WorkspaceResult, error) {
	req.Token = h.token
	req.Root = ""
	return h.remote.Workspace(ctx, req)
}

func (h *remoteWorkspaceHandle) DisplayRoot() string {
	return h.display
}

func (h *remoteWorkspaceHandle) VerifyExec(ctx context.Context) error {
	params, err := encodeWorkspaceToken(workspaceTokenParams{Token: h.token})
	if err != nil {
		return ErrWorkspaceChanged
	}
	if _, err := h.remote.call(ctx, workspaceCheckMethod, params); err != nil {
		return ErrWorkspaceChanged
	}
	return nil
}

func (h *remoteWorkspaceHandle) Close() error {
	params, err := encodeWorkspaceToken(workspaceTokenParams{Token: h.token})
	if err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _ = h.remote.call(ctx, workspaceCloseMethod, params)
	return nil
}

func rpcWorkspace(ctx context.Context, local *Local, params jsontext.Value) (jsontext.Value, error) {
	req, err := decodeWorkspaceRequest(params)
	if err != nil {
		return nil, errInvalidParams
	}
	var result WorkspaceResult
	if req.Token != "" {
		table, ok := pinTableFromContext(ctx)
		if !ok {
			return nil, workspaceStatus(ErrWorkspaceChanged)
		}
		result, err = callBoxPin(ctx, table, req.Token, req)
	} else {
		result, err = local.Workspace(ctx, req)
	}
	if err != nil {
		return nil, workspaceStatus(err)
	}
	return encodeWorkspaceResult(result)
}

func rpcWorkspaceOpen(ctx context.Context, _ *Local, params jsontext.Value) (jsontext.Value, error) {
	req, decodeErr := decodeWorkspaceOpen(params)
	if decodeErr != nil || req.Root == "" {
		return nil, errInvalidParams
	}
	table, ok := pinTableFromContext(ctx)
	if !ok {
		return nil, workspaceStatus(ErrWorkspaceUnsupported)
	}
	token, display, err := openBoxPin(ctx, table, req.Root)
	if err != nil {
		return nil, workspaceStatus(err)
	}
	return encodeWorkspaceOpened(workspaceOpened{Token: token, Root: display})
}

func rpcWorkspaceClose(ctx context.Context, _ *Local, params jsontext.Value) (jsontext.Value, error) {
	req, decodeErr := decodeWorkspaceToken(params)
	if decodeErr != nil || req.Token == "" {
		return nil, errInvalidParams
	}
	if table, ok := pinTableFromContext(ctx); ok {
		closeBoxPin(table, req.Token)
	}
	return emptyObject(), nil
}

func rpcWorkspaceCheck(ctx context.Context, _ *Local, params jsontext.Value) (jsontext.Value, error) {
	req, decodeErr := decodeWorkspaceToken(params)
	if decodeErr != nil || req.Token == "" {
		return nil, errInvalidParams
	}
	table, ok := pinTableFromContext(ctx)
	if !ok {
		return nil, workspaceStatus(ErrWorkspaceChanged)
	}
	if err := checkBoxPin(ctx, table, req.Token); err != nil {
		return nil, workspaceStatus(err)
	}
	return emptyObject(), nil
}

func workspaceStatus(err error) error {
	if stale, ok := errors.AsType[*StaleRevisionError](err); ok {
		return rpcStatusError{code: rpcStaleRevision, msg: stale.Current}
	}
	for _, known := range workspaceCodes {
		if errors.Is(err, known.err) {
			return rpcStatusError{code: known.code, msg: err.Error()}
		}
	}
	return err
}

func workspaceClientError(msg rpcMessage) error {
	if msg.errCode == rpcStaleRevision {
		return &StaleRevisionError{Current: msg.errMsg}
	}
	for _, known := range workspaceCodes {
		if msg.errCode == known.code {
			return workspaceRemoteError{kind: known.err, msg: msg.errMsg}
		}
	}
	return nil
}

func encodeWorkspaceOpen(req workspaceOpenParams) (jsontext.Value, error) {
	raw, err := encodeObject(func(enc *jsontext.Encoder) error { return writeString(enc, "root", req.Root) })
	return trimNL(raw), err
}

func encodeWorkspaceToken(req workspaceTokenParams) (jsontext.Value, error) {
	raw, err := encodeObject(func(enc *jsontext.Encoder) error { return writeString(enc, "token", req.Token) })
	return trimNL(raw), err
}

func encodeWorkspaceOpened(res workspaceOpened) (jsontext.Value, error) {
	o := newWorkspaceWriter()
	o.token(jsontext.BeginObject)
	o.str("token", res.Token)
	o.str("root", res.Root)
	o.token(jsontext.EndObject)
	return trimNL(o.buf.Bytes()), o.err
}

func encodeWorkspaceRequest(req WorkspaceRequest) (jsontext.Value, error) {
	o := newWorkspaceWriter()
	o.token(jsontext.BeginObject)
	o.str("op", string(req.Op))
	o.str("root", req.Root)
	o.optStr("token", req.Token)
	o.optStr("path", req.Path)
	o.optStr("to", req.To)
	o.optStr("staging", req.Staging)
	o.optStr("expectedRevision", req.Expected)
	if req.Offset != 0 {
		o.intField("offset", req.Offset)
	}
	if req.Limit != 0 {
		o.intField("limit", req.Limit)
	}
	if req.Data != nil {
		o.str("dataBase64", base64.StdEncoding.EncodeToString(req.Data))
	}
	if req.Recursive {
		o.boolField("recursive", true)
	}
	if req.Replace {
		o.boolField("replace", true)
	}
	o.token(jsontext.EndObject)
	return trimNL(o.buf.Bytes()), o.err
}

func encodeWorkspaceResult(res WorkspaceResult) (jsontext.Value, error) {
	o := newWorkspaceWriter()
	o.token(jsontext.BeginObject)
	o.str("root", res.Root)
	if res.Entry != (WorkspaceEntry{}) {
		o.token(jsontext.String("entry"))
		if err := writeWorkspaceEntry(o, res.Entry); err != nil {
			return nil, err
		}
	}
	if res.Entries != nil {
		o.token(jsontext.String("entries"))
		o.token(jsontext.BeginArray)
		for _, entry := range res.Entries {
			if err := writeWorkspaceEntry(o, entry); err != nil {
				return nil, err
			}
		}
		o.token(jsontext.EndArray)
	}
	o.optStr("revision", res.Revision)
	if res.Total != 0 {
		o.intField("total", res.Total)
	}
	if res.Data != nil {
		o.str("dataBase64", base64.StdEncoding.EncodeToString(res.Data))
	}
	o.optStr("staging", res.Staging)
	o.token(jsontext.EndObject)
	return trimNL(o.buf.Bytes()), o.err
}

func writeWorkspaceEntry(o *workspaceWriter, entry WorkspaceEntry) error {
	stamp, err := entry.ModTime.MarshalText()
	if err != nil {
		return err
	}
	o.token(jsontext.BeginObject)
	o.str("name", entry.Name)
	o.str("kind", entry.Kind)
	o.intField("size", entry.Size)
	o.str("modTime", string(stamp))
	o.str("revision", entry.Revision)
	o.boolField("readable", entry.Readable)
	o.boolField("writable", entry.Writable)
	o.token(jsontext.EndObject)
	return nil
}

func readWorkspaceObject(raw jsontext.Value, member func(string, *jsontext.Decoder) error) error {
	d := jsontext.NewDecoder(bytes.NewReader(raw))
	if err := readWorkspaceMembers(d, member); err != nil {
		return err
	}
	if _, err := d.ReadToken(); !errors.Is(err, io.EOF) {
		return errInvalidParams
	}
	return nil
}

func decodeWorkspaceOpen(raw jsontext.Value) (workspaceOpenParams, error) {
	var req workspaceOpenParams
	err := decodeWorkspaceString(raw, "root", &req.Root)
	return req, err
}

func decodeWorkspaceToken(raw jsontext.Value) (workspaceTokenParams, error) {
	var req workspaceTokenParams
	err := decodeWorkspaceString(raw, "token", &req.Token)
	return req, err
}

func decodeWorkspaceString(raw jsontext.Value, name string, dst *string) error {
	return readWorkspaceObject(raw, func(key string, d *jsontext.Decoder) error {
		if key != name {
			return skipValue(d)
		}
		var err error
		*dst, err = readRunnerString(d)
		return err
	})
}

func decodeWorkspaceOpened(raw jsontext.Value) (workspaceOpened, error) {
	var res workspaceOpened
	err := readWorkspaceObject(raw, func(key string, d *jsontext.Decoder) error {
		var err error
		switch key {
		case "token":
			res.Token, err = readRunnerString(d)
		case "root":
			res.Root, err = readRunnerString(d)
		default:
			return skipValue(d)
		}
		return err
	})
	return res, err
}

func decodeWorkspaceRequest(raw jsontext.Value) (WorkspaceRequest, error) {
	var req WorkspaceRequest
	err := readWorkspaceObject(raw, func(key string, d *jsontext.Decoder) error {
		var err error
		switch key {
		case "op":
			var op string
			op, err = readRunnerString(d)
			req.Op = WorkspaceOp(op)
		case "root":
			req.Root, err = readRunnerString(d)
		case "token":
			req.Token, err = readRunnerString(d)
		case "path":
			req.Path, err = readRunnerString(d)
		case "to":
			req.To, err = readRunnerString(d)
		case "staging":
			req.Staging, err = readRunnerString(d)
		case "expectedRevision":
			req.Expected, err = readRunnerString(d)
		default:
			return readWorkspaceOptions(&req, key, d)
		}
		return err
	})
	return req, err
}

func readWorkspaceOptions(req *WorkspaceRequest, key string, d *jsontext.Decoder) error {
	var err error
	switch key {
	case "offset":
		req.Offset, err = readWorkspaceInt(d)
	case "limit":
		req.Limit, err = readWorkspaceInt(d)
	case "recursive":
		req.Recursive, err = readWorkspaceBool(d)
	case "replace":
		req.Replace, err = readWorkspaceBool(d)
	case "dataBase64":
		req.Data, err = readWorkspaceData(d)
	default:
		return skipValue(d)
	}
	return err
}

func readWorkspaceInt(d *jsontext.Decoder) (int64, error) {
	tok, err := d.ReadToken()
	if err != nil || tok.Kind() == jsontext.KindNull {
		return 0, err
	}
	if tok.Kind() != jsontext.KindNumber {
		return 0, errInvalidParams
	}
	return strconv.ParseInt(tok.String(), 10, 64)
}

func readWorkspaceData(d *jsontext.Decoder) ([]byte, error) {
	if d.PeekKind() == jsontext.KindNull {
		return nil, skipValue(d)
	}
	text, err := readRunnerString(d)
	if err != nil {
		return nil, err
	}
	data, err := base64.StdEncoding.DecodeString(text)
	if err == nil && len(text) != base64.StdEncoding.EncodedLen(len(data)) {
		return nil, errInvalidParams
	}
	return data, err
}

func decodeWorkspaceResult(raw jsontext.Value) (WorkspaceResult, error) {
	var res WorkspaceResult
	err := readWorkspaceObject(raw, func(key string, d *jsontext.Decoder) error {
		var err error
		switch key {
		case "root":
			res.Root, err = readRunnerString(d)
		case "entry":
			err = readWorkspaceMembers(d, res.Entry.readMember)
		case "entries":
			res.Entries, err = readRunnerArray(d, readWorkspaceEntry)
		case "revision":
			res.Revision, err = readRunnerString(d)
		case "total":
			res.Total, err = readWorkspaceInt(d)
		case "dataBase64":
			res.Data, err = readWorkspaceData(d)
		case "staging":
			res.Staging, err = readRunnerString(d)
		default:
			return skipValue(d)
		}
		return err
	})
	return res, err
}

func readWorkspaceEntry(d *jsontext.Decoder) (WorkspaceEntry, error) {
	var entry WorkspaceEntry
	err := readWorkspaceMembers(d, entry.readMember)
	return entry, err
}

func readWorkspaceTime(d *jsontext.Decoder, stamp *time.Time) error {
	if d.PeekKind() == jsontext.KindNull {
		return skipValue(d)
	}
	text, err := readRunnerString(d)
	if err != nil {
		return err
	}
	if err := stamp.UnmarshalText([]byte(text)); err != nil {
		return err
	}
	if text[len("2006-01-02T1")] == ':' || text[len("2006-01-02T15:04:05")] == ',' {
		return errInvalidParams
	}
	if !strings.HasSuffix(text, "Z") {
		zone := text[len(text)-len("07:00"):]
		if zone[:2] >= "24" || zone[3:] >= "60" {
			return errInvalidParams
		}
	}
	return nil
}

func (entry *WorkspaceEntry) readMember(key string, d *jsontext.Decoder) error {
	var err error
	switch key {
	case "name":
		entry.Name, err = readRunnerString(d)
	case "kind":
		entry.Kind, err = readRunnerString(d)
	case "size":
		entry.Size, err = readWorkspaceInt(d)
	case "modTime":
		err = readWorkspaceTime(d, &entry.ModTime)
	case "revision":
		entry.Revision, err = readRunnerString(d)
	case "readable":
		entry.Readable, err = readWorkspaceBool(d)
	case "writable":
		entry.Writable, err = readWorkspaceBool(d)
	default:
		return skipValue(d)
	}
	return err
}

func readRunnerArray[T any](d *jsontext.Decoder, read func(*jsontext.Decoder) (T, error)) ([]T, error) {
	tok, err := d.ReadToken()
	if err != nil || tok.Kind() == jsontext.KindNull {
		return nil, err
	}
	if tok.Kind() != jsontext.KindBeginArray {
		return nil, errInvalidParams
	}
	items := []T{}
	for d.PeekKind() != jsontext.KindEndArray {
		item, readErr := read(d)
		if readErr != nil {
			return nil, readErr
		}
		items = append(items, item)
	}
	_, err = d.ReadToken()
	return items, err
}

func readRunnerString(d *jsontext.Decoder) (string, error) {
	tok, err := d.ReadToken()
	if err != nil || tok.Kind() == jsontext.KindNull {
		return "", err
	}
	if tok.Kind() != jsontext.KindString {
		return "", errInvalidParams
	}
	return tok.String(), nil
}

func readWorkspaceBool(d *jsontext.Decoder) (bool, error) {
	tok, err := d.ReadToken()
	if err != nil || tok.Kind() == jsontext.KindNull {
		return false, err
	}
	if tok.Kind() != jsontext.KindTrue && tok.Kind() != jsontext.KindFalse {
		return false, errInvalidParams
	}
	return tok.Bool(), nil
}

func readWorkspaceMembers(d *jsontext.Decoder, member func(string, *jsontext.Decoder) error) error {
	tok, err := d.ReadToken()
	if err != nil || tok.Kind() == jsontext.KindNull {
		return err
	}
	if tok.Kind() != jsontext.KindBeginObject {
		return errInvalidParams
	}
	for d.PeekKind() != jsontext.KindEndObject {
		key, keyErr := d.ReadToken()
		if keyErr != nil {
			return keyErr
		}
		if fieldErr := member(key.String(), d); fieldErr != nil {
			return fieldErr
		}
	}
	_, err = d.ReadToken()
	return err
}

type workspaceWriter struct {
	buf bytes.Buffer
	enc *jsontext.Encoder
	err error
}

func newWorkspaceWriter() *workspaceWriter {
	o := &workspaceWriter{}
	o.enc = jsontext.NewEncoder(&o.buf)
	return o
}

func (o *workspaceWriter) token(t jsontext.Token) {
	if o.err == nil {
		o.err = o.enc.WriteToken(t)
	}
}

func (o *workspaceWriter) str(name, value string) {
	if o.err == nil {
		o.err = writeString(o.enc, name, value)
	}
}

func (o *workspaceWriter) optStr(name, value string) {
	if value != "" {
		o.str(name, value)
	}
}

func (o *workspaceWriter) intField(name string, value int64) {
	if o.err == nil {
		o.err = writeInt(o.enc, name, value)
	}
}

func (o *workspaceWriter) boolField(name string, value bool) {
	if o.err == nil {
		o.err = writeBool(o.enc, name, value)
	}
}
