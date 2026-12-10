package diagram

import (
	"bytes"
	"encoding/binary"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"math"
)

const maxWireFrame = 16 << 20

type wireRequest struct {
	Kind      string
	Source    string
	MaxCols   int
	MaxRows   int
	Dark      bool
	Palette   string
	Proto     string
	WantImage bool
	KittyID   uint32
}

func writeFrame(w io.Writer, payload []byte) error {
	n := len(payload)
	if n < 0 || n > maxWireFrame {
		return fmt.Errorf("worker frame %d exceeds limit %d", n, maxWireFrame)
	}
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(n))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	_, err := w.Write(payload)
	return err
}

func readFrame(r io.Reader) ([]byte, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	size := int(binary.BigEndian.Uint32(hdr[:]))
	if size == 0 || size > maxWireFrame {
		return nil, fmt.Errorf("worker frame size %d out of range", size)
	}
	buf := make([]byte, size)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

func encodeWireRequest(req wireRequest) ([]byte, error) {
	var buf bytes.Buffer
	enc := jsontext.NewEncoder(&buf)
	steps := []func() error{
		func() error { return writeObjectStart(enc) },
		func() error { return writeStringField(enc, "kind", req.Kind) },
		func() error { return writeStringField(enc, "source", req.Source) },
		func() error { return writeIntField(enc, "maxCols", int64(req.MaxCols)) },
		func() error { return writeIntField(enc, "maxRows", int64(req.MaxRows)) },
		func() error { return writeBoolField(enc, "dark", req.Dark) },
		func() error { return writeStringField(enc, "palette", req.Palette) },
		func() error { return writeStringField(enc, "proto", req.Proto) },
		func() error { return writeBoolField(enc, "wantImage", req.WantImage) },
		func() error { return writeUintField(enc, "kittyId", uint64(req.KittyID)) },
		func() error { return enc.WriteToken(jsontext.EndObject) },
	}
	for _, step := range steps {
		if err := step(); err != nil {
			return nil, err
		}
	}
	return buf.Bytes(), nil
}

func decodeWireRequest(data []byte) (wireRequest, error) {
	dec := jsontext.NewDecoder(bytes.NewReader(data))
	if err := expectObjectStart(dec); err != nil {
		return wireRequest{}, err
	}
	var req wireRequest
	for dec.PeekKind() != '}' {
		key, err := readKey(dec)
		if err != nil {
			return wireRequest{}, err
		}
		if err := assignRequestField(dec, key, &req); err != nil {
			return wireRequest{}, err
		}
	}
	if _, err := dec.ReadToken(); err != nil {
		return wireRequest{}, err
	}
	return req, nil
}

func assignRequestField(dec *jsontext.Decoder, key string, req *wireRequest) error {
	switch key {
	case "kind":
		return readString(dec, &req.Kind)
	case "source":
		return readString(dec, &req.Source)
	case "maxCols":
		return readInt(dec, &req.MaxCols)
	case "maxRows":
		return readInt(dec, &req.MaxRows)
	default:
		return assignRequestMeta(dec, key, req)
	}
}

func assignRequestMeta(dec *jsontext.Decoder, key string, req *wireRequest) error {
	switch key {
	case "dark":
		return readBool(dec, &req.Dark)
	case "palette":
		return readString(dec, &req.Palette)
	case "proto":
		return readString(dec, &req.Proto)
	case "wantImage":
		return readBool(dec, &req.WantImage)
	case "kittyId":
		return readUint32(dec, &req.KittyID)
	}
	return dec.SkipValue()
}

func encodeWireResult(res Result) ([]byte, error) {
	var buf bytes.Buffer
	enc := jsontext.NewEncoder(&buf)
	if err := writeObjectStart(enc); err != nil {
		return nil, err
	}
	if err := writeResultScalars(enc, res); err != nil {
		return nil, err
	}
	if err := writeStringSliceField(enc, "imageLines", res.ImageLines); err != nil {
		return nil, err
	}
	if err := enc.WriteToken(jsontext.EndObject); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func writeResultScalars(enc *jsontext.Encoder, res Result) error {
	fields := []func() error{
		func() error { return writeStringField(enc, "boxArt", res.BoxArt) },
		func() error { return writeStringField(enc, "boxErr", res.BoxErr) },
		func() error { return writeStringField(enc, "kittyUpload", res.KittyUpload) },
		func() error { return writeIntField(enc, "imageCols", int64(res.ImageCols)) },
		func() error { return writeIntField(enc, "imageRows", int64(res.ImageRows)) },
		func() error { return writeUintField(enc, "kittyId", uint64(res.KittyID)) },
		func() error { return writeStringField(enc, "imageErr", res.ImageErr) },
	}
	for _, fn := range fields {
		if err := fn(); err != nil {
			return err
		}
	}
	return nil
}

func decodeWireResult(data []byte) (Result, error) {
	dec := jsontext.NewDecoder(bytes.NewReader(data))
	if err := expectObjectStart(dec); err != nil {
		return Result{}, err
	}
	var res Result
	for dec.PeekKind() != '}' {
		key, err := readKey(dec)
		if err != nil {
			return Result{}, err
		}
		if err := assignResultField(dec, key, &res); err != nil {
			return Result{}, err
		}
	}
	if _, err := dec.ReadToken(); err != nil {
		return Result{}, err
	}
	return res, nil
}

func assignResultField(dec *jsontext.Decoder, key string, res *Result) error {
	switch key {
	case "boxArt":
		return readString(dec, &res.BoxArt)
	case "boxErr":
		return readString(dec, &res.BoxErr)
	case "kittyUpload":
		return readString(dec, &res.KittyUpload)
	case "imageLines":
		return readStringSlice(dec, &res.ImageLines)
	case "imageCols":
		return readInt(dec, &res.ImageCols)
	case "imageRows":
		return readInt(dec, &res.ImageRows)
	case "kittyId":
		return readUint32(dec, &res.KittyID)
	case "imageErr":
		return readString(dec, &res.ImageErr)
	}
	return dec.SkipValue()
}

func writeObjectStart(enc *jsontext.Encoder) error {
	return enc.WriteToken(jsontext.BeginObject)
}

func writeStringField(enc *jsontext.Encoder, key, val string) error {
	if err := enc.WriteToken(jsontext.String(key)); err != nil {
		return err
	}
	return enc.WriteToken(jsontext.String(val))
}

func writeIntField(enc *jsontext.Encoder, key string, val int64) error {
	if err := enc.WriteToken(jsontext.String(key)); err != nil {
		return err
	}
	return enc.WriteToken(jsontext.Int(val))
}

func writeUintField(enc *jsontext.Encoder, key string, val uint64) error {
	if err := enc.WriteToken(jsontext.String(key)); err != nil {
		return err
	}
	return enc.WriteToken(jsontext.Uint(val))
}

func writeBoolField(enc *jsontext.Encoder, key string, val bool) error {
	if err := enc.WriteToken(jsontext.String(key)); err != nil {
		return err
	}
	return enc.WriteToken(jsontext.Bool(val))
}

func writeStringSliceField(enc *jsontext.Encoder, key string, vals []string) error {
	if err := enc.WriteToken(jsontext.String(key)); err != nil {
		return err
	}
	if err := enc.WriteToken(jsontext.BeginArray); err != nil {
		return err
	}
	for _, s := range vals {
		if err := enc.WriteToken(jsontext.String(s)); err != nil {
			return err
		}
	}
	return enc.WriteToken(jsontext.EndArray)
}

func expectObjectStart(dec *jsontext.Decoder) error {
	tok, err := dec.ReadToken()
	if err != nil {
		return err
	}
	if tok.Kind() != '{' {
		return errors.New("expected JSON object")
	}
	return nil
}

func readKey(dec *jsontext.Decoder) (string, error) {
	tok, err := dec.ReadToken()
	if err != nil {
		return "", err
	}
	if tok.Kind() != '"' {
		return "", errors.New("expected JSON object key")
	}
	return tok.String(), nil
}

func readString(dec *jsontext.Decoder, dst *string) error {
	tok, err := dec.ReadToken()
	if err != nil {
		return err
	}
	if tok.Kind() != '"' {
		return errors.New("expected JSON string")
	}
	*dst = tok.String()
	return nil
}

func readInt(dec *jsontext.Decoder, dst *int) error {
	tok, err := dec.ReadToken()
	if err != nil {
		return err
	}
	if tok.Kind() != '0' {
		return errors.New("expected JSON integer")
	}
	v, err := tok.Int()
	if err != nil {
		return err
	}
	*dst = int(v)
	return nil
}

func readUint32(dec *jsontext.Decoder, dst *uint32) error {
	tok, err := dec.ReadToken()
	if err != nil {
		return err
	}
	if tok.Kind() != '0' {
		return errors.New("expected JSON uint32")
	}
	v, err := tok.Uint()
	if err != nil {
		return err
	}
	if v > math.MaxUint32 {
		return errors.New("uint32 overflow")
	}
	*dst = uint32(v)
	return nil
}

func readBool(dec *jsontext.Decoder, dst *bool) error {
	tok, err := dec.ReadToken()
	if err != nil {
		return err
	}
	if tok.Kind() != 't' && tok.Kind() != 'f' {
		return errors.New("expected JSON boolean")
	}
	*dst = tok.Bool()
	return nil
}

func readStringSlice(dec *jsontext.Decoder, dst *[]string) error {
	tok, err := dec.ReadToken()
	if err != nil {
		return err
	}
	if tok.Kind() == 'n' {
		*dst = nil
		return nil
	}
	if tok.Kind() != '[' {
		return errors.New("expected JSON array")
	}
	var out []string
	for dec.PeekKind() != ']' {
		var s string
		if err := readString(dec, &s); err != nil {
			return err
		}
		out = append(out, s)
	}
	if _, err := dec.ReadToken(); err != nil {
		return err
	}
	*dst = out
	return nil
}
