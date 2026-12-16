package tui

import (
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestApprovalTypeaheadCannotAuthorizeAfterArming(t *testing.T) {
	t.Parallel()
	for _, elapsed := range []time.Duration{500 * time.Millisecond, 501 * time.Millisecond} {
		t.Run(elapsed.String(), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				run := startEmulated(80, 24, nil)
				defer run.stop()
				run.send(commandDone("seq 1"))
				run.waitFor(t, "initial output", func(h, s string) bool { return rowCount(h, s, "seq 1") == 1 })
				answers := make(chan requestAnswer, 2)
				opened := time.Now()
				run.send(commandApprovalRequest(answers))
				run.waitFor(t, "command approval", func(_, screen string) bool {
					return strings.Contains(screen, "go test ./...")
				})
				time.Sleep(time.Until(opened.Add(499 * time.Millisecond)))
				run.send(press('y', 0, "y"))
				synctest.Wait()
				time.Sleep(time.Until(opened.Add(elapsed)))
				synctest.Wait()
				select {
				case got := <-answers:
					t.Fatalf("guarded accept escaped at %s: %+v", elapsed, got)
				default:
				}
				run.send(press('n', 0, "n"))
				synctest.Wait()
				if len(answers) != 1 {
					t.Fatalf("at %s: %d answers, want only the fresh decline", elapsed, len(answers))
				}
				assertApprovalDecision(t, answers, "decline")
			})
		})
	}
}
