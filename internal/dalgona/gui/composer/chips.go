//go:build gui

package composer

import (
	"encoding/base64"
	"fmt"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/gui/figure"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

const (
	pasteChipLines   = 10
	imageLimit       = figure.ImageCountLimit
	imageBytes       = figure.ImageEncodedLimit
	imageTotalBytes  = figure.ImageAggregateLimit
	inputBudgetBytes = 15 << 20
)

var messagePolicy = textinput.Policy{Lines: textinput.MultiLine, Limit: textinput.Limit{Unit: textinput.Bytes, Max: inputBudgetBytes}}

type refusal string

func (r refusal) Error() string { return string(r) }

const (
	errImagesRefused refusal = "this model does not accept images"
	errImageTooLarge refusal = "Image is larger than 5 MiB."
	errImageCount    refusal = "At most 10 images per message."
	errImageTotal    refusal = "The images together exceed 10 MiB; remove an image."
	errInputBudget   refusal = "The message and attachments exceed 15 MiB; remove an attachment or shorten the text."
)

type pastedText struct {
	text  string
	lines int
}

func normalizePaste(candidate string) (pastedText, error) {
	adapted, err := textinput.Draft{}.Replace(messagePolicy, candidate)
	if err != nil {
		return pastedText{}, err
	}
	return pastedText{text: adapted.Text, lines: lineCount(adapted.Text)}, nil
}

func lineCount(text string) int {
	if text == "" {
		return 0
	}
	return strings.Count(strings.TrimSuffix(text, "\n"), "\n") + 1
}

func pasteChip(id string, p pastedText) state.Attachment {
	return state.Attachment{ID: id, Kind: state.AttachmentText, Name: fmt.Sprintf("Pasted text · %d lines", p.lines), Text: p.text}
}

type imageFile struct {
	name string
	data []byte
}

func imageChip(id string, f imageFile) (state.Attachment, error) {
	chip, _, err := buildImageChip(id, f)
	return chip, err
}

func buildImageChip(id string, f imageFile) (state.Attachment, []byte, error) {
	header, err := figure.InspectImage(f.data)
	if err != nil {
		return state.Attachment{}, nil, err
	}
	data := f.data
	if header.Format == figure.ImageWebP {
		data, header, err = figure.ConvertWebPToPNG(f.data)
		if err != nil {
			return state.Attachment{}, nil, err
		}
	}
	url := "data:" + header.Format.MediaType() + ";base64," + base64.StdEncoding.EncodeToString(data)
	return state.Attachment{ID: id, Kind: state.AttachmentImage, Name: f.name, URL: url}, data, nil
}

func admitImage(chips []state.Attachment, next state.Attachment) error {
	count, total := 0, imageSize(next)
	for _, c := range chips {
		if c.Kind == state.AttachmentImage {
			count++
			total += imageSize(c)
		}
	}
	switch {
	case count >= imageLimit:
		return errImageCount
	case total > imageTotalBytes:
		return errImageTotal
	}
	return nil
}

func imageSize(a state.Attachment) int {
	_, payload, ok := strings.Cut(a.URL, ";base64,")
	if !ok {
		return 0
	}
	n := base64.StdEncoding.DecodedLen(len(payload))
	return n - strings.Count(payload[max(0, len(payload)-2):], "=")
}

func hasImages(chips []state.Attachment) bool {
	for _, c := range chips {
		if c.Kind == state.AttachmentImage {
			return true
		}
	}
	return false
}

func inputBytes(typed string, chips []state.Attachment) int {
	n, items := len("[]"), 0
	add := func(size int) {
		if items > 0 {
			n++
		}
		n += size
		items++
	}
	if typed != "" {
		add(len(`{"type":"text","text":}`) + quotedLen(typed))
	}
	for _, c := range chips {
		if c.Kind == state.AttachmentText {
			add(len(`{"type":"text","text":}`) + quotedLen(c.Text))
		}
	}
	for _, c := range chips {
		if c.Kind == state.AttachmentImage {
			add(len(`{"type":"image","url":}`) + quotedLen(c.URL) + namedLen(c.Name))
		}
	}
	return n
}

func quotedLen(s string) int {
	n := 2
	for i := 0; i < len(s); i++ {
		n += escapedWidth(s[i])
	}
	return n
}

func namedLen(name string) int {
	if name == "" {
		return 0
	}
	return len(`,"name":`) + quotedLen(name)
}

func escapedWidth(c byte) int {
	switch c {
	case '"', '\\', '\b', '\f', '\n', '\r', '\t':
		return 2
	}
	if c < 0x20 {
		return len(`\u0000`)
	}
	return 1
}
