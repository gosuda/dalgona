//go:build gui

package main

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

type attentionRecorder struct {
	mu   sync.Mutex
	sent []platform.Notification
}

func (n *attentionRecorder) Permission() platform.NotificationPermission {
	return platform.PermissionGranted
}

func (n *attentionRecorder) Request(context.Context) (platform.NotificationPermission, error) {
	return platform.PermissionGranted, nil
}

func (n *attentionRecorder) Refresh(context.Context) (platform.NotificationPermission, error) {
	return platform.PermissionGranted, nil
}

func (n *attentionRecorder) Send(_ context.Context, note platform.Notification) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.sent = append(n.sent, note)
	return nil
}

func (n *attentionRecorder) OpenSettings() error { return nil }

func (n *attentionRecorder) titles() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	var out []string
	for _, sent := range n.sent {
		out = append(out, sent.Title)
	}
	return out
}

func (n *attentionRecorder) bodies() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	var out []string
	for _, sent := range n.sent {
		out = append(out, sent.Body)
	}
	return out
}

func turnSnapshot(key state.ThreadKey, status string) *state.View {
	tv := &state.ThreadView{
		Key:    key,
		Live:   true,
		Thread: rpc.Thread{ID: key.Thread, Name: "Release"},
		Turns:  []state.TurnView{{ID: "t1", Status: status}},
	}
	return state.Snapshot{
		Endpoints: []state.EndpointView{{ID: key.Endpoint, Label: "Lab box", Kind: client.EndpointDaemon, Phase: client.PhaseConnected}},
		Threads:   []*state.ThreadView{tv},
	}.View()
}

func announcedApp(t *testing.T, n *attentionRecorder) *application {
	t.Helper()
	a := &application{
		attention: shell.NewAttention(n, true, nil, nil),
		presence:  map[state.WindowID]presence{},
	}
	ctx, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	go a.attention.Run(ctx)
	return a
}

func waitTitles(t *testing.T, n *attentionRecorder, want int) []string {
	t.Helper()
	for range 200 {
		if got := n.titles(); len(got) >= want {
			return got
		}
		time.Sleep(25 * time.Millisecond)
	}
	return n.titles()
}

func TestAnnounceNotifiesWithoutDraw(t *testing.T) {
	n := &attentionRecorder{}
	a := announcedApp(t, n)
	key := state.ThreadKey{Endpoint: "lab", Thread: "t-9"}
	a.announceView(turnSnapshot(key, "inProgress"))
	a.announceView(turnSnapshot(key, "completed"))
	if got := waitTitles(t, n, 1); len(got) != 1 || got[0] != "Done" {
		t.Fatalf("announced %v, want one Done notification", got)
	}
	if got := n.bodies(); len(got) != 1 || got[0] != "Release · Lab box" {
		t.Fatalf("notification bodies %v, want the thread and endpoint", got)
	}
}

func TestAnnounceSkipsVisibleThread(t *testing.T) {
	n := &attentionRecorder{}
	a := announcedApp(t, n)
	key := state.ThreadKey{Endpoint: "lab", Thread: "t-9"}
	a.presence["window-1"] = presence{focused: true, open: key}
	a.announceView(turnSnapshot(key, "inProgress"))
	a.announceView(turnSnapshot(key, "completed"))
	time.Sleep(200 * time.Millisecond)
	if got := n.titles(); len(got) != 0 {
		t.Fatalf("announced %v for a visible thread", got)
	}
}

func TestConfigureUpdatesPresenceWithoutDraw(t *testing.T) {
	n := &attentionRecorder{}
	a := announcedApp(t, n)
	key := state.ThreadKey{Endpoint: "lab", Thread: "t-9"}
	win := &window{app: a, id: "window-1", frame: shell.New(shell.Config{Window: "window-1"})}
	win.frame.Adopt(key)
	win.configure(true)
	if !a.visible(key) {
		t.Fatal("a focused window showing the thread is not visible")
	}
	win.configure(false)
	if a.visible(key) {
		t.Fatal("an unfocused window still counts as visible")
	}
}

func themeSnapshot() *state.View {
	return state.Snapshot{Endpoints: []state.EndpointView{
		{ID: "a", Label: "A", Settings: []rpc.Setting{{Key: "theme", Value: "night"}}},
		{ID: "b", Label: "B", Settings: []rpc.Setting{{Key: "theme", Value: "day"}}},
	}}.View()
}

