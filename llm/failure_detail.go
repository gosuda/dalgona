package model

import (
	"bytes"
	"cmp"
	"encoding/json/jsontext"
	"strconv"
	"strings"
)

type providerFailure struct {
	cause   error
	message string
}

func (e providerFailure) Error() string {
	return e.message
}

func (e providerFailure) Unwrap() error {
	return e.cause
}

func ProviderFailure(id, adapter string, err error) error {
	if err == nil || id == "" || id == adapter {
		return err
	}
	message := err.Error()
	if strings.HasPrefix(message, id+": ") {
		return err
	}
	return providerFailure{cause: err, message: id + ": " + strings.TrimPrefix(message, adapter+": ")}
}

const failureDetailRunes = 400

func failureDetail(status int, body []byte) string {
	detail := providerFailureText(status, body)
	if detail == "" {
		detail = oneLine(string(body))
	}
	if detail == "" {
		return ""
	}
	return ": " + cutRunes(detail, failureDetailRunes)
}

func providerFailureText(status int, body []byte) string {
	failure, ok := readFailure(body)
	if !ok {
		return ""
	}
	label := cmp.Or(failureCode(failure.Code, status), failure.Type, failure.Status)
	message := oneLine(failure.Message)
	switch {
	case label == "":
		return message
	case message == "":
		return label
	}
	return label + ": " + message
}

func failureCode(code string, status int) string {
	if code == strconv.Itoa(status) {
		return ""
	}
	return code
}

func readFailure(body []byte) (ProviderError, bool) {
	var top ProviderError
	var nested *ProviderError
	decoder := jsontext.NewDecoder(bytes.NewReader(body))
	err := ReadObjectFields(decoder, func(key string) error {
		if key == "error" {
			var err error
			nested, err = readFailureError(decoder)
			return err
		}
		return readFailureField(decoder, key, &top)
	})
	if err != nil || RequireJSONEOF(decoder) != nil {
		return ProviderError{}, false
	}
	if nested != nil && *nested != (ProviderError{}) {
		return *nested, true
	}
	return top, true
}

func readFailureField(decoder *jsontext.Decoder, key string, failure *ProviderError) error {
	var err error
	switch key {
	case "type":
		failure.Type, err = ReadString(decoder)
	case "code":
		failure.Code, err = ReadScalar(decoder)
	case "message":
		failure.Message, err = ReadString(decoder)
	case "status":
		failure.Status, err = ReadString(decoder)
	default:
		err = decoder.SkipValue()
	}
	return err
}

func readFailureError(decoder *jsontext.Decoder) (*ProviderError, error) {
	if decoder.PeekKind() != '"' {
		return ReadProviderError(decoder)
	}
	message, err := ReadString(decoder)
	return &ProviderError{Message: message}, err
}

func oneLine(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

func cutRunes(text string, limit int) string {
	for index := range text {
		if limit == 0 {
			return text[:index] + "..."
		}
		limit--
	}
	return text
}
