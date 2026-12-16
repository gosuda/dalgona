//go:build gui

package compose

import (
	"context"
	"encoding/base64"
	"encoding/json/jsontext"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gioui.org/io/key"
	"gioui.org/io/transfer"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

const (
	pngData  = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="
	imageURL = "data:image/png;base64," + pngData
	refusal  = "this model does not accept images"
)

func textOnly(f *guitest.Fixture) error {
	f.Threads[0].Model = "text-only"
	f.Handlers["model/list"] = func(context.Context, jsontext.Value) (any, error) {
		return rpc.ModelListResponse{Data: []rpc.Model{{ID: "text-only", Model: "text-only", DisplayName: "Text only", InputModalities: []string{"text"}}}}, nil
	}
	return conversation(f)
}

func paste(t *testing.T, r *guitest.Rig) {
	typeDraft(t, r)
	check(t, r.Key("V", key.ModShortcut))
	if !r.Router.ClipboardRequested() {
		t.Fatal("paste did not request clipboard text")
	}
	const text = "Header\nSidebar\nComposer\nMessage\nApproval\nQueue\nStatus\nHistory\nFiles\nSettings\n"
	check(t, r.Input(transfer.DataEvent{Type: "application/text", Open: func() io.ReadCloser {
		return io.NopCloser(strings.NewReader(strings.ReplaceAll(text, "\n", "\r\n")))
	}}))
	check(t, r.Until("ten-line paste attached", func() bool { return len(r.View.Draft(draft).Attachments) == 1 }))
	d := r.View.Draft(draft)
	chip := d.Attachments[0]
	if d.Text != typed || chip.Kind != state.AttachmentText || chip.Text != text || chip.Name != "Pasted text · 10 lines" {
		t.Fatalf("paste lost text or line boundaries: %+v", d)
	}
	if button(t, r, "Show").Description != chip.Name || button(t, r, "Remove").Description != chip.Name {
		t.Fatal("attachment actions must name the pasted text")
	}
}

func expand(t *testing.T, r *guitest.Rig) {
	paste(t, r)
	r.Access.Request(t, button(t, r, "Show"), platform.ActionActivate)
	check(t, r.Advance(0))
	if button(t, r, "Hide").Description != "Pasted text · 10 lines" {
		t.Fatal("the expanded preview must offer to hide the pasted text")
	}
}

func removeText(t *testing.T, r *guitest.Rig) {
	paste(t, r)
	removeChip(t, r)
}

func removeImage(t *testing.T, r *guitest.Rig) {
	dropImage(t, r)
	removeChip(t, r)
}

func removeChip(t *testing.T, r *guitest.Rig) {
	t.Helper()
	r.Access.Request(t, button(t, r, "Remove"), platform.ActionActivate)
	check(t, r.Until("attachment removed without erasing typed text", func() bool {
		d := r.View.Draft(draft)
		return d.Text == typed && len(d.Attachments) == 0
	}))
	if _, ok := r.Button("Show"); ok {
		t.Fatal("removed chip still has an attachment preview")
	}
}

func drop(t *testing.T, r *guitest.Rig) {
	t.Helper()
	typeDraft(t, r)
	path := filepath.Join(t.TempDir(), "palette.png")
	data, err := base64.StdEncoding.DecodeString(pngData)
	check(t, err)
	check(t, os.WriteFile(path, data, 0o600))
	r.Composer.Drop(0, []string{path}, nil)
}

func dropImage(t *testing.T, r *guitest.Rig) {
	drop(t, r)
	check(t, r.Until("dropped image attached", func() bool { return len(r.View.Draft(draft).Attachments) == 1 }))
	d := r.View.Draft(draft)
	chip := d.Attachments[0]
	if d.Text != typed || chip.Kind != state.AttachmentImage || chip.Name != "palette.png" || chip.URL != imageURL || button(t, r, "Show").Description != "Image · palette.png · PNG · 68 B" {
		t.Fatalf("dropped image or its label changed: %+v", d)
	}
}

func refuseImage(t *testing.T, r *guitest.Rig) {
	drop(t, r)
	const message = "palette.png: " + refusal
	check(t, r.Until("image refused by text-only model", func() bool {
		for _, n := range r.Access.Nodes {
			if n.Role == platform.RoleError && n.Name == message {
				return true
			}
		}
		return false
	}))
	field := r.Access.Find(t, "Message", platform.RoleTextField)
	d := r.View.Draft(draft)
	if r.Access.Find(t, message, platform.RoleError).Target != field.ID || d.Text != typed || len(d.Attachments) != 0 {
		t.Fatalf("refusal must identify the retained draft: %+v", d)
	}
}

func correctImage(t *testing.T, r *guitest.Rig) {
	focus(t, r)
	chip := state.Attachment{ID: "saved", Kind: state.AttachmentImage, Name: "palette.png", URL: imageURL}
	r.Owner.Submit(state.PutDraft{Key: draft, Draft: state.Draft{Revision: 1, Text: typed, Attachments: []state.Attachment{chip}}})
	check(t, r.Until("restored image on incompatible model", func() bool { return r.View.Draft(draft).Text == typed }))
	check(t, r.Key(key.NameReturn, 0))
	d := r.View.Draft(draft)
	if len(d.Attachments) != 1 || d.Attachments[0] != chip || d.Text != typed || len(r.View.Mutations()) != 0 {
		t.Fatalf("incompatible send consumed the draft: %+v", d)
	}
	if button(t, r, "Change model").Description != refusal || r.Access.Find(t, refusal, platform.RoleError).Target != r.Access.Find(t, "Message", platform.RoleTextField).ID {
		t.Fatal("incompatible image needs a model correction tied to the message")
	}
}