func TestThemePersistsOnlyRecentWindowSetting(t *testing.T) {
	dir := t.TempDir()
	a := &application{theme: loadPreference(dir, themeFile), recent: "window-1"}
	v := themeSnapshot()
	other := &window{app: a, id: "window-2", frame: shell.New(shell.Config{Window: "window-2"})}
	self := &window{app: a, id: "window-1", frame: shell.New(shell.Config{Window: "window-1"})}
	a.themeFor(v, other, look{})
	a.theme.writes.Wait()
	if got := readPreference(dir, themeFile); got != "" {
		t.Fatalf("a background window persisted theme %q", got)
	}
	a.themeFor(v, self, look{})
	a.theme.writes.Wait()
	if got := readPreference(dir, themeFile); got != "night" {
		t.Fatalf("the recent window persisted theme %q, want night", got)
	}
}

func cachedThemeApp(t *testing.T, cached string) (*application, *window, string) {
	t.Helper()
	dir := t.TempDir()
	if cached != "" {
		if err := os.WriteFile(filepath.Join(dir, themeFile), []byte(cached+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	a := &application{theme: loadPreference(dir, themeFile), recent: "window-1"}
	return a, &window{app: a, id: "window-1", frame: shell.New(shell.Config{Window: "window-1"})}, dir
}

func TestV02CachedThemeAppliesUntilADaemonReportsOne(t *testing.T) {
	silent := state.Snapshot{Endpoints: []state.EndpointView{{ID: "a", Label: "A"}}}.View()
	a, win, dir := cachedThemeApp(t, "soft-day")
	if got := a.themeFor(silent, win, look{dark: true}); got != theme.SoftDay {
		t.Fatalf("the cached soft-day theme resolved to %v on a dark system", got)
	}
	if got := a.themeFor(silent, win, look{dark: true, contrast: true}); got != theme.SoftDay.WithHighContrast() {
		t.Fatalf("the cached theme with high contrast resolved to %v", got)
	}
	a.theme.writes.Wait()
	if got := readPreference(dir, themeFile); got != "soft-day" {
		t.Fatalf("reading the cache rewrote it as %q", got)
	}
	if got := a.themeFor(themeSnapshot(), win, look{dark: false}); got != theme.Night {
		t.Fatalf("the daemon night theme resolved to %v", got)
	}
	a.theme.writes.Wait()
	if got := readPreference(dir, themeFile); got != "night" {
		t.Fatalf("the daemon setting left the cache at %q, want night", got)
	}
}

func TestV02UnknownCachedThemeDisplaysAsAutoAndIsNotWrittenBack(t *testing.T) {
	silent := state.Snapshot{Endpoints: []state.EndpointView{{ID: "a", Label: "A"}}}.View()
	a, win, dir := cachedThemeApp(t, "sepia")
	if got := a.themeFor(silent, win, look{dark: true}); got != theme.Night {
		t.Fatalf("an unknown cached theme resolved to %v on a dark system, want night", got)
	}
	if got := a.themeFor(silent, win, look{dark: false}); got != theme.Day {
		t.Fatalf("an unknown cached theme resolved to %v on a light system, want day", got)
	}
	a.theme.writes.Wait()
	if got := readPreference(dir, themeFile); got != "sepia" {
		t.Fatalf("the unknown cached theme was rewritten as %q without a user action", got)
	}
}

func TestV02UnknownDaemonThemeCachesOnlyARegisteredSetting(t *testing.T) {
	a, win, dir := cachedThemeApp(t, "")
	v := state.Snapshot{Endpoints: []state.EndpointView{{ID: "a", Label: "A", Settings: []rpc.Setting{{Key: "theme", Value: "/home/test/project"}}}}}.View()
	if got := a.themeFor(v, win, look{dark: true}); got != theme.Night {
		t.Fatalf("an unknown daemon theme resolved to %v, want night", got)
	}
	a.theme.writes.Wait()
	if got := readPreference(dir, themeFile); got != "auto" {
		t.Fatalf("the cache holds %q, want the registered word auto and no daemon text", got)
	}
}
