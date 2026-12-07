//go:build linux || freebsd || openbsd

package platform

import (
	"encoding/binary"
	"errors"
	"slices"
	"testing"
	"time"
)

const (
	xdndTestTimeout     = 20 * time.Second
	xdndTestAtomWindow  = 33
	xdndTestVersionWord = 5 << 24
	xdndTestDropTime    = 4242
)

var xdndTestNames = [...]string{
	"XdndAware", "XdndProxy", "XdndSelection", "XdndTypeList", "XdndEnter", "XdndPosition", "XdndStatus", "XdndLeave",
	"XdndDrop", "XdndFinished", "XdndActionCopy", "INCR", "text/uri-list", "text/plain", "text/html", "image/png",
}

type xdndDelivery struct {
	files []string
	err   error
}

type xdndFixture struct {
	t          *testing.T
	source     *x11Conn
	window     uint32
	target     uint32
	proxy      uint32
	atoms      map[string]uint32
	deliveries chan xdndDelivery
}

func startXDND(t *testing.T) *xdndFixture {
	t.Helper()
	display := startX11Server(t, withoutTCP)
	f := &xdndFixture{t: t, atoms: map[string]uint32{}, deliveries: make(chan xdndDelivery, 4)}
	app := dialX11ForTest(t, display)
	target, err := app.createInputWindow(0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = app.internAtoms([]string{"PRIMARY"}); err != nil {
		t.Fatal(err)
	}
	f.target = target
	drops, err := OpenX11DropTarget(display, target, func(files []string, err error) {
		f.deliveries <- xdndDelivery{files: files, err: err}
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = drops.Close() })
	f.source = dialX11ForTest(t, display)
	if err = f.source.conn.SetDeadline(time.Now().Add(xdndTestTimeout)); err != nil {
		t.Fatal(err)
	}
	atoms, err := f.source.internAtoms(xdndTestNames[:])
	if err != nil {
		t.Fatal(err)
	}
	for i, name := range xdndTestNames {
		f.atoms[name] = atoms[i]
	}
	if f.window, err = f.source.createInputWindow(0); err != nil {
		t.Fatal(err)
	}
	f.ownSelection()
	f.proxy = f.window32(f.target, "XdndProxy")
	return f
}

func (f *xdndFixture) ownSelection() {
	f.t.Helper()
	request := binary.LittleEndian.AppendUint32(f.source.begin(x11TestOpSetSelectionOwner, 0), f.window)
	request = binary.LittleEndian.AppendUint32(request, f.atoms["XdndSelection"])
	if err := f.source.send(binary.LittleEndian.AppendUint32(request, 0)); err != nil {
		f.t.Fatal(err)
	}
	reply, err := f.source.roundTrip(binary.LittleEndian.AppendUint32(f.source.begin(x11TestOpGetSelectionOwner, 0), f.atoms["XdndSelection"]))
	if err != nil {
		f.t.Fatal(err)
	}
	if owner := binary.LittleEndian.Uint32(reply[8:]); owner != f.window {
		f.t.Fatalf("XdndSelection is owned by %#x, want the drag source %#x", owner, f.window)
	}
}

func (f *xdndFixture) property(window uint32, name string, kind uint32) uint32 {
	f.t.Helper()
	got, err := f.source.readProperty(window, f.atoms[name], nil)
	if err != nil {
		f.t.Fatal(err)
	}
	if got.kind != kind || got.format != 32 || len(got.value) != 4 {
		f.t.Fatalf("%s on %#x has type %d, format %d, and %d bytes; want type %d, format 32, and 4 bytes", name, window, got.kind, got.format, len(got.value), kind)
	}
	return binary.LittleEndian.Uint32(got.value)
}

func (f *xdndFixture) window32(window uint32, name string) uint32 {
	f.t.Helper()
	return f.property(window, name, xdndTestAtomWindow)
}

func (f *xdndFixture) send(name string, words ...uint32) {
	f.t.Helper()
	request := binary.LittleEndian.AppendUint32(f.source.begin(x11TestOpSendEvent, 0), f.proxy)
	request = binary.LittleEndian.AppendUint32(request, 0)
	request = append(request, 33, 32, 0, 0)
	request = binary.LittleEndian.AppendUint32(request, f.target)
	request = binary.LittleEndian.AppendUint32(request, f.atoms[name])
	for _, word := range append(words, make([]uint32, 5-len(words))...) {
		request = binary.LittleEndian.AppendUint32(request, word)
	}
	if err := f.source.send(request); err != nil {
		f.t.Fatal(err)
	}
}

func (f *xdndFixture) enter(types ...string) {
	f.t.Helper()
	words := []uint32{f.window, xdndTestVersionWord}
	for _, name := range types {
		words = append(words, f.atoms[name])
	}
	f.send("XdndEnter", words...)
}

func (f *xdndFixture) nextEvent(code byte) [32]byte {
	f.t.Helper()
	for {
		event, err := f.source.nextEvent()
		if err != nil {
			f.t.Fatalf("the drag source waited for event %d: %v", code, err)
		}
		if event[0]&x11EventCodeMask == code {
			return event
		}
	}
}

func (f *xdndFixture) answer(name string) [5]uint32 {
	f.t.Helper()
	for {
		event := f.nextEvent(33)
		if binary.LittleEndian.Uint32(event[4:]) != f.window || binary.LittleEndian.Uint32(event[8:]) != f.atoms[name] {
			continue
		}
		var words [5]uint32
		for i := range words {
			words[i] = binary.LittleEndian.Uint32(event[12+4*i:])
		}
		return words
	}
}

func (f *xdndFixture) position() [5]uint32 {
	f.t.Helper()
	f.send("XdndPosition", f.window, 0, 10<<16|20, xdndTestDropTime, f.atoms["XdndActionCopy"])
	return f.answer("XdndStatus")
}

func (f *xdndFixture) drop() {
	f.t.Helper()
	f.send("XdndDrop", f.window, 0, xdndTestDropTime)
}

func (f *xdndFixture) serve(kind string, format byte, data []byte) {
	f.t.Helper()
	event := f.nextEvent(x11TestEventSelectionRequest)
	r := x11SelectionRequest{
		time:      binary.LittleEndian.Uint32(event[4:]),
		requestor: binary.LittleEndian.Uint32(event[12:]),
		selection: binary.LittleEndian.Uint32(event[16:]),
		target:    binary.LittleEndian.Uint32(event[20:]),
		property:  binary.LittleEndian.Uint32(event[24:]),
	}
	if r.time != xdndTestDropTime || r.requestor != f.proxy || r.selection != f.atoms["XdndSelection"] || r.target != f.atoms["text/uri-list"] || r.property == 0 {
		f.t.Fatalf("selection request %+v, want the drop time %d, the proxy %#x, XdndSelection, and text/uri-list", r, xdndTestDropTime, f.proxy)
	}
	write := x11PropertyWrite{window: r.requestor, property: r.property, kind: f.atoms[kind], mode: x11TestModeReplace, format: format, data: data}
	if err := f.source.changeProperty(write); err != nil {
		f.t.Fatal(err)
	}
	request := binary.LittleEndian.AppendUint32(f.source.begin(x11TestOpSendEvent, 0), r.requestor)
	request = binary.LittleEndian.AppendUint32(request, 0)
	request = append(request, x11EventSelectionNotify, 0, 0, 0)
	for _, field := range [...]uint32{r.time, r.requestor, r.selection, r.target, r.property} {
		request = binary.LittleEndian.AppendUint32(request, field)
	}
	if err := f.source.send(append(request, 0, 0, 0, 0, 0, 0, 0, 0)); err != nil {
		f.t.Fatal(err)
	}
}

func (f *xdndFixture) delivery() xdndDelivery {
	f.t.Helper()
	select {
	case got := <-f.deliveries:
		return got
	case <-time.After(xdndTestTimeout):
		f.t.Fatal("the drop target delivered nothing")
		return xdndDelivery{}
	}
}

func (f *xdndFixture) wantNoDelivery() {
	f.t.Helper()
	select {
	case got := <-f.deliveries:
		f.t.Fatalf("the drop target delivered %+v for a drop it had refused", got)
	default:
	}
}

func (f *xdndFixture) wantAccepted(status [5]uint32) {
	f.t.Helper()
	if want := [5]uint32{f.target, 1, 0, 0, f.atoms["XdndActionCopy"]}; status != want {
		f.t.Fatalf("XdndStatus %v, want %v: the target window, accepted, and the copy action", status, want)
	}
}

func (f *xdndFixture) wantFinished(accepted bool) {
	f.t.Helper()
	want := [5]uint32{f.target, 0, 0, 0, 0}
	if accepted {
		want[1], want[2] = 1, f.atoms["XdndActionCopy"]
	}
	if got := f.answer("XdndFinished"); got != want {
		f.t.Fatalf("XdndFinished %v, want %v", got, want)
	}
}

func TestX11DropTargetAnnouncesItselfThroughAProxyWindow(t *testing.T) {
	f := startXDND(t)
	if f.proxy == f.target || f.proxy == 0 {
		t.Fatalf("XdndProxy names %#x on the target %#x, want a separate window of the drop connection", f.proxy, f.target)
	}
	if own := f.window32(f.proxy, "XdndProxy"); own != f.proxy {
		t.Fatalf("the proxy window names %#x as its proxy, want itself %#x", own, f.proxy)
	}
	for _, window := range []uint32{f.target, f.proxy} {
		if version := f.property(window, "XdndAware", x11TestAtomAtom); version != 5 {
			t.Fatalf("XdndAware on %#x is version %d, want 5", window, version)
		}
	}
}

func TestX11DropDeliversFilesInTheDroppedOrder(t *testing.T) {
	f := startXDND(t)
	f.enter("text/plain", "text/uri-list")
	f.wantAccepted(f.position())
	f.drop()
	f.serve("text/uri-list", 8, []byte("file:///tmp/first%20shot.png\r\nfile:///tmp/%ED%95%9C%EA%B8%80.png\r\nfile://localhost/tmp/a%25b.jpg\r\n"))
	f.wantFinished(true)
	got := f.delivery()
	want := []string{"/tmp/first shot.png", "/tmp/한글.png", "/tmp/a%b.jpg"}
	if got.err != nil || !slices.Equal(got.files, want) {
		t.Fatalf("delivered %q, %v; want %q in the dropped order", got.files, got.err, want)
	}
	f.drop()
	f.wantFinished(false)
	f.wantNoDelivery()
}

func TestX11DropReadsALongTypeListFromTheSource(t *testing.T) {
	f := startXDND(t)
	var list []byte
	for _, name := range []string{"text/plain", "text/html", "image/png", "text/uri-list"} {
		list = binary.LittleEndian.AppendUint32(list, f.atoms[name])
	}
	write := x11PropertyWrite{window: f.window, property: f.atoms["XdndTypeList"], kind: x11TestAtomAtom, mode: x11TestModeReplace, format: 32, data: list}
	if err := f.source.changeProperty(write); err != nil {
		t.Fatal(err)
	}
	f.send("XdndEnter", f.window, xdndTestVersionWord|1, f.atoms["text/plain"], f.atoms["text/html"], f.atoms["image/png"])
	f.wantAccepted(f.position())
	f.drop()
	f.serve("text/uri-list", 8, []byte("file:///srv/a.png\n"))
	f.wantFinished(true)
	if got := f.delivery(); got.err != nil || !slices.Equal(got.files, []string{"/srv/a.png"}) {
		t.Fatalf("delivered %q, %v; want /srv/a.png", got.files, got.err)
	}
}

func TestX11DropRefusesWhatIsNotAFileDrop(t *testing.T) {
	cases := map[string]func(f *xdndFixture){
		"no file list offered": func(f *xdndFixture) {
			f.enter("text/plain", "image/png")
		},
		"the drag left the window": func(f *xdndFixture) {
			f.enter("text/uri-list")
			f.wantAccepted(f.position())
			f.send("XdndLeave", f.window)
		},
		"another source entered without files": func(f *xdndFixture) {
			f.enter("text/uri-list")
			f.wantAccepted(f.position())
			f.enter("text/plain")
		},
	}
	for name, drag := range cases {
		t.Run(name, func(t *testing.T) {
			f := startXDND(t)
			drag(f)
			if name != "the drag left the window" {
				if status, want := f.position(), [5]uint32{f.target, 0, 0, 0, 0}; status != want {
					t.Fatalf("XdndStatus %v, want the refusal %v", status, want)
				}
			}
			f.drop()
			f.wantFinished(false)
			f.wantNoDelivery()
		})
	}
}

func TestX11DropReportsTransfersItCannotAttach(t *testing.T) {
	oversize := binary.LittleEndian.AppendUint32(nil, transferLimit+1)
	cases := []struct {
		name   string
		kind   string
		format byte
		data   []byte
		want   error
	}{
		{"a remote file", "text/uri-list", 8, []byte("file:///tmp/a.png\r\nhttps://example.com/b.png\r\n"), ErrNotLocalFile},
		{"an empty list", "text/uri-list", 8, []byte("# only a comment\r\n"), ErrNotLocalFile},
		{"an incremental transfer above 32 MiB", "INCR", 32, oversize, ErrTransferTooLarge},
		{"a list that is not bytes", "text/uri-list", 32, []byte{1, 0, 0, 0}, ErrUnsupportedDrop},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := startXDND(t)
			f.enter("text/uri-list")
			f.wantAccepted(f.position())
			f.drop()
			f.serve(tc.kind, tc.format, tc.data)
			f.wantFinished(false)
			if got := f.delivery(); !errors.Is(got.err, tc.want) || len(got.files) != 0 {
				t.Fatalf("delivered %q, %v; want no file and %v", got.files, got.err, tc.want)
			}
		})
	}
}

func TestX11DropTargetStopsOnClose(t *testing.T) {
	display := startX11Server(t, withoutTCP)
	app := dialX11ForTest(t, display)
	target, err := app.createInputWindow(0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = app.internAtoms([]string{"PRIMARY"}); err != nil {
		t.Fatal(err)
	}
	drops, err := OpenX11DropTarget(display, target, func([]string, error) {})
	if err != nil {
		t.Fatal(err)
	}
	if err := drops.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-drops.done:
	default:
		t.Fatal("Close returned while the drop target still read from the X server")
	}
	if _, err := OpenX11DropTarget(display, 0x7fffffff, func([]string, error) {}); err == nil {
		t.Fatal("a window the X server does not know opened a drop target")
	}
}
