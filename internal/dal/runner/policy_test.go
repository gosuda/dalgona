package runner

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/hosttest"
)

func TestCompilePolicy_validatesEnumsFailClosed(t *testing.T) {
	dir := t.TempDir()
	if _, err := CompilePolicy(PolicyInput{Mode: SandboxMode("bogus"), Cwd: dir}); err == nil {
		t.Fatal("CompilePolicy accepted invalid mode")
	}
	if _, err := CompilePolicy(PolicyInput{Mode: SandboxWorkspaceWrite, Network: NetworkMode("bogus"), Cwd: dir}); err == nil {
		t.Fatal("CompilePolicy accepted invalid network")
	}
	if _, err := CompilePolicy(PolicyInput{Mode: SandboxWorkspaceWrite, Profile: SandboxProfile("bogus"), Cwd: dir}); err == nil {
		t.Fatal("CompilePolicy accepted invalid profile")
	}
}

func TestCompilePolicy_readOnlyHasEmptyRoots(t *testing.T) {
	dir := t.TempDir()
	compiled, err := CompilePolicy(PolicyInput{
		Mode:       SandboxReadOnly,
		Network:    NetworkDeny,
		Cwd:        dir,
		ExtraRoots: []string{dir},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(compiled.WritableRoots) != 0 {
		t.Fatalf("read-only WritableRoots = %q, want empty", compiled.WritableRoots)
	}
	if compiled.CacheDir != "" || compiled.TempDir != "" {
		t.Fatalf("read-only populated temp/cache: temp=%q cache=%q", compiled.TempDir, compiled.CacheDir)
	}
	if compiled.Mode != SandboxReadOnly || compiled.Network != NetworkDeny {
		t.Fatalf("compiled = %+v", compiled)
	}
}

func TestCompilePolicy_readOnlyRejectsInvalidCwd(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "plain.txt")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := CompilePolicy(PolicyInput{Mode: SandboxReadOnly, Cwd: file}); err == nil {
		t.Fatal("read-only accepted file as cwd")
	}
	if _, err := CompilePolicy(PolicyInput{Mode: SandboxReadOnly, Cwd: filepath.Join(dir, "missing")}); err == nil {
		t.Fatal("read-only accepted missing cwd")
	}
}

func TestCompilePolicy_strictProfileHasZeroImplicitTempOrCache(t *testing.T) {
	dir := t.TempDir()
	indexDir := filepath.Join(dir, "index")
	if err := os.Mkdir(indexDir, 0o700); err != nil {
		t.Fatal(err)
	}
	compiled, err := CompilePolicy(PolicyInput{
		Mode:       SandboxWorkspaceWrite,
		Profile:    ProfileStrict,
		Cwd:        dir,
		ExtraRoots: []string{indexDir},
	})
	if err != nil {
		t.Fatal(err)
	}
	want, err := filepath.EvalSymlinks(indexDir)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(compiled.WritableRoots, []string{want}) {
		t.Fatalf("strict WritableRoots = %q, want [%q]", compiled.WritableRoots, want)
	}
	if compiled.TempDir != "" || compiled.CacheDir != "" || len(compiled.EnvOverrides) != 0 {
		t.Fatalf("strict profile leaked temp/cache/env: temp=%q cache=%q env=%q", compiled.TempDir, compiled.CacheDir, compiled.EnvOverrides)
	}
}

func TestCompilePolicy_workspaceExpandsTildeAndRelativeAndSkipsMissing(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home")
	work := filepath.Join(base, "work")
	relTarget := filepath.Join(work, "sub")
	homeTarget := filepath.Join(home, "extra")
	for _, p := range []string{home, work, relTarget, homeTarget} {
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	hosttest.SetDirs(t, hosttest.Dirs{Home: home, Cache: filepath.Join(home, "cache")})
	compiled, err := CompilePolicy(PolicyInput{
		Mode:       SandboxWorkspaceWrite,
		Cwd:        work,
		ExtraRoots: []string{"~/extra", "sub", "missing-optional"},
	})
	if err != nil {
		t.Fatal(err)
	}
	wantHomeTarget, _ := filepath.EvalSymlinks(homeTarget)
	wantRelTarget, _ := filepath.EvalSymlinks(relTarget)
	for _, want := range []string{wantHomeTarget, wantRelTarget} {
		if !slices.Contains(compiled.WritableRoots, want) {
			t.Fatalf("WritableRoots = %q, missing %q", compiled.WritableRoots, want)
		}
	}
	if len(compiled.SkippedRoots) != 1 || compiled.SkippedRoots[0].Path != "missing-optional" {
		t.Fatalf("SkippedRoots = %+v, want missing-optional", compiled.SkippedRoots)
	}
	if !strings.HasSuffix(compiled.CacheDir, filepath.Join("dalgona", "sandbox-cache")) {
		t.Fatalf("CacheDir = %q, want scoped dalgona/sandbox-cache", compiled.CacheDir)
	}
}

func TestCompilePolicy_unwritableOrMissingHomeFallsBackToTempCache(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX chmod 0500 home test")
	}
	if os.Geteuid() == 0 {
		t.Skip("root bypasses 0500 directory permissions")
	}
	work := t.TempDir()
	t.Run("missing-home", func(t *testing.T) {
		t.Setenv("HOME", "")
		t.Setenv("XDG_CACHE_HOME", "")
		compiled, err := CompilePolicy(PolicyInput{Mode: SandboxWorkspaceWrite, Cwd: work})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(compiled.CacheDir, "dalgona-sandbox-cache-") {
			t.Fatalf("CacheDir = %q, want temp fallback", compiled.CacheDir)
		}
	})
	t.Run("unwritable-cache-home", func(t *testing.T) {
		locked := filepath.Join(t.TempDir(), "locked")
		if err := os.Mkdir(locked, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(locked, 0o700) }) //nolint:gosec // restore temp dir permissions for cleanup
		t.Setenv("HOME", locked)
		t.Setenv("XDG_CACHE_HOME", locked)
		compiled, err := CompilePolicy(PolicyInput{Mode: SandboxWorkspaceWrite, Cwd: work})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(compiled.CacheDir, "dalgona-sandbox-cache-") {
			t.Fatalf("CacheDir = %q, want temp fallback", compiled.CacheDir)
		}
	})
}

