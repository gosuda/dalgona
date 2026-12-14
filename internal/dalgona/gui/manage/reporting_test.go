//go:build gui

package manage

import (
	"cmp"
	"encoding/json/jsontext"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"

	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func TestDiagnosticsWaitForAnExplicitRunAndKeepTheirTarget(t *testing.T) {
	r := newRig(t)
	r.connect(remoteEndpoint)
	p := r.panels.Diagnostics
	r.life.diag = []DiagnosticRow{{Status: "ok", Check: "config", Detail: "settings.toml parsed"}}
	r.daemon.onAt(remoteEndpoint, rpc.MethodDiagnosticsRun, func(c call) (any, error) {
		return rpc.DiagnosticsRunResult{Rows: []rpc.DiagnosticRow{{Status: "fail", Check: "provider", Detail: "remote provider refused"}}, ExitCode: 1}, nil
	})
	p.Opened(shell.Route{Panel: "doctor", Thread: state.ThreadKey{Endpoint: localEndpoint}})
	r.settle(p, &p.work)
	if len(r.life.diags) != 0 || len(r.daemon.sent(rpc.MethodDiagnosticsRun)) != 0 {
		t.Fatal("opening diagnostics must not run checks")
	}
	r.click(p, "Run local checks")
	r.settle(p, &p.work)
	if len(r.life.diags) != 1 || r.life.diags[0] {
		t.Fatalf("a disconnected local endpoint must run the lifecycle Diagnose offline; got %v", r.life.diags)
	}
	r.mustShow("OK · config · settings.toml parsed")
	r.mustShow("Exit code 0")
	r.click(p, "Diagnose builder · Connected")
	r.click(p, "Run online checks")
	r.settle(p, &p.work)
	runs := r.daemon.sent(rpc.MethodDiagnosticsRun)
	if len(runs) != 1 || runs[0].link.Endpoint != remoteEndpoint || !params[rpc.DiagnosticsRunParams](t, runs[0]).Online {
		t.Fatalf("online checks %+v; want one online run on builder", runs)
	}
	if len(r.life.diags) != 1 {
		t.Fatal("remote checks must not fall back to local diagnostics")
	}
	r.mustShow("Failed · provider · remote provider refused")
	r.mustShow("Exit code 1")
	r.mustHide("settings.toml parsed")
}

func TestDiagnosticsCancelShowsNoResultAndARerunReplacesIt(t *testing.T) {
	r := newRig(t)
	r.connect(remoteEndpoint)
	p := r.panels.Diagnostics
	gate := r.daemon.gate(rpc.MethodDiagnosticsRun)
	r.daemon.onAt(remoteEndpoint, rpc.MethodDiagnosticsRun, func(call) (any, error) {
		return rpc.DiagnosticsRunResult{Rows: []rpc.DiagnosticRow{{Status: "warn", Check: "provider", Detail: "slow answer"}}}, nil
	})
	p.Opened(shell.Route{Panel: "doctor", Thread: state.ThreadKey{Endpoint: remoteEndpoint}})
	r.settle(p, &p.work)
	r.click(p, "Run online checks")
	r.frame(p)
	r.mustShow("Running Online checks for builder")
	r.click(p, "Stop checks")
	r.settle(p, &p.work)
	r.mustShow("Checks stopped; no result is shown as complete.")
	for _, absent := range []string{"Exit code", "Copy diagnostics", "Export diagnostics", "slow answer", "Stop checks"} {
		r.mustHide(absent)
	}
	if len(r.life.diags) != 0 {
		t.Fatal("a cancelled remote run fell back to local diagnostics")
	}
	close(gate)
	r.click(p, "Run online checks")
	r.settle(p, &p.work)
	r.mustShow("Warning · provider · slow answer")
	r.mustShow("Exit code 0")
	r.mustHide("Checks stopped")
	if runs := r.daemon.sent(rpc.MethodDiagnosticsRun); len(runs) != 2 || runs[1].link.Endpoint != remoteEndpoint {
		t.Fatalf("diagnostic runs %+v; want the cancelled run and one rerun on builder", runs)
	}
}

func TestDiagnosticsCopyCarriesTheOrderedRowsAndTheExitCode(t *testing.T) {
	r := newRig(t)
	p := r.panels.Diagnostics
	r.life.diag = []DiagnosticRow{{Status: "ok", Check: "config", Detail: "settings.toml parsed"}, {Status: "fail", Check: "daemon", Detail: "not running"}}
	p.Opened(shell.Route{Panel: "doctor", Thread: state.ThreadKey{Endpoint: localEndpoint}})
	r.settle(p, &p.work)
	r.click(p, "Run local checks")
	r.settle(p, &p.work)
	r.mustShow("Exit code 1")
	r.click(p, "Copy diagnostics")
	want := "dalgona diagnostics for " + string(localEndpoint) + " (local)\nok\tconfig\tsettings.toml parsed\nfail\tdaemon\tnot running\nexit code 1\n"
	if _, copied, ok := r.router.WriteClipboard(); !ok || string(copied) != want {
		t.Fatalf("copied %q (%v), want %q", copied, ok, want)
	}
	r.frame(p)
	r.mustShow("Copied the masked diagnostics.")
}

func reportingRig(t *testing.T) *rig {
	r := newRig(t)
	r.connect(remoteEndpoint)
	r.daemon.on(rpc.MethodFailuresList, func(call) (any, error) { return rpc.FailuresListResult{}, nil })
	r.daemon.on(rpc.MethodAuthProviders, func(call) (any, error) { return rpc.AuthProvidersResponse{}, nil })
	r.daemon.on(rpc.MethodReportingRead, func(c call) (any, error) {
		method := params[rpc.ReportingReadParams](t, c).Method
		return rpc.ReportingState{Method: cmp.Or(method, "gh"), Available: true, ConsentText: "Send masked excerpts of " + cmp.Or(method, "gh") + " failures.", TextHash: "hash-" + cmp.Or(method, "gh"), Authorization: "ready"}, nil
	})
	p := r.panels.Failures
	p.Opened(shell.Route{Panel: "failures", Thread: remoteThread})
	r.settle(p, &p.work)
	return r
}

func TestReportingEnableRequiresTypedYesAndSendsTheShownHash(t *testing.T) {
	r := reportingRig(t)
	p := r.panels.Failures
	r.daemon.on(rpc.MethodReportingEnable, func(call) (any, error) {
		return rpc.ReportingEnableResult{ConsentReceipt: &rpc.ReportingConsentReceipt{SchemaVersion: 1, Method: "gh", TextHash: "hash-gh", Time: "2026-11-24T00:00:00.000Z"}, Authorization: "ready"}, nil
	})
	r.mustShow("Send masked excerpts of gh failures.")
	r.typeInto(p, "Type yes to agree to the text above", "Yes")
	if !r.button("Enable reporting").Desc.Disabled {
		t.Fatal("only the exact word yes may enable reporting")
	}
	r.click(p, "Enable reporting")
	r.settle(p, &p.work)
	if n := len(r.daemon.sent(rpc.MethodReportingEnable)); n != 0 {
		t.Fatalf("a mistyped confirmation sent %d enables", n)
	}
	r.typeInto(p, "Type yes to agree to the text above", "yes")
	r.click(p, "Enable reporting")
	r.settle(p, &p.work)
	sent := r.daemon.sent(rpc.MethodReportingEnable)
	if len(sent) != 1 {
		t.Fatalf("enable sent %d times", len(sent))
	}
	got := params[rpc.ReportingEnableParams](t, sent[0])
	if got.Method != "gh" || got.TextHash != "hash-gh" || got.Confirmation != "yes" || got.OperationID == "" || sent[0].link.Endpoint != remoteEndpoint {
		t.Fatalf("enable request %+v on %s", got, sent[0].link.Endpoint)
	}
	r.mustShow("Consent receipt stored")
}

func TestReportingMethodChangeAsksForFreshConsentAndDisableKeepsIssues(t *testing.T) {
	r := reportingRig(t)
	p := r.panels.Failures
	r.daemon.on(rpc.MethodReportingDisable, func(call) (any, error) {
		return rpc.ReportingDisableResult{QueuedReportsDeleted: true}, nil
	})
	r.typeInto(p, "Type yes to agree to the text above", "yes")
	r.click(p, "Report with app")
	r.settle(p, &p.work)
	r.mustShow("Send masked excerpts of app failures.")
	if p.report.confirm.text() != "" {
		t.Fatal("changing the method must discard the earlier confirmation")
	}
	r.click(p, "Disable reporting")
	r.settle(p, &p.work)
	if len(r.daemon.sent(rpc.MethodReportingDisable)) != 1 {
		t.Fatal("Disable must call dalgona/reporting/disable")
	}
	r.mustShow("Issues already published on GitHub stay published.")
}

const (
	maskedRecord  = `{"id":"f-1","time":"2026-11-20T10:00:00Z","class":"panic","tool":"shell","error":"boom at [MASKED]","stack":[{"function":"main.run","file":"run.go","line":12}],"args":"","output":"exit 2","contentFree":false,"reportable":true,"fingerprint":"ab12"}`
	removedRecord = `{"id":"f-2","time":"2026-11-21T11:00:00Z","class":"tool_error","tool":"","error":"","stack":[],"args":"","output":"","contentFree":true,"reportable":false}`
	firstRow      = "2026-11-20T10:00:00Z · panic · shell · reportable"
	removedRow    = "2026-11-21T11:00:00Z · tool_error · no tool · content removed"
)

func failuresRig(t *testing.T) *rig {
	t.Helper()
	r := newRig(t)
	r.connect(localEndpoint, remoteEndpoint)
	r.daemon.on(rpc.MethodAuthProviders, func(call) (any, error) { return rpc.AuthProvidersResponse{}, nil })
	r.daemon.on(rpc.MethodReportingRead, func(call) (any, error) {
		return rpc.ReportingState{Method: "gh", Enabled: true, Available: true, Authorization: "ready"}, nil
	})
	r.daemon.onAt(remoteEndpoint, rpc.MethodFailuresList, func(call) (any, error) {
		return rpc.FailuresListResult{Records: []rpc.FailureSummary{
			{ID: "f-1", Time: "2026-11-20T10:00:00Z", Class: "panic", Tool: "shell", Reportable: true},
			{ID: "f-2", Time: "2026-11-21T11:00:00Z", Class: "tool_error", ContentFree: true},
		}}, nil
	})
	r.daemon.onAt(remoteEndpoint, rpc.MethodFailuresRead, func(c call) (any, error) {
		switch params[rpc.FailureReadParams](t, c).ID {
		case "f-1":
			return jsontext.Value(maskedRecord), nil
		case "f-2":
			return jsontext.Value(removedRecord), nil
		}
		return nil, rpc.NativeKind(rpc.ErrorNotFound)
	})
	p := r.panels.Failures
	p.Opened(shell.Route{Panel: "failures", Thread: remoteThread})
	r.settle(p, &p.work)
	return r
}

func wantNoPublication(t *testing.T, r *rig) {
	t.Helper()
	for _, method := range []string{rpc.MethodReportingEnable, rpc.MethodReportingDisable, rpc.MethodAuthStart} {
		if n := len(r.daemon.sent(method)); n != 0 {
			t.Fatalf("viewing or exporting a record sent %s %d times", method, n)
		}
	}
}

func TestFailureRecordOpensOnItsEndpointAndShowsTheMaskedFields(t *testing.T) {
	r := failuresRig(t)
	p := r.panels.Failures
	r.mustShow(removedRow)
	r.click(p, firstRow)
	r.settle(p, &p.work)
	reads := r.daemon.sent(rpc.MethodFailuresRead)
	if len(reads) != 1 || reads[0].link.Endpoint != remoteEndpoint || params[rpc.FailureReadParams](t, reads[0]).ID != "f-1" {
		t.Fatalf("failures/read calls %+v; want f-1 once on builder", reads)
	}
	for _, want := range []string{"Record f-1 on builder", "2026-11-20T10:00:00Z · panic · shell", "Error: boom at [MASKED]", "Output: exit 2", "Arguments: unavailable", "main.run run.go:12"} {
		r.mustShow(want)
	}
	r.mustHide("content was removed")
	wantNoPublication(t, r)
}

func TestFailureRecordWithRemovedContentSaysSoAndAGoneRecordIsNamed(t *testing.T) {
	r := failuresRig(t)
	p := r.panels.Failures
	r.click(p, removedRow)
	r.settle(p, &p.work)
	r.mustShow("This record's content was removed by masking; only its metadata remains.")
	r.mustShow("Error: unavailable")
	r.mustShow("Output: unavailable")
	r.daemon.onAt(remoteEndpoint, rpc.MethodFailuresRead, func(call) (any, error) { return nil, rpc.NativeKind(rpc.ErrorNotFound) })
	r.click(p, firstRow)
	r.settle(p, &p.work)
	r.mustShow("The record is gone; it was removed after the list loaded.")
	r.mustHide("Record f-2 on builder")
	r.mustHide("Export record")
}

func exportTarget(t *testing.T, name string) (target, witness string) {
	t.Helper()
	dir := t.TempDir()
	target, witness = filepath.Join(dir, name), filepath.Join(dir, "witness")
	if err := os.WriteFile(target, []byte("previous content"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(target, witness); err != nil {
		t.Fatal(err)
	}
	return target, witness
}

func wantAtomicExport(t *testing.T, target, witness, want string) {
	t.Helper()
	got, err := os.ReadFile(target)
	if err != nil || string(got) != want {
		t.Fatalf("exported %q (%v), want %q", got, err, want)
	}
	old, err := os.ReadFile(witness)
	if err != nil || string(old) != "previous content" {
		t.Fatalf("the export rewrote the previous file in place: its other link holds %q (%v)", old, err)
	}
	entries, err := os.ReadDir(filepath.Dir(target))
	if err != nil || len(entries) != 2 {
		t.Fatalf("the export left %d entries (%v) in the folder, want the file and its witness", len(entries), err)
	}
}

func (r *rig) lastDialog() platform.DialogRequest {
	r.t.Helper()
	r.dialogMu.Lock()
	defer r.dialogMu.Unlock()
	if len(r.dialogs) == 0 {
		r.t.Fatal("no dialog was requested")
	}
	return r.dialogs[len(r.dialogs)-1]
}

func TestFailureExportWritesTheMaskedRecordAtomicallyAndEnablesNothing(t *testing.T) {
	r := failuresRig(t)
	p := r.panels.Failures
	r.click(p, firstRow)
	r.settle(p, &p.work)
	r.click(p, "Export record")
	r.settle(p, &p.work)
	r.mustHide("Export failed")
	r.mustHide("Exported the masked record")
	target, witness := exportTarget(t, "record.json")
	r.chosen = target
	r.click(p, "Export record")
	r.settle(p, &p.work)
	r.mustShow("Exported the masked record. Exporting never enables reporting.")
	wantAtomicExport(t, target, witness, maskedRecord)
	req := r.lastDialog()
	if req.Kind != platform.DialogSaveFile || req.SuggestedName != "dalgona-failure-f-1.json" || len(req.Filters) != 1 || !slices.Equal(req.Filters[0].Extensions, []string{"json"}) || req.Check() != nil {
		t.Fatalf("save dialog %+v (%v); want the suggested record name with a json filter", req, req.Check())
	}
	wantNoPublication(t, r)
}

func TestDiagnosticsExportIsAtomicAndACancelledDialogIsNotAFailure(t *testing.T) {
	r := newRig(t)
	p := r.panels.Diagnostics
	r.life.diag = []DiagnosticRow{{Status: "warn", Check: "provider", Detail: "no key"}}
	p.Opened(shell.Route{Panel: "doctor", Thread: state.ThreadKey{Endpoint: localEndpoint}})
	r.settle(p, &p.work)
	r.click(p, "Run local checks")
	r.settle(p, &p.work)
	r.click(p, "Export diagnostics")
	r.settle(p, &p.work)
	r.mustHide("Export failed")
	r.mustHide("Exported the masked diagnostics.")
	target, witness := exportTarget(t, "report.txt")
	r.chosen = target
	r.click(p, "Export diagnostics")
	r.settle(p, &p.work)
	r.mustShow("Exported the masked diagnostics.")
	wantAtomicExport(t, target, witness, "dalgona diagnostics for "+string(localEndpoint)+" (local)\nwarn\tprovider\tno key\nexit code 0\n")
	if req := r.lastDialog(); req.SuggestedName != "dalgona-diagnostics.txt" || len(req.Filters) != 1 || !slices.Equal(req.Filters[0].Extensions, []string{"txt"}) {
		t.Fatalf("save dialog %+v; want the diagnostics name with a txt filter", req)
	}
}

func TestExportFiltersFollowTheSuggestedExtension(t *testing.T) {
	cases := map[string][]string{"a.json": {"json"}, "archive.tar.gz": {"gz"}, "Makefile": nil, "odd.*": nil, "trailing.": nil}
	for name, want := range cases {
		var got []string
		for _, f := range exportFilters(name) {
			got = append(got, f.Extensions...)
		}
		req := platform.DialogRequest{Kind: platform.DialogSaveFile, Title: "Export " + name, SuggestedName: name, Filters: exportFilters(name)}
		if !slices.Equal(got, want) || req.Check() != nil {
			t.Fatalf("%s: filter extensions %v (%v), want %v in a valid request", name, got, req.Check(), want)
		}
	}
}

func TestFailedDisableStaysVisibleAndIsNotShownAsOff(t *testing.T) {
	r := failuresRig(t)
	p := r.panels.Failures
	r.daemon.on(rpc.MethodReportingDisable, func(call) (any, error) { return nil, rpc.NativeKind(rpc.ErrorPermissionDenied) })
	r.click(p, "Disable reporting")
	r.settle(p, &p.work)
	if n := len(r.daemon.sent(rpc.MethodReportingDisable)); n != 1 {
		t.Fatalf("disable sent %d times, want 1", n)
	}
	r.mustShow("Permission was declined or revoked. Request access before retrying.")
	r.mustShow("Reporting is on with method gh.")
	r.mustHide("Reporting is off")
	for _, a := range r.announced {
		if strings.Contains(a.Text, "disabled") {
			t.Fatalf("a failed disable announced %q", a.Text)
		}
	}
}

func reporterRig(t *testing.T, targets ...rpc.AuthDescriptor) *rig {
	t.Helper()
	r := failuresRig(t)
	p := r.panels.Failures
	r.daemon.on(rpc.MethodReportingRead, func(c call) (any, error) {
		return rpc.ReportingState{Method: cmp.Or(params[rpc.ReportingReadParams](t, c).Method, "gh"), Available: true, Authorization: "required"}, nil
	})
	r.daemon.on(rpc.MethodAuthProviders, func(call) (any, error) { return rpc.AuthProvidersResponse{Targets: targets}, nil })
	r.mustHide("Reporter App sign-in")
	r.click(p, "Report with app")
	r.settle(p, &p.work)
	r.settle(p, &p.work)
	r.mustShow("Reporter App sign-in")
	return r
}

var (
	reporterApp   = rpc.AuthTarget{Kind: "reporter", ID: "failure-reporting"}
	decoyProvider = rpc.AuthDescriptor{Target: rpc.AuthTarget{Kind: "provider", ID: "failure-reporting"}, DisplayName: "Decoy provider", Flows: []string{rpc.AuthFlowAPIKey}}
)

func TestReporterAppSignInBindsTheReporterTarget(t *testing.T) {
	r := reporterRig(t, decoyProvider, rpc.AuthDescriptor{Target: reporterApp, DisplayName: "Reporter App", Flows: []string{rpc.AuthFlowDeviceCode}})
	p := r.panels.Failures
	r.daemon.on(rpc.MethodAuthStart, func(call) (any, error) {
		return rpc.AuthStatus{TransactionID: "tx-1", Target: reporterApp, State: "failed"}, nil
	})
	r.mustHide("Sign in with API key")
	r.click(p, "Sign in with Device code")
	r.settle(p, &p.work)
	starts := r.daemon.sent(rpc.MethodAuthStart)
	if len(starts) != 1 || starts[0].link.Endpoint != remoteEndpoint {
		t.Fatalf("auth/start calls %+v; want one on builder", starts)
	}
	if got := params[rpc.AuthStartParams](t, starts[0]); got.Target != reporterApp || got.Flow != rpc.AuthFlowDeviceCode || got.CallbackMode != "device" {
		t.Fatalf("auth/start %+v; want the reporter target with the device flow", got)
	}
}

func TestReporterAppSignInNeverFallsBackToAnotherTarget(t *testing.T) {
	r := reporterRig(t, decoyProvider)
	r.mustShow("The daemon offers no sign-in target for Reporter App.")
	r.mustHide("Sign in with API key")
	if n := len(r.daemon.sent(rpc.MethodAuthStart)); n != 0 {
		t.Fatalf("a missing reporter target started %d sign-ins", n)
	}
	p := r.panels.Failures
	asked := len(r.daemon.sent(rpc.MethodAuthProviders))
	r.settle(p, &p.work)
	r.settle(p, &p.work)
	if n := len(r.daemon.sent(rpc.MethodAuthProviders)); n != asked {
		t.Fatalf("a missing reporter target asked for the providers %d more times", n-asked)
	}
}
