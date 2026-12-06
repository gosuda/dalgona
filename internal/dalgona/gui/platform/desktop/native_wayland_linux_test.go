//go:build gui && linux

package desktop

import (
	"context"
	"image"
	"testing"
	"time"

	"gioui.org/app"
	"github.com/godbus/dbus/v5"

	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
)

type busRef struct {
	Name string
	Path dbus.ObjectPath
}

type extents struct {
	X, Y, Width, Height int32
}

type embedRegistry struct {
	conn  *dbus.Conn
	plugs chan busRef
}

func (r *embedRegistry) Embed(plug busRef) (busRef, *dbus.Error) {
	r.plugs <- plug
	return busRef{Name: r.conn.Names()[0], Path: "/org/a11y/atspi/accessible/root"}, nil
}

func (r *embedRegistry) Unembed(busRef) *dbus.Error { return nil }

func serveEmbedRegistry(t *testing.T, address string) *embedRegistry {
	t.Helper()
	conn, err := dbus.Connect(address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	r := &embedRegistry{conn: conn, plugs: make(chan busRef, 1)}
	if err = conn.Export(r, "/org/a11y/atspi/accessible/root", "org.a11y.atspi.Socket"); err != nil {
		t.Fatal(err)
	}
	if _, err = conn.RequestName("org.a11y.atspi.Registry", dbus.NameFlagDoNotQueue); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestWaylandViewAnswersScreenQueriesInWindowCoordinates(t *testing.T) {
	address := startDesktopTestBus(t)
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", address)
	t.Setenv("AT_SPI_BUS_ADDRESS", address)
	t.Setenv("DISPLAY", "")
	t.Setenv("WAYLAND_DISPLAY", "")
	registry := serveEmbedRegistry(t, address)
	tree := platform.NewAccessibilityTree(4, nil)
	snap, err := platform.NewSemanticSnapshot(1, "", []platform.SemanticNode{
		{ID: "transcript", Role: platform.RoleDocument, Name: "Transcript", Bounds: image.Rect(30, 40, 230, 140)},
	})
	if err != nil {
		t.Fatal(err)
	}
	tree.Publish(snap)
	var lifetime platform.Lifetime
	t.Cleanup(lifetime.End)
	generation, _ := lifetime.Begin(t.Context())
	_ = newNative(nil, tree, nil).attach(&lifetime, generation, app.WaylandViewEvent{})
	var plug busRef
	select {
	case plug = <-registry.plugs:
	case <-time.After(10 * time.Second):
		t.Fatal("a Wayland view did not attach the accessibility bridge")
	}
	client, err := dbus.Connect(address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	want := extents{X: 30, Y: 40, Width: 200, Height: 100}
	for coord, name := range []string{"screen", "window"} {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		var got extents
		err := client.Object(plug.Name, "/org/a11y/atspi/accessible/frame").CallWithContext(ctx, "org.a11y.atspi.Component.GetExtents", 0, uint32(coord)).Store(&got)
		cancel()
		if err != nil {
			t.Fatalf("%s extents: %v", name, err)
		}
		if got != want {
			t.Errorf("%s extents %+v, want %+v: Wayland gives no screen position, so a screen query answers in window coordinates", name, got, want)
		}
	}
}