func TestCompilePolicy_conditionalEnvSteering(t *testing.T) {
	work := t.TempDir()
	insideTmp := filepath.Join(work, "my-tmp")
	if err := os.Mkdir(insideTmp, 0o700); err != nil {
		t.Fatal(err)
	}
	outsideModCache := filepath.Join(t.TempDir(), "gomodcache")
	env := []string{
		"TMPDIR=" + insideTmp,
		"TEMP=/",
		"XDG_CACHE_HOME=/etc",
		"GOMODCACHE=" + outsideModCache,
	}
	compiled, err := CompilePolicy(PolicyInput{Mode: SandboxWorkspaceWrite, Cwd: work, Env: env})
	if err != nil {
		t.Fatal(err)
	}
	requireEnvOverride(t, compiled.EnvOverrides, "TMPDIR", "")
	requireEnvOverride(t, compiled.EnvOverrides, "TEMP", compiled.TempDir)
	requireEnvOverride(t, compiled.EnvOverrides, "XDG_CACHE_HOME", compiled.CacheDir)
	requireEnvOverride(t, compiled.EnvOverrides, "GOCACHE", filepath.Join(compiled.CacheDir, "go-build"))
	requireEnvOverride(t, compiled.EnvOverrides, "GOMODCACHE", "")
	for _, key := range []string{"npm_config_cache", "PIP_CACHE_DIR", "UV_CACHE_DIR", "TMP"} {
		if environmentValue(compiled.EnvOverrides, key) == "" {
			t.Fatalf("missing override for unset %s: %q", key, compiled.EnvOverrides)
		}
	}
	if slices.Contains(compiled.WritableRoots, outsideModCache) {
		t.Fatalf("GOMODCACHE leaked into WritableRoots: %q", compiled.WritableRoots)
	}
}

func requireEnvOverride(t *testing.T, overrides []string, key, want string) {
	t.Helper()
	if got := environmentValue(overrides, key); got != want {
		t.Fatalf("%s override = %q, want %q (all=%q)", key, got, want, overrides)
	}
}

