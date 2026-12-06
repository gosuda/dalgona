//go:build linux || freebsd || openbsd

package platform

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"
)

const (
	x11EventClientMessage = 33
	x11AtomAtom           = 4
	x11AtomWindow         = 33
	xdndVersion           = 5
	xdndTransferTimeout   = 30 * time.Second
)

var (
	ErrUnsupportedDrop = errors.New("the drop holds no file list; drop files from a file manager")
	errDropTimedOut    = errors.New("the drag source did not send the dropped files in time; drop the files again")
)

type X11DropTarget struct {
	transfer   x11Transfer
	window     uint32
	proxy      uint32
	aware      uint32
	proxyName  uint32
	typeList   uint32
	enter      uint32
	position   uint32
	status     uint32
	leave      uint32
	drop       uint32
	finished   uint32
	copyAction uint32
	uriList    uint32
	deliver    func(files []string, err error)
	source     uint32
	files      bool
	done       chan struct{}
}

func OpenX11DropTarget(display string, window uint32, deliver func(files []string, err error)) (*X11DropTarget, error) {
	conn, err := dialX11(display)
	if err != nil {
		return nil, err
	}
	t := &X11DropTarget{transfer: x11Transfer{conn: conn}, window: window, deliver: deliver, done: make(chan struct{})}
	if err := t.announce(); err != nil {
		return nil, errors.Join(fmt.Errorf("announce the window %#x as a drop target: %w", window, err), conn.close())
	}
	go t.serve()
	return t, nil
}

func (t *X11DropTarget) Close() error {
	err := t.transfer.conn.close()
	<-t.done
	return err
}

func (t *X11DropTarget) announce() error {
	conn := t.transfer.conn
	atoms, err := conn.internAtoms([]string{
		"XdndSelection", "INCR", "DALGONA_DROP", "XdndAware", "XdndProxy", "XdndTypeList", "XdndEnter",
		"XdndPosition", "XdndStatus", "XdndLeave", "XdndDrop", "XdndFinished", "XdndActionCopy", "text/uri-list",
	})
	if err != nil {
		return err
	}
	t.transfer.atom, t.transfer.incr, t.transfer.property = atoms[0], atoms[1], atoms[2]
	t.aware, t.proxyName, t.typeList, t.enter, t.position = atoms[3], atoms[4], atoms[5], atoms[6], atoms[7]
	t.status, t.leave, t.drop, t.finished, t.copyAction, t.uriList = atoms[8], atoms[9], atoms[10], atoms[11], atoms[12], atoms[13]
	if t.proxy, err = conn.createInputWindow(x11PropertyChangeMask); err != nil {
		return err
	}
	for _, window := range [...]uint32{t.proxy, t.window} {
		for _, write := range [...]x11PropertyWrite{
			{property: t.aware, kind: x11AtomAtom, data: binary.LittleEndian.AppendUint32(nil, xdndVersion)},
			{property: t.proxyName, kind: x11AtomWindow, data: binary.LittleEndian.AppendUint32(nil, t.proxy)},
		} {
			write.window, write.format = window, 32
			if err = conn.changeProperty(write); err != nil {
				return err
			}
		}
	}
	_, err = conn.readProperty(t.window, t.proxyName, nil)
	return err
}

func (t *X11DropTarget) serve() {
	defer close(t.done)
	for {
		event, err := t.transfer.conn.nextEvent()
		var refused *x11Error
		switch {
		case errors.As(err, &refused):
			continue
		case err != nil:
			return
		}
		if event[0]&x11EventCodeMask != x11EventClientMessage || event[1] != 32 {
			continue
		}
		var words [5]uint32
		for i := range words {
			words[i] = binary.LittleEndian.Uint32(event[12+4*i:])
		}
		t.handle(binary.LittleEndian.Uint32(event[8:]), words)
	}
}

func (t *X11DropTarget) handle(message uint32, words [5]uint32) {
	source := words[0]
	switch message {
	case t.enter:
		t.source, t.files = source, t.offersFiles(words)
	case t.position:
		if source == t.source {
			t.answer(source, t.status, t.verdict(t.files, 4))
		}
	case t.leave:
		if source == t.source {
			t.source, t.files = 0, false
		}
	case t.drop:
		t.receive(source, words[2])
	}
}

func (t *X11DropTarget) offersFiles(enter [5]uint32) bool {
	if enter[1]&1 == 0 {
		return slices.Contains(enter[2:], t.uriList)
	}
	t.transfer.conn.mark()
	list, err := t.transfer.conn.readProperty(enter[0], t.typeList, nil)
	if err != nil || list.format != 32 {
		return false
	}
	for atom := range slices.Chunk(list.value, 4) {
		if len(atom) == 4 && binary.LittleEndian.Uint32(atom) == t.uriList {
			return true
		}
	}
	return false
}

func (t *X11DropTarget) verdict(accepted bool, actionWord int) [5]uint32 {
	words := [5]uint32{t.window}
	if accepted {
		words[1], words[actionWord] = 1, t.copyAction
	}
	return words
}

func (t *X11DropTarget) answer(source, message uint32, words [5]uint32) {
	conn := t.transfer.conn
	request := binary.LittleEndian.AppendUint32(conn.begin(x11OpSendEvent, 0), source)
	request = binary.LittleEndian.AppendUint32(request, 0)
	request = append(request, x11EventClientMessage, 32, 0, 0)
	request = binary.LittleEndian.AppendUint32(request, source)
	request = binary.LittleEndian.AppendUint32(request, message)
	for _, word := range words {
		request = binary.LittleEndian.AppendUint32(request, word)
	}
	_ = conn.send(request)
}

func (t *X11DropTarget) receive(source, when uint32) {
	accepted := source == t.source && t.files
	t.source, t.files = 0, false
	if !accepted {
		t.answer(source, t.finished, t.verdict(false, 2))
		return
	}
	files, err := t.read(when)
	t.answer(source, t.finished, t.verdict(err == nil, 2))
	t.deliver(files, err)
}

func (t *X11DropTarget) read(when uint32) ([]string, error) {
	conn := t.transfer.conn
	conn.mark()
	if err := conn.conn.SetDeadline(time.Now().Add(xdndTransferTimeout)); err != nil {
		return nil, fmt.Errorf("bound the drop transfer time: %w; drop the files again", err)
	}
	data, err := t.transfer.convert(t.proxy, t.uriList, when)
	if cleared := conn.conn.SetDeadline(time.Time{}); err == nil && cleared != nil {
		err = fmt.Errorf("clear the drop transfer deadline: %w; drop the files again", cleared)
	}
	switch {
	case errors.Is(err, os.ErrDeadlineExceeded):
		return nil, errDropTimedOut
	case errors.Is(err, ErrUnsupportedPaste):
		return nil, ErrUnsupportedDrop
	case err != nil:
		return nil, err
	case data.format != 8:
		return nil, ErrUnsupportedDrop
	}
	return ParseURIList(string(data.value))
}
