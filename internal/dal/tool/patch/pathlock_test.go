package patch

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/tool"
	"github.com/gosuda/dalgona/internal/dal/tool/snapshot"
)

func planProfile(t *testing.T, env tool.Env, style Style, input string) tool.Plan {
	t.Helper()
	args := []byte(`{"input":` + snapshot.JSONString(input) + `}`)
	plan, err := New(string(style)).Plan(t.Context(), tool.Call{ID: "call", Args: args}, boundEvidence(env, input))
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

func TestCommitRechecksItsPathsUnderTheirLocks(t *testing.T) {
	cases := []struct{ name, operations, locked, refusal string }{
		{"C12/source path", "PUT 1:\n+uno\n", "f.txt", "f.txt changed while you were approving. Nothing was written. Try again"},
		{"C12/rename endpoint", "MV g.txt\n", "g.txt", "patch: g.txt already exists"},
	}
	for _, item := range cases {
		eachProfile(t, item.name, func(t *testing.T, style Style) {
			f := newRowFixture(t, "one\ntwo\n")
			plan := planProfile(t, f.env, style, profileInput("f.txt", f.ref, item.operations))

			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			held := []string{filepath.Join(f.cwd, item.locked)}
			pathLocks.acquire(held)
			release := sync.OnceFunc(func() { pathLocks.release(held) })
			defer release()
			done := make(chan error, 1)
			go func() {
				_, err := plan.Apply(ctx)
				done <- err
			}()
			waitForPathContender(ctx, t, held[0], done)

			writeFixture(t, f.cwd, item.locked, "other thread\n")
			release()
			select {
			case err := <-done:
				if err == nil || !strings.HasSuffix(err.Error(), item.refusal) {
					t.Fatalf("commit after another writer took %s: %v, want %q", item.locked, err, item.refusal)
				}
			case <-ctx.Done():
				t.Fatalf("commit did not finish after unlocking %s: %v", item.locked, context.Cause(ctx))
			}
			if actual := readFixture(t, f.cwd, item.locked); actual != "other thread\n" {
				t.Fatalf("%s holds %q after the refused commit", item.locked, actual)
			}
		})
	}
}

func waitForPathContender(ctx context.Context, t *testing.T, path string, done <-chan error) {
	t.Helper()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case err := <-done:
			t.Fatalf("commit ended behind a held path lock: %v", err)
		case <-ctx.Done():
			t.Fatalf("commit never reached the held path %s: %v", path, context.Cause(ctx))
		case <-tick.C:
		}
		pathLocks.mu.Lock()
		contended := pathLocks.locks[path].users > 1
		pathLocks.mu.Unlock()
		if contended {
			return
		}
	}
}

func TestOneThreadWinsACommitRace(t *testing.T) {
	const source, threads = "one\ntwo\n", 8
	eachProfile(t, "C12", func(t *testing.T, style Style) {
		first, cwd := editTestEnv(t)
		writeFixture(t, cwd, "f.txt", source)
		plans := make([]tool.Plan, threads)
		for i := range plans {
			env := first
			env.Snapshots = snapshot.New()
			ref := seedReference(env, "f.txt", source, true)
			plans[i] = planProfile(t, env, style, profileInput("f.txt", ref, fmt.Sprintf("PUT 1:\n+thread %d\n", i)))
		}
		failures := make([]error, threads)
		var group sync.WaitGroup
		for i, plan := range plans {
			group.Go(func() { _, failures[i] = plan.Apply(t.Context()) })
		}
		group.Wait()
		winner := requireOneWinner(t, failures)
		if actual, want := readFixture(t, cwd, "f.txt"), fmt.Sprintf("thread %d\ntwo\n", winner); actual != want {
			t.Fatalf("f.txt holds %q, want %q", actual, want)
		}
	})
}

func requireOneWinner(t *testing.T, failures []error) int {
	t.Helper()
	winner := slices.IndexFunc(failures, func(err error) bool { return err == nil })
	if winner < 0 {
		t.Fatalf("no thread committed: %v", failures)
	}
	for i, err := range failures {
		if i != winner && (err == nil || !strings.HasSuffix(err.Error(), "f.txt changed while you were approving. Nothing was written. Try again")) {
			t.Fatalf("thread %d after thread %d committed: %v", i, winner, err)
		}
	}
	return winner
}

func TestLockPathsAreSortedAndIncludeRenameEndpoints(t *testing.T) {
	files := []*stagedFile{
		{absolute: "/w/c.txt", renameTo: "a.txt", renameAbs: "/w/a.txt"},
		{absolute: "/w/b.txt"},
		{absolute: "/w/c.txt"},
	}
	if got, want := lockPaths(files), []string{"/w/a.txt", "/w/b.txt", "/w/c.txt"}; !slices.Equal(got, want) {
		t.Fatalf("lock paths %v, want %v", got, want)
	}
}
