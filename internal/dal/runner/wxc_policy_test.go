package runner

import (
	"encoding/json/v2"
	"slices"
	"strings"
	"testing"
)

func TestWXCPolicy_encodesV2WorkspaceWrite(t *testing.T) {
	wsPolicy, err := buildWXCPolicy(Sandbox{
		Mode:          SandboxWorkspaceWrite,
		Network:       NetworkDeny,
		WritableRoots: []string{`C:\work`, `C:\temp`},
	}, []string{`C:\readonly`}, true)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := encodeWXCPolicy(wsPolicy)
	if err != nil {
		t.Fatal(err)
	}
	var decoded wxcPolicy
	if unmarshalErr := json.Unmarshal(raw, &decoded); unmarshalErr != nil {
		t.Fatal(unmarshalErr)
	}
	if decoded.Version != 2 || decoded.Network != "deny" || !decoded.CaptureDenials {
		t.Fatalf("decoded workspace policy = %+v", decoded)
	}
	if !slices.Equal(decoded.ReadonlyPaths, []string{`C:\readonly`}) || !slices.Equal(decoded.ReadwritePaths, []string{`C:\work`, `C:\temp`}) {
		t.Fatalf("decoded paths = %+v", decoded)
	}
}

func TestWXCPolicy_encodesV2ReadOnly(t *testing.T) {
	roPolicy, err := buildWXCPolicy(Sandbox{
		Mode:          SandboxReadOnly,
		Network:       NetworkAllow,
		WritableRoots: []string{`C:\ignored`},
	}, []string{`C:\work`}, false)
	if err != nil {
		t.Fatal(err)
	}
	roRaw, err := encodeWXCPolicy(roPolicy)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(roRaw), `"readwritePaths":[]`) {
		t.Fatalf("read-only policy JSON = %s, want empty readwritePaths", roRaw)
	}
	if strings.Contains(string(roRaw), "captureDenials") {
		t.Fatalf("captureDenials=false should be omitted: %s", roRaw)
	}
}

func TestWXCPolicy_encodesNilPathsAsArrays(t *testing.T) {
	raw, err := encodeWXCPolicy(wxcPolicy{Version: 2, Network: "deny"})
	if err != nil {
		t.Fatal(err)
	}
	var decoded wxcPolicy
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.ReadonlyPaths == nil || decoded.ReadwritePaths == nil {
		t.Fatalf("missing or null path array: %s", raw)
	}
}

func TestWXCPolicy_rejectsInvalidUTF8(t *testing.T) {
	raw, err := encodeWXCPolicy(wxcPolicy{ReadonlyPaths: []string{"C:\\bad\xff"}})
	if err == nil || !strings.HasPrefix(err.Error(), "runner: encode wxc policy: ") || raw != nil {
		t.Fatalf("invalid policy path yielded %q, %v", raw, err)
	}
}

func TestWXCPolicy_rejectsInvalidInputs(t *testing.T) {
	if _, err := buildWXCPolicy(Sandbox{Mode: SandboxOff}, nil, false); err == nil {
		t.Fatal("buildWXCPolicy accepted SandboxOff")
	}
	if _, err := buildWXCPolicy(Sandbox{Mode: SandboxMode("bogus")}, nil, false); err == nil {
		t.Fatal("buildWXCPolicy accepted unknown mode")
	}
	if _, err := buildWXCPolicy(Sandbox{Mode: SandboxWorkspaceWrite, Network: NetworkMode("bogus")}, nil, false); err == nil {
		t.Fatal("buildWXCPolicy accepted unknown network")
	}
	if _, err := buildWXCPolicy(Sandbox{Mode: SandboxWorkspaceWrite, WritableRoots: []string{"C:\\bad\npath"}}, nil, false); err == nil {
		t.Fatal("buildWXCPolicy accepted control char path")
	}
}

func TestWXCProbe_acceptsNativeProcessContainerAndRejectsFallbacks(t *testing.T) {
	ok, err := parseWXCProbe([]byte(`{"supported":true,"backend":"ProcessContainer","version":"1.2.0"}`))
	if err != nil {
		t.Fatalf("valid ProcessContainer probe rejected: %v", err)
	}
	if ok.Backend != "ProcessContainer" || ok.Version != "1.2.0" {
		t.Fatalf("parsed probe = %+v", ok)
	}
	rejectCases := []struct {
		name string
		raw  string
	}{
		{"appcontainer", `{"supported":true,"backend":"AppContainer"}`},
		{"acl-fallback", `{"supported":true,"backend":"NTFS-ACL"}`},
		{"restricted-token", `{"supported":true,"backend":"RestrictedToken"}`},
		{"unsupported", `{"supported":false,"backend":"ProcessContainer","reason":"old windows build"}`},
		{"unknown-backend", `{"supported":true,"backend":"Custom"}`},
		{"malformed-json", `{not json`},
	}
	for _, tc := range rejectCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, parseErr := parseWXCProbe([]byte(tc.raw)); parseErr == nil {
				t.Fatalf("parseWXCProbe(%s) succeeded, want rejection", tc.raw)
			}
		})
	}
}

func TestWXCProbe_ignoresExtensionsAndNullMetadata(t *testing.T) {
	raw := []byte(`{
		"extension":{"backend":"AppContainer","features":[true,null]},
		"version":null,"reason":null,"supported":true,"backend":" ProcessContainer "
	} `)
	got, err := parseWXCProbe(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got != (wxcProbeResult{Supported: true, Backend: "ProcessContainer"}) {
		t.Fatalf("probe with extension and null metadata = %+v", got)
	}
}

func TestWXCProbe_nullMeansUnsupported(t *testing.T) {
	for _, tc := range []struct{ raw, reason string }{
		{`null`, "ProcessContainer unsupported"},
		{`{"supported":null,"backend":null,"reason":" old Windows build "}`, "old Windows build"},
	} {
		_, err := parseWXCProbe([]byte(tc.raw))
		if err == nil || err.Error() != "runner: wxc-exec probe unsupported: "+tc.reason {
			t.Errorf("parseWXCProbe(%s) = %v, want unsupported: %s", tc.raw, err, tc.reason)
		}
	}
}

func TestWXCProbe_rejectsInvalidWireData(t *testing.T) {
	for _, raw := range []string{
		`[]`,
		`{"supported":"true","backend":"ProcessContainer"}`,
		`{"supported":true,"backend":1}`,
		`{"supported":true,"backend":"ProcessContainer","version":[]}`,
		`{"supported":true,"backend":"ProcessContainer","reason":false}`,
		`{"supported":false,"supported":true,"backend":"ProcessContainer"}`,
		`{"supported":true,"backend":"ProcessContainer"} {}`,
		`{"supported":true,"backend":"ProcessContainer"}!`,
	} {
		got, err := parseWXCProbe([]byte(raw))
		if err == nil || !strings.HasPrefix(err.Error(), "runner: decode wxc-exec --probe: ") || got != (wxcProbeResult{}) {
			t.Errorf("parseWXCProbe(%s) = %+v, %v, want decode failure", raw, got, err)
		}
	}
}
