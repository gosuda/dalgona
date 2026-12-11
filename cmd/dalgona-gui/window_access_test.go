//go:build gui

package main

import (
	"bufio"
	"context"
	"image"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gioui.org/app"
	"gioui.org/op"
	"gioui.org/unit"
	"github.com/godbus/dbus/v5"

	"github.com/gosuda/dalgona/internal/dalgona/gui/manage"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
)

type accessCountObserver struct {
	changes int
}

func (o *accessCountObserver) SnapshotChanged(_, _ *platform.SemanticSnapshot) { o.changes++ }

func (*accessCountObserver) Announced(platform.Announcement) {}

func TestWindowSkipsSemanticsTreeWhenATInactive(t *testing.T) {
	t.Setenv("AT_SPI_BUS_ADDRESS", "unix:path=/nonexistent/dalgona-test/accessibility")
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/nonexistent/dalgona-test/session")

	a := newApplication(t.Context(), t.TempDir(), nil)
	t.Cleanup(func() { _ = a.notifier.Close() })
	a.attachHub(manage.NewHub(t.Context(), manage.Deps{}))
	win, err := newWindow(a, "window-1")
	if err != nil {
		t.Fatal(err)
	}
	win.runUI = func(fn func()) { fn() }

	obs := &accessCountObserver{}
	stop := win.tree.Observe(obs)
	defer stop()

	frameEvent := func() app.FrameEvent {
		return app.FrameEvent{
			Now:    time.Unix(1_800_000_000, 0),
			Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Size:   image.Pt(1280, 800),
			Frame:  func(*op.Ops) {},
		}
	}

	for i := range 5 {
		win.draw(frameEvent())
		if win.tree.Snapshot() != nil || obs.changes != 0 {
			t.Fatalf("frame %d built accessibility tree while AT inactive: snapshot=%v changes=%d", i, win.tree.Snapshot(), obs.changes)
		}
	}

	a.setATActive(true)
	win.draw(frameEvent())
	if win.tree.Snapshot() == nil || obs.changes != 1 {
		t.Fatalf("active AT frame published snapshot=%v changes=%d, want non-nil snapshot and 1 change", win.tree.Snapshot(), obs.changes)
	}

	a.setATActive(false)
	for i := range 4 {
		win.draw(frameEvent())
		if obs.changes != 1 {
			t.Fatalf("inactive frame %d after AT disconnect rebuilt semantics: changes=%d", i, obs.changes)
		}
	}
}

func TestParseATStatusAndSignals(t *testing.T) {
	cases := []struct {
		name string
		sig  *dbus.Signal
		want bool
		ok   bool
	}{
		{
			name: "screen reader enabled",
			sig: &dbus.Signal{
				Body: []any{atStatusIface, map[string]dbus.Variant{"ScreenReaderEnabled": dbus.MakeVariant(true)}},
			},
			want: true, ok: true,
		},
		{
			name: "is enabled true",
			sig: &dbus.Signal{
				Body: []any{atStatusIface, map[string]dbus.Variant{"IsEnabled": dbus.MakeVariant(true)}},
			},
			want: true, ok: true,
		},
		{
			name: "is enabled true with screen reader false",
			sig: &dbus.Signal{
				Body: []any{atStatusIface, map[string]dbus.Variant{
					"IsEnabled":           dbus.MakeVariant(true),
					"ScreenReaderEnabled": dbus.MakeVariant(false),
				}},
			},
			want: true, ok: true,
		},
		{
			name: "partial is enabled false defers to GetAll",
			sig: &dbus.Signal{
				Body: []any{atStatusIface, map[string]dbus.Variant{"IsEnabled": dbus.MakeVariant(false)}},
			},
			want: false, ok: false,
		},
		{
			name: "partial screen reader false defers to GetAll",
			sig: &dbus.Signal{
				Body: []any{atStatusIface, map[string]dbus.Variant{"ScreenReaderEnabled": dbus.MakeVariant(false)}},
			},
			want: false, ok: false,
		},
		{
			name: "both disabled",
			sig: &dbus.Signal{
				Body: []any{atStatusIface, map[string]dbus.Variant{
					"IsEnabled":           dbus.MakeVariant(false),
					"ScreenReaderEnabled": dbus.MakeVariant(false),
				}},
			},
			want: false, ok: true,
		},
		{
			name: "unrelated interface",
			sig: &dbus.Signal{
				Body: []any{"org.example.Other", map[string]dbus.Variant{"IsEnabled": dbus.MakeVariant(true)}},
			},
			want: false, ok: false,
		},
		{
			name: "unrelated property",
			sig: &dbus.Signal{
				Body: []any{atStatusIface, map[string]dbus.Variant{"Other": dbus.MakeVariant(true)}},
			},
			want: false, ok: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := parseATSignal(tc.sig)
			if got != tc.want || ok != tc.ok {
				t.Fatalf("parseATSignal = (%v, %v), want (%v, %v)", got, ok, tc.want, tc.ok)
			}
		})
	}
}

