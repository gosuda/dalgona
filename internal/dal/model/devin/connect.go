package devin

import (
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/model/connectwire"
)

const (
	maxFramePayload           = 16 << 20
	largeHistoryRecoveryBytes = 512 << 10
)

func connectStatus(err error, fallback int) int {
	if status := connectwire.ErrorStatus(err); status != 0 {
		return status
	}
	return fallback
}

func isLargeHistoryInvalidArg(err error, historyBytes int) bool {
	if historyBytes < largeHistoryRecoveryBytes {
		return false
	}
	connectErr, ok := errors.AsType[*connectwire.ConnectError](err)
	if !ok {
		return false
	}
	return strings.EqualFold(connectErr.Code, "invalid_argument") && isOpaqueInternalError(connectErr.Message)
}

func isLargeHistoryInvalidArgBody(body []byte, historyBytes int) bool {
	if historyBytes < largeHistoryRecoveryBytes || len(bytes.TrimSpace(body)) == 0 {
		return false
	}
	err := connectwire.TrailerError(body)
	if err == nil {
		return false
	}
	return isLargeHistoryInvalidArg(err, historyBytes)
}

func isOpaqueInternalError(message string) bool {
	lower := strings.ToLower(message)
	const target = "internal error"
	for rest := lower; ; {
		index := strings.Index(rest, target)
		if index < 0 {
			return false
		}
		beforeOK := index == 0 || !isWordByte(rest[index-1])
		end := index + len(target)
		afterOK := end == len(rest) || !isWordByte(rest[end])
		if beforeOK && afterOK {
			return true
		}
		rest = rest[index+1:]
	}
}

func isWordByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '_'
}

func decodeUnaryMessage[T any](payload []byte, out *T, consume func([]byte, *T) error) error {
	if len(payload) >= 2 && payload[0] == 0x1f && payload[1] == 0x8b {
		plain, err := gunzipBytes(payload)
		if err == nil {
			if decErr := consume(plain, out); decErr == nil {
				return nil
			}
		}
	}
	err := consume(payload, out)
	if err == nil {
		return nil
	}
	plain, gzErr := gunzipBytes(payload)
	if gzErr != nil {
		return err
	}
	var fallback T
	if decErr := consume(plain, &fallback); decErr != nil {
		return err
	}
	*out = fallback
	return nil
}

func gunzipBytes(payload []byte) ([]byte, error) {
	reader, err := gzip.NewReader(bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	out, err := io.ReadAll(io.LimitReader(reader, maxFramePayload+1))
	if err != nil {
		return nil, err
	}
	if len(out) > maxFramePayload {
		return nil, errors.New("gunzipped response exceeds 16 MiB")
	}
	return out, nil
}

func appendJSONBodyError(body []byte) []byte {
	return body
}

type inflater struct {
	reader *gzip.Reader
	out    bytes.Buffer
}

func (f *inflater) payload(frame connectwire.Frame) ([]byte, error) {
	if frame.Flags&connectwire.Compressed == 0 {
		return frame.Payload, nil
	}
	source := bytes.NewReader(frame.Payload)
	if f.reader == nil {
		reader, err := gzip.NewReader(source)
		if err != nil {
			return nil, fmt.Errorf("gunzip frame: %w", err)
		}
		f.reader = reader
	} else if err := f.reader.Reset(source); err != nil {
		return nil, fmt.Errorf("gunzip frame: %w", err)
	}
	f.out.Reset()
	written, err := f.out.ReadFrom(io.LimitReader(f.reader, maxFramePayload+1))
	if err != nil {
		return nil, fmt.Errorf("gunzip frame: %w", err)
	}
	if written > maxFramePayload {
		return nil, errors.New("gunzipped frame exceeds 16 MiB")
	}
	return f.out.Bytes(), nil
}

func gzipFrame(payload []byte) ([]byte, error) {
	var compressed bytes.Buffer
	compressed.Grow(len(payload)/2 + 64)
	writer := gzip.NewWriter(&compressed)
	if _, err := writer.Write(payload); err != nil {
		_ = writer.Close()
		return nil, fmt.Errorf("gzip request: %w", err)
	}
	if err := writer.Close(); err != nil {
		return nil, fmt.Errorf("gzip request: %w", err)
	}
	if compressed.Len() > maxFramePayload {
		return nil, errors.New("request frame exceeds 16 MiB")
	}
	return connectwire.AppendFrame(nil, connectwire.Compressed, compressed.Bytes()), nil
}
