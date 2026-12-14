//go:build unix

package tui

import (
	"bytes"
	"encoding/base64"
	"errors"
	"image/png"
	"io"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"

	tea "charm.land/bubbletea/v2"
	"github.com/creack/pty"
)

func TestWelcomeMarkPTY(t *testing.T) {
	warmSignalPackage()
	for _, proto := range []tea.ImageProtocol{tea.ImageProtocolKitty, tea.ImageProtocolITerm2} {
		t.Run(proto.String(), func(t *testing.T) {
			written := captureWelcome(t, proto)
			before, after, found := strings.Cut(written, strings.Repeat("x", 70)+"visible")
			if !found || !strings.Contains(before, "dalgona") {
				t.Fatal("missing product name or full transcript row")
			}
			if strings.Contains(after, "a=T") || strings.Contains(after, "\x1b]1337;File=") {
				t.Fatal("graphic mark repainted over the transcript")
			}
			assertWelcomePNG(t, before, proto)
		})
	}
}

func captureWelcome(t *testing.T, proto tea.ImageProtocol) string {
	t.Helper()
	master, slave, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer master.Close()
	var output bytes.Buffer
	done := make(chan error, 1)
	go func() {
		_, err := io.Copy(&output, master)
		done <- err
	}()
	synctest.Test(t, func(t *testing.T) {
		record := new(recordedOutput)
		run := startRecordedWith(new(fakeCaller), 80, 24, io.MultiWriter(slave, record), tea.WithImageProtocol(proto))
		defer run.stop()
		synctest.Wait()
		run.send(func(m *model) {
			m.conn.product = "dalgona"
			m.screen.imgProto = "kitty"
			if proto == tea.ImageProtocolITerm2 {
				m.screen.imgProto = "iterm"
			}
			m.commitWelcome()
		})
		waitModel(t, run, "welcome image", func(m model) bool {
			return !m.out.settling && strings.Contains(record.String(), "iVBOR")
		})
		run.send(func(m *model) {
			m.commit("answer", []string{strings.Repeat("x", 70) + "visible"})
		})
		waitModel(t, run, "transcript printed", func(m model) bool {
			return strings.Contains(record.String(), "visible") && !m.out.printing
		})
	})
	if err := slave.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil && !errors.Is(err, syscall.EIO) {
		t.Fatal(err)
	}
	return output.String()
}

func assertWelcomePNG(t *testing.T, before string, proto tea.ImageProtocol) {
	t.Helper()
	head, data, ok := strings.Cut(before, "iVBOR")
	if !ok {
		t.Fatal("missing welcome PNG")
	}
	fields := []string{"f=100", "U=1", "c=4", "r=2"}
	erase := "d=I,a=d"
	if proto == tea.ImageProtocolITerm2 {
		fields = []string{"width=4", "height=2"}
		erase = "\x1b[J"
	}
	for _, field := range fields {
		if !strings.Contains(head, field) {
			t.Fatalf("missing %q before PNG: %q", field, head)
		}
	}
	if !strings.Contains(data, erase) {
		t.Fatalf("missing %q before first row", erase)
	}
	assertTransparentMark(t, "iVBOR"+data)
}

func assertTransparentMark(t *testing.T, payload string) {
	t.Helper()
	img, err := png.Decode(base64.NewDecoder(base64.StdEncoding, strings.NewReader(payload)))
	if err != nil {
		t.Fatal(err)
	}
	_, _, _, corner := img.At(0, 0).RGBA()
	_, _, _, center := img.At(20, 20).RGBA()
	if corner != 0 || center == 0 {
		t.Fatalf("mark alpha: corner %d, center %d", corner, center)
	}
}