type fakeATBusProps struct {
	enabled atomic.Bool
	reader  atomic.Bool
	getAll  atomic.Int32
}

func (f *fakeATBusProps) GetAll(iface string) (map[string]dbus.Variant, *dbus.Error) {
	if iface != atStatusIface {
		return map[string]dbus.Variant{}, nil
	}
	f.getAll.Add(1)
	return map[string]dbus.Variant{
		"IsEnabled":           dbus.MakeVariant(f.enabled.Load()),
		"ScreenReaderEnabled": dbus.MakeVariant(f.reader.Load()),
	}, nil
}

const atBusTestConfig = `<!DOCTYPE busconfig PUBLIC "-//freedesktop//DTD D-Bus Bus Configuration 1.0//EN" "http://www.freedesktop.org/standards/dbus/1.0/busconfig.dtd">
<busconfig>
  <type>session</type>
  <listen>unix:tmpdir=/tmp</listen>
  <auth>EXTERNAL</auth>
  <policy context="default">
    <allow send_destination="*" eavesdrop="true"/>
    <allow eavesdrop="true"/>
    <allow own="*"/>
  </policy>
</busconfig>
`

func startTestSessionBus(t *testing.T) string {
	t.Helper()
	daemon, err := exec.LookPath("dbus-daemon")
	if err != nil {
		if os.Getenv("CI") == "true" {
			t.Fatalf("dbus-daemon is required in CI: %v", err)
		}
		t.Skip("dbus-daemon is not installed")
	}
	cfg := filepath.Join(t.TempDir(), "bus.conf")
	if writeErr := os.WriteFile(cfg, []byte(atBusTestConfig), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	cmd := exec.Command(daemon, "--config-file="+cfg, "--nofork", "--print-address")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if startErr := cmd.Start(); startErr != nil {
		t.Fatal(startErr)
	}
	t.Cleanup(sync.OnceFunc(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}))
	addr, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(addr)
}

func awaitATState(t *testing.T, a *application, want bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if a.accessibilityActive() == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("accessibilityActive = %v, want %v", a.accessibilityActive(), want)
}

func TestFollowAccessibilityReactsToRealDBusStatusChanges(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux D-Bus AT-SPI integration test")
	}
	addr := startTestSessionBus(t)
	srvConn, err := dbus.Connect(addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srvConn.Close() })
	props := &fakeATBusProps{}
	if err := srvConn.Export(props, atBusPath, dbusPropsIface); err != nil {
		t.Fatal(err)
	}
	var reply uint32
	if err := srvConn.BusObject().Call("org.freedesktop.DBus.RequestName", 0, atBusName, uint32(dbus.NameFlagDoNotQueue)).Store(&reply); err != nil || reply != uint32(dbus.NameFlagReplaceExisting) && reply != 1 {
		t.Fatalf("RequestName %s failed: reply=%d err=%v", atBusName, reply, err)
	}

	t.Setenv("DBUS_SESSION_BUS_ADDRESS", addr)
	a := newApplication(t.Context(), t.TempDir(), nil)
	t.Cleanup(func() { _ = a.notifier.Close() })
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.followAccessibility(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})

	awaitATGetAll(t, props, 1)
	awaitATState(t, a, false)

	props.enabled.Store(true)
	props.reader.Store(true)
	emitATChange(t, srvConn, map[string]dbus.Variant{"IsEnabled": dbus.MakeVariant(true)})
	awaitATState(t, a, true)

	beforeGetAll := props.getAll.Load()
	props.reader.Store(false)
	emitATChange(t, srvConn, map[string]dbus.Variant{"ScreenReaderEnabled": dbus.MakeVariant(false)})
	awaitATGetAll(t, props, beforeGetAll+1)
	awaitATState(t, a, true)

	props.enabled.Store(false)
	emitATChange(t, srvConn, map[string]dbus.Variant{"IsEnabled": dbus.MakeVariant(false)})
	awaitATState(t, a, false)
}

func emitATChange(t *testing.T, conn *dbus.Conn, changed map[string]dbus.Variant) {
	t.Helper()
	if err := conn.Emit(atBusPath, dbusPropsIface+"."+dbusPropsChange, atStatusIface, changed, []string{}); err != nil {
		t.Fatal(err)
	}
}

func awaitATGetAll(t *testing.T, props *fakeATBusProps, want int32) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if props.getAll.Load() >= want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("GetAll calls = %d, want >= %d", props.getAll.Load(), want)
}
