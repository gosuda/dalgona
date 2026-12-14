package llmstub

import "testing"

func TestLivePIDRunningTreatsAProcessReapedBetweenProbesAsStopped(t *testing.T) {
	t.Parallel()
	const reaped = `probes=0
kill() { probes=$((probes + 1)); [ "$probes" -eq 1 ]; }
ps() { return 1; }
if live_pid_running 4242; then exit 1; fi
[ "$probes" -eq 2 ] || exit 2
kill() { return 0; }
live_pid_running 4242 || exit 3`
	if out, code := runLiveShell(t, nil, reaped); code != 0 {
		t.Fatalf("a process reaped after the first probe must count as stopped and a live one without ps as running: exit %d, %s", code, out)
	}
}