func TestCompilePolicy_rejectsSpoofedGitFile(t *testing.T) {
	base := t.TempDir()
	work := filepath.Join(base, "work")
	fakeTarget := filepath.Join(base, "not-a-repo")
	fakeWorktrees := filepath.Join(fakeTarget, "worktrees", "wt1")
	for _, p := range []string{work, fakeWorktrees} {
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	writeGitMetadata(t, fakeWorktrees, "gitdir", filepath.Join(work, ".git"))
	writeGitMetadata(t, fakeWorktrees, "commondir", "../..")
	writeGitMetadata(t, work, ".git", "gitdir: "+fakeWorktrees)
	compiled, err := CompilePolicy(PolicyInput{Mode: SandboxWorkspaceWrite, Cwd: work})
	if err != nil {
		t.Fatal(err)
	}
	resolvedFake, _ := filepath.EvalSymlinks(fakeTarget)
	if slices.Contains(compiled.WritableRoots, resolvedFake) {
		t.Fatalf("spoofed .git added non-git dir %q to WritableRoots", resolvedFake)
	}
}

func TestCompilePolicy_linkedWorktreeRequiresMatchingMetadata(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(base, "current tree")
	cwd := filepath.Join(work, "sub")
	other := filepath.Join(base, "other")
	common := filepath.Join(base, "repo.git")
	admin := filepath.Join(common, "worktrees", "wt")
	unrelated := filepath.Join(base, "unrelated.git")
	for _, dir := range []string{cwd, other, admin, filepath.Join(common, "objects"), filepath.Join(unrelated, "objects")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range []string{common, unrelated, admin} {
		writeGitMetadata(t, dir, "HEAD", "ref: refs/heads/main")
	}
	writeGitMetadata(t, work, ".git", "gitdir: ../repo.git/worktrees/wt")
	writeGitMetadata(t, other, ".git", "gitdir: "+admin)
	for _, tc := range []struct {
		name       string
		backlink   string
		commonDir  string
		wantCommon bool
	}{
		{"missing backlink", "", "../..", false},
		{"another worktree", filepath.Join(other, ".git"), "../..", false},
		{"relative links from nested cwd", "../../../current tree/.git", "../..", true},
		{"absolute backlink", filepath.Join(work, ".git"), common, true},
		{"unrelated common directory", filepath.Join(work, ".git"), unrelated, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setWorktreeLinks(t, admin, tc.backlink, tc.commonDir)
			compiled, err := CompilePolicy(PolicyInput{Mode: SandboxWorkspaceWrite, Cwd: cwd})
			if err != nil {
				t.Fatal(err)
			}
			if slices.Contains(compiled.WritableRoots, common) != tc.wantCommon || slices.Contains(compiled.WritableRoots, unrelated) {
				t.Fatalf("WritableRoots = %q, want current common directory present=%t and unrelated directory absent", compiled.WritableRoots, tc.wantCommon)
			}
		})
	}
}

func setWorktreeLinks(t *testing.T, admin, backlink, commonDir string) {
	t.Helper()
	if backlink != "" {
		writeGitMetadata(t, admin, "gitdir", backlink)
		t.Cleanup(func() {
			if err := os.Remove(filepath.Join(admin, "gitdir")); err != nil {
				t.Error(err)
			}
		})
	}
	writeGitMetadata(t, admin, "commondir", commonDir)
}

func writeGitMetadata(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestDetectOuterSandbox(t *testing.T) {
	noStat := func(string) error { return fs.ErrNotExist }
	noRead := func(string) ([]byte, error) { return nil, fs.ErrNotExist }
	statOnly := func(target string) func(string) error {
		return func(p string) error {
			if p == target {
				return nil
			}
			return fs.ErrNotExist
		}
	}
	cgroupRead := func(p string) ([]byte, error) {
		if p == "/proc/1/cgroup" {
			return []byte("0::/kubepods.slice/pod123\n"), nil
		}
		return nil, errors.New("missing")
	}
	cases := []struct {
		name   string
		env    string
		stat   func(string) error
		read   func(string) ([]byte, error)
		wantOK bool
		want   string
	}{
		{"env", "1", noStat, noRead, true, "DALGONA_OUTER_SANDBOX=1"},
		{"dockerenv", "", statOnly("/.dockerenv"), noRead, true, "/.dockerenv"},
		{"containerenv", "", statOnly("/run/.containerenv"), noRead, true, "/run/.containerenv"},
		{"cgroup", "", noStat, cgroupRead, true, "cgroup:kubepods"},
		{"clean", "", noStat, noRead, false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ok, reason := detectOuterSandbox(tc.env, tc.stat, tc.read)
			if ok != tc.wantOK || reason != tc.want {
				t.Fatalf("detectOuterSandbox = (%v, %q), want (%v, %q)", ok, reason, tc.wantOK, tc.want)
			}
		})
	}
}

func TestClassifyDenial_nilCases(t *testing.T) {
	policy := Sandbox{Mode: SandboxWorkspaceWrite, WritableRoots: []string{"/workspace"}}
	if got := ClassifyDenial(0, []byte("Permission denied"), policy); got != nil {
		t.Fatalf("exit 0 returned %+v, want nil", got)
	}
	if got := ClassifyDenial(1, []byte("Permission denied"), Sandbox{Mode: SandboxOff}); got != nil {
		t.Fatalf("SandboxOff returned %+v, want nil", got)
	}
}

func TestClassifyDenial_formatsPOSIXWin32AndMXC(t *testing.T) {
	ws := Sandbox{Mode: SandboxWorkspaceWrite, WritableRoots: []string{"/workspace"}}
	cases := []struct {
		name       string
		output     string
		policy     Sandbox
		wantKind   string
		wantDir    string
		wantSubstr string
	}{
		{"posix", "touch: cannot touch '/etc/forbidden': Permission denied\n", ws, "filesystem-or-sandbox-denied", "/etc", "[sandbox]"},
		{"win32", `Error 0x80070005 accessing C:\Users\alice\secret.txt`, ws, "win32-access-denied", `C:\Users\alice`, "[sandbox]"},
		{"sec-cred", "SEC_E_NO_CREDENTIALS during handshake", ws, "win32-no-credentials", "", "[sandbox]"},
		{"mxc", `{"denials":[{"path":"/opt/locked/file.txt","operation":"write","status":"denied"}]}`, ws, "mxc-denial", "/opt/locked", "[sandbox]"},
		{"read-only", "open /workspace/a.txt: EPERM", Sandbox{Mode: SandboxReadOnly}, "filesystem-or-sandbox-denied", "/workspace", "read-only"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ClassifyDenial(1, []byte(tc.output), tc.policy)
			if got == nil {
				t.Fatalf("ClassifyDenial returned nil for %q", tc.output)
			}
			wantDir := filepath.FromSlash(tc.wantDir)
			if got.Kind != tc.wantKind || got.BlockedDir != wantDir || !strings.Contains(got.Hint, tc.wantSubstr) {
				t.Fatalf("diagnosis = %+v, want kind=%q dir=%q hint~=%q", got, tc.wantKind, wantDir, tc.wantSubstr)
			}
		})
	}
}

