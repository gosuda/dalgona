//go:build gui

package chrome

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"slices"
	"testing"

	"gioui.org/f32"
	"gioui.org/io/pointer"

	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
)

type permission platform.NotificationPermission

type preference struct {
	*shell.NotificationRow
	saved []bool
}

func (p permission) Permission() platform.NotificationPermission {
	return platform.NotificationPermission(p)
}

func (p permission) Refresh(context.Context) (platform.NotificationPermission, error) {
	return p.Permission(), nil
}

func (permission) Request(context.Context) (platform.NotificationPermission, error) {
	return platform.PermissionUnavailable, fmt.Errorf("request desktop permission in gallery: %w", errors.ErrUnsupported)
}

func (permission) Send(context.Context, platform.Notification) error {
	return fmt.Errorf("send desktop notification in gallery: %w", errors.ErrUnsupported)
}

func (permission) OpenSettings() error {
	return fmt.Errorf("open system settings in gallery: %w", errors.ErrUnsupported)
}

func revealNotifications(t *testing.T, r *guitest.Rig) {
	t.Helper()
	connected(t, r)
	require(t, r.Until("Settings loaded", func() bool {
		save, ok := r.Button("Save")
		return ok && !save.Desc.Disabled
	}))
	r.Access.Find(t, "Settings", platform.RoleDialog)
	if r.Size.X > 320 && !r.Access.Find(t, "Notifications", platform.RoleCheckBox).Checked {
		t.Fatal("endpoint notifications were not enabled")
	}
	at := f32.Pt(float32(r.Size.X)/2, float32(r.Size.Y)/2)
	for range 2 {
		require(t, r.Input(pointer.Event{Kind: pointer.Scroll, Source: pointer.Mouse, Position: at, Scroll: f32.Pt(0, 1000)}))
	}
}

func checkNotificationAction(t *testing.T, r *guitest.Rig, action string) {
	t.Helper()
	if action != "" {
		n := r.Access.Find(t, action, platform.RoleButton)
		if n.Disabled || n.Bounds.Empty() || n.Bounds.Max.Y > r.Access.Find(t, "Close", platform.RoleButton).Bounds.Min.Y {
			t.Fatalf("inaccessible notification action: %+v", n)
		}
	} else if r.HasLabel("Turn on") || r.HasLabel("Allow desktop notifications") || r.HasLabel("Open settings") {
		t.Fatal("unavailable notifications offered an unsupported action")
	}
}

func notifications() []cases.Case {
	var out []cases.Case
	for _, tc := range []struct {
		state, step  string
		permission   platform.NotificationPermission
		text, action string
	}{
		{"off", "opt-in", platform.PermissionUndecided, "off", "Allow desktop notifications"},
		{"on", "turn-on", platform.PermissionGranted, "on", "Turn off"},
		{"blocked", "system-recovery", platform.PermissionDenied, "blocked in system settings", "Open settings"},
		{"unavailable", "read-only", platform.PermissionUnavailable, "unavailable on this system", ""},
	} {
		out = append(out, cases.Case{
			Component: 8, Route: "notifications", State: tc.state, Step: tc.step,
			Scene: guitest.Scene{Panel: "settings", Label: "Settings", Setup: func(f *guitest.Fixture) error {
				p := new(preference)
				p.NotificationRow = shell.NewAttention(permission(tc.permission), false, func(on bool) {
					p.saved = append(p.saved, on)
				}, nil).Row()
				f.Notifications = p
				f.Handlers["dalgona/settings/read"] = func(context.Context, jsontext.Value) (any, error) {
					return jsontext.Value(`{"version":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","settings":[{"key":"notifications","value":true,"options":[true,false]}]}`), nil
				}
				return emptyHistory(f)
			}},
			Exercise: func(t *testing.T, r *guitest.Rig) {
				revealNotifications(t, r)
				var saved []bool
				if tc.permission == platform.PermissionGranted {
					r.Access.Request(t, r.Access.Find(t, "Turn on", platform.RoleButton), platform.ActionActivate)
					saved = []bool{true}
				}
				require(t, r.Wait("Desktop notifications are "+tc.text))
				if got := r.Fixture.Notifications.(*preference).saved; !slices.Equal(got, saved) {
					t.Fatalf("saved desktop opt-in: %v, want %v", got, saved)
				}
				checkNotificationAction(t, r, tc.action)
				settings := r.View.Endpoints()[0].Settings
				if len(settings) != 1 || settings[0].Key != "notifications" || settings[0].Value != true {
					t.Fatalf("desktop preference changed endpoint settings: %+v", settings)
				}
			},
		})
	}
	return out
}
