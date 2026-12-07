//go:build windows

package runner

import (
	"errors"
	"io/fs"
	"os"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/sys/windows"
)

func useRunFileRead(t *testing.T, read func(name string) ([]byte, error)) {
	t.Helper()
	runFileRead = read
	t.Cleanup(func() { runFileRead = os.ReadFile })
}

func TestReadCancelRetriesSharingViolation(t *testing.T) {
	held := &fs.PathError{Op: "open", Path: "cancel", Err: windows.ERROR_SHARING_VIOLATION}
	rows := []struct {
		name     string
		heldFor  int
		content  string
		want     Signal
		attempts int
	}{
		{"kill request behind one sharing violation", 1, "KILL\n", SignalKill, 2},
		{"term request behind one sharing violation", 1, "TERM\n", SignalTerm, 2},
		{"kill request with no violation", 0, "KILL\n", SignalKill, 1},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				attempts := 0
				useRunFileRead(t, func(string) ([]byte, error) {
					attempts++
					if attempts <= row.heldFor {
						return nil, held
					}
					return []byte(row.content), nil
				})
				signal, canceled := readCancel("run")
				if !canceled || signal != row.want || attempts != row.attempts {
					t.Fatalf("readCancel = %v, %v after %d reads; want %v, true after %d reads", signal, canceled, attempts, row.want, row.attempts)
				}
			})
		})
	}
}

func TestReadRunFileStopsAtDeadline(t *testing.T) {
	const specRetryWindow = time.Second
	cases := []struct {
		name      string
		secondEnd time.Duration
		wantFail  time.Duration
	}{
		{"second read ends before the deadline", specRetryWindow - replaceRetryInterval/2, specRetryWindow},
		{"second read ends after the deadline", specRetryWindow + replaceRetryInterval/2, specRetryWindow + replaceRetryInterval/2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) { checkReadRunFileStopsAtDeadline(t, tc.secondEnd, tc.wantFail) })
		})
	}
}

func checkReadRunFileStopsAtDeadline(t *testing.T, secondEnd, wantFail time.Duration) {
	t.Helper()
	held := &fs.PathError{Op: "open", Path: "pid", Err: windows.ERROR_SHARING_VIOLATION}
	attempts := 0
	var firstDone time.Time
	useRunFileRead(t, func(string) ([]byte, error) {
		attempts++
		switch attempts {
		case 1:
			firstDone = time.Now()
		case 2:
			time.Sleep(time.Until(firstDone.Add(secondEnd)))
		}
		return nil, held
	})
	_, err := readRunFile("pid")
	failedAt := time.Since(firstDone)
	if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		t.Fatalf("read held past the deadline: %v, want sharing violation", err)
	}
	if attempts != 2 {
		t.Fatalf("read attempts = %d, want 2: no attempt may start after the deadline", attempts)
	}
	if failedAt != wantFail {
		t.Fatalf("read failed %v after the first attempt, want %v", failedAt, wantFail)
	}
}