func TestClassifyDenial_MXCSelectsFirstOutsidePath(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	policy := Sandbox{Mode: SandboxWorkspaceWrite, WritableRoots: []string{root}}
	line := `{"extra":{"path":false},"deni\u0061ls":[null,{},{"path":null},{"path":""},` +
		`{"path":` + strconv.Quote(filepath.Join(root, "allowed.txt")) + `},` +
		`{"p\u0061th":"C:\\locked\\first.txt","operation":null,"status":null,"extra":[{"status":false}]},` +
		`{"path":"C:\\other\\second.txt"}]}`
	got := ClassifyDenial(1, []byte(line), policy)
	if got == nil || got.Kind != "mxc-denial" || got.RawPath != `C:\locked\first.txt` || got.BlockedDir != `C:\locked` {
		t.Fatalf("diagnosis = %+v, want first path outside writable roots", got)
	}
}

func TestClassifyDenial_MXCRejectsMalformedReports(t *testing.T) {
	policy := Sandbox{Mode: SandboxReadOnly}
	const prefix = `{"denials":[{"path":"/locked/file"}`
	for _, line := range []string{
		prefix + `,false]}`,
		prefix + `,{"path":1}]}`,
		prefix + `,{"operation":[]}]}`,
		prefix + `,{"status":false}]}`,
		prefix + `,{"path":"a","p\u0061th":"b"}]}`,
		prefix + `],"extra":{"x":1,"x":2}}`,
		prefix + `],"deni\u0061ls":[{"path":"/other/file"}]}`,
		prefix + `]`,
		prefix + `]} {}`,
		prefix + `]} trailing`,
		prefix + ",{\"status\":\"\xff\"}]}",
		prefix + "],\"extra\":\"\xff\"}",
		prefix + `],"extra":"\ud800"}`,
	} {
		if got := ClassifyDenial(1, []byte(line), policy); got != nil {
			t.Errorf("ClassifyDenial(%q) = %+v, want nil", line, got)
		}
	}
}

func TestShimSandboxModeMatchesPolicyDefault(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want SandboxMode
	}{
		{raw: "", want: SandboxWorkspaceWrite},
		{raw: string(SandboxReadOnly), want: SandboxReadOnly},
		{raw: string(SandboxOff), want: SandboxOff},
	} {
		t.Setenv(sandboxModeEnvironment, tc.raw)
		got, err := currentSandbox()
		if err != nil || got.Mode != tc.want {
			t.Fatalf("mode %q: got %q, %v, want %q", tc.raw, got.Mode, err, tc.want)
		}
		compiled, err := CompilePolicy(PolicyInput{Mode: SandboxMode(tc.raw), Cwd: t.TempDir()})
		if err != nil || compiled.Mode != got.Mode {
			t.Fatalf("mode %q: policy %q, %v, shim %q", tc.raw, compiled.Mode, err, got.Mode)
		}
	}
	t.Setenv(sandboxModeEnvironment, "bogus")
	if _, err := currentSandbox(); err == nil {
		t.Fatal("currentSandbox accepted an unknown mode")
	}
}
