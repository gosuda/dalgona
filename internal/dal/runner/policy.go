package runner

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
)

type PolicyInput struct {
	Mode          SandboxMode
	Network       NetworkMode
	Profile       SandboxProfile
	Cwd           string
	ExtraRoots    []string
	DeniedSockets []string
	Env           []string
}

type CompiledPolicy struct {
	Mode          SandboxMode
	Network       NetworkMode
	Profile       SandboxProfile
	Cwd           string
	TempDir       string
	CacheDir      string
	WritableRoots []string
	SkippedRoots  []SkippedRoot
	DeniedSockets []string
	EnvOverrides  []string
	Confinement   EffectiveConfinement
}

func (p CompiledPolicy) Sandbox() Sandbox {
	return Sandbox{
		Mode:          p.Mode,
		Network:       p.Network,
		Profile:       p.Profile,
		WritableRoots: slices.Clone(p.WritableRoots),
		DeniedSockets: slices.Clone(p.DeniedSockets),
		CacheDir:      p.CacheDir,
		SkippedRoots:  slices.Clone(p.SkippedRoots),
	}
}

func CompilePolicy(input PolicyInput) (CompiledPolicy, error) {
	mode, err := normalizeSandboxMode(input.Mode)
	if err != nil {
		return CompiledPolicy{}, err
	}
	network, err := normalizeNetworkMode(input.Network)
	if err != nil {
		return CompiledPolicy{}, err
	}
	profile, err := normalizeSandboxProfile(input.Profile)
	if err != nil {
		return CompiledPolicy{}, err
	}
	caps := HostCapabilities()
	switch mode {
	case SandboxOff:
		return compileOffPolicy(input, network, profile, caps), nil
	case SandboxReadOnly:
		return compileReadOnlyPolicy(input, network, profile, caps)
	case SandboxWorkspaceWrite:
		return compileWorkspaceWritePolicy(input, network, profile, caps)
	}
	return CompiledPolicy{}, fmt.Errorf("runner: unsupported sandbox mode %q", mode)
}

func normalizeSandboxMode(mode SandboxMode) (SandboxMode, error) {
	if mode == "" {
		return SandboxWorkspaceWrite, nil
	}
	switch mode {
	case SandboxWorkspaceWrite, SandboxReadOnly, SandboxOff:
		return mode, nil
	}
	return "", fmt.Errorf("runner: unsupported sandbox mode %q", mode)
}

func normalizeNetworkMode(mode NetworkMode) (NetworkMode, error) {
	if mode == "" {
		return NetworkAllow, nil
	}
	switch mode {
	case NetworkAllow, NetworkDeny:
		return mode, nil
	}
	return "", fmt.Errorf("runner: unsupported network mode %q", mode)
}

func normalizeSandboxProfile(profile SandboxProfile) (SandboxProfile, error) {
	if profile == "" {
		return ProfileWorkspace, nil
	}
	switch profile {
	case ProfileWorkspace, ProfileStrict:
		return profile, nil
	}
	return "", fmt.Errorf("runner: unsupported sandbox profile %q", profile)
}

func compileOffPolicy(input PolicyInput, network NetworkMode, profile SandboxProfile, caps Capabilities) CompiledPolicy {
	return CompiledPolicy{
		Mode:          SandboxOff,
		Network:       network,
		Profile:       profile,
		Cwd:           input.Cwd,
		DeniedSockets: slices.Clone(input.DeniedSockets),
		Confinement: EffectiveConfinement{
			Engine:       caps.Backend,
			Mode:         SandboxOff,
			Network:      network,
			OuterSandbox: caps.OuterSandbox,
		},
	}
}

func compileReadOnlyPolicy(input PolicyInput, network NetworkMode, profile SandboxProfile, caps Capabilities) (CompiledPolicy, error) {
	cwd, err := resolveMandatoryDir(input.Cwd)
	if err != nil {
		return CompiledPolicy{}, err
	}
	confinement := EffectiveConfinement{
		Engine:        caps.Backend,
		Mode:          SandboxReadOnly,
		Network:       network,
		NetworkDetail: policyNetworkDetail(caps, network),
		OuterSandbox:  caps.OuterSandbox,
		Fallback:      !caps.Available,
	}
	return CompiledPolicy{
		Mode:          SandboxReadOnly,
		Network:       network,
		Profile:       profile,
		Cwd:           cwd,
		DeniedSockets: slices.Clone(input.DeniedSockets),
		Confinement:   confinement,
	}, nil
}

func compileWorkspaceWritePolicy(input PolicyInput, network NetworkMode, profile SandboxProfile, caps Capabilities) (CompiledPolicy, error) {
	switch profile {
	case ProfileStrict:
		return compileStrictPolicy(input, network, caps)
	case ProfileWorkspace:
		return compileWorkspaceProfilePolicy(input, network, caps)
	}
	return CompiledPolicy{}, fmt.Errorf("runner: unsupported sandbox profile %q", profile)
}

func compileStrictPolicy(input PolicyInput, network NetworkMode, caps Capabilities) (CompiledPolicy, error) {
	var cwd string
	if input.Cwd != "" {
		resolved, err := resolveMandatoryDir(input.Cwd)
		if err != nil {
			return CompiledPolicy{}, err
		}
		cwd = resolved
	}
	roots, skipped := resolveOptionalRoots(input.ExtraRoots, cwd)
	roots = dedupRoots(roots)
	confinement := EffectiveConfinement{
		Engine:        caps.Backend,
		Mode:          SandboxWorkspaceWrite,
		Network:       network,
		NetworkDetail: policyNetworkDetail(caps, network),
		WritableRoots: slices.Clone(roots),
		SkippedRoots:  slices.Clone(skipped),
		OuterSandbox:  caps.OuterSandbox,
		Fallback:      !caps.Available,
	}
	return CompiledPolicy{
		Mode:          SandboxWorkspaceWrite,
		Network:       network,
		Profile:       ProfileStrict,
		Cwd:           cwd,
		WritableRoots: roots,
		SkippedRoots:  skipped,
		DeniedSockets: slices.Clone(input.DeniedSockets),
		Confinement:   confinement,
	}, nil
}

func compileWorkspaceProfilePolicy(input PolicyInput, network NetworkMode, caps Capabilities) (CompiledPolicy, error) {
	cwd, err := resolveMandatoryDir(input.Cwd)
	if err != nil {
		return CompiledPolicy{}, err
	}
	tempDir, cacheDir, err := resolveTrustedTempAndCache()
	if err != nil {
		return CompiledPolicy{}, err
	}
	roots := make([]string, 0, len(input.ExtraRoots)+4)
	roots = append(roots, cwd, tempDir, cacheDir)
	if commonDir, ok := resolveLinkedGitCommonDir(cwd); ok {
		roots = append(roots, commonDir)
	}
	extra, skipped := resolveOptionalRoots(input.ExtraRoots, cwd)
	roots = dedupRoots(append(roots, extra...))
	overrides := computeEnvOverrides(input.Env, roots, tempDir, cacheDir)
	confinement := EffectiveConfinement{
		Engine:        caps.Backend,
		Mode:          SandboxWorkspaceWrite,
		Network:       network,
		NetworkDetail: policyNetworkDetail(caps, network),
		WritableRoots: slices.Clone(roots),
		SkippedRoots:  slices.Clone(skipped),
		OuterSandbox:  caps.OuterSandbox,
		Fallback:      !caps.Available,
	}
	return CompiledPolicy{
		Mode:          SandboxWorkspaceWrite,
		Network:       network,
		Profile:       ProfileWorkspace,
		Cwd:           cwd,
		TempDir:       tempDir,
		CacheDir:      cacheDir,
		WritableRoots: roots,
		SkippedRoots:  skipped,
		DeniedSockets: slices.Clone(input.DeniedSockets),
		EnvOverrides:  overrides,
		Confinement:   confinement,
	}, nil
}

func policyNetworkDetail(caps Capabilities, network NetworkMode) string {
	if network == NetworkDeny {
		return caps.NetworkDetail
	}
	return ""
}

func resolveMandatoryDir(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", errors.New("runner: working directory is required")
	}
	expanded, err := expandHostHome(raw)
	if err != nil {
		return "", fmt.Errorf("runner: expand working directory %s: %w", raw, err)
	}
	abs, err := filepath.Abs(expanded)
	if err != nil {
		return "", fmt.Errorf("runner: resolve working directory %s: %w", raw, err)
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("runner: resolve working directory %s: %w", raw, err)
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", fmt.Errorf("runner: stat working directory %s: %w", raw, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("runner: working directory %s is not a directory", raw)
	}
	return filepath.Clean(resolved), nil
}

func resolveOptionalRoots(extra []string, cwd string) ([]string, []SkippedRoot) {
	var resolved []string
	var skipped []SkippedRoot
	for _, raw := range extra {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		target, err := resolveOptionalRoot(raw, cwd)
		if err != nil {
			skipped = append(skipped, SkippedRoot{Path: raw, Reason: err.Error()})
			continue
		}
		resolved = append(resolved, target)
	}
	return resolved, skipped
}

func resolveOptionalRoot(raw, cwd string) (string, error) {
	expanded, err := expandHostHome(raw)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(expanded) {
		if cwd == "" {
			return "", fmt.Errorf("relative root %s requires working directory", raw)
		}
		expanded = filepath.Join(cwd, expanded)
	}
	resolved, err := filepath.EvalSymlinks(expanded)
	if err != nil {
		return "", err
	}
	return filepath.Clean(resolved), nil
}

func expandHostHome(raw string) (string, error) {
	if raw == "~" {
		return os.UserHomeDir()
	}
	if strings.HasPrefix(raw, "~/") || (filepath.Separator == '\\' && strings.HasPrefix(raw, `~\`)) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, raw[2:]), nil
	}
	return raw, nil
}

func resolveTrustedTempAndCache() (string, string, error) {
	tempRaw := os.TempDir()
	if err := os.MkdirAll(tempRaw, 0o700); err != nil {
		return "", "", fmt.Errorf("runner: create host temp directory: %w", err)
	}
	tempDir, err := filepath.EvalSymlinks(tempRaw)
	if err != nil {
		return "", "", fmt.Errorf("runner: resolve host temp directory: %w", err)
	}
	tempDir = filepath.Clean(tempDir)
	cacheDir, err := resolveTrustedCacheDir(tempDir)
	if err != nil {
		return "", "", err
	}
	return tempDir, cacheDir, nil
}

func resolveTrustedCacheDir(tempDir string) (string, error) {
	if base, err := os.UserCacheDir(); err == nil && base != "" {
		candidate := filepath.Join(base, "dalgona", "sandbox-cache")
		if resolved, ok := ensureWritableDir(candidate); ok {
			return resolved, nil
		}
	}
	fallback := filepath.Join(tempDir, fallbackCacheDirName())
	resolved, ok := ensureWritableDir(fallback)
	if !ok {
		return "", fmt.Errorf("runner: sandbox cache directory %s is not writable", fallback)
	}
	return resolved, nil
}

func fallbackCacheDirName() string {
	if uid := os.Getuid(); uid >= 0 {
		return "dalgona-sandbox-cache-" + strconv.Itoa(uid)
	}
	return "dalgona-sandbox-cache-user"
}

func ensureWritableDir(dir string) (string, bool) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", false
	}
	probe, err := os.CreateTemp(dir, ".dalgona-probe-*")
	if err != nil {
		return "", false
	}
	name := probe.Name()
	_ = probe.Close()
	_ = os.Remove(name)
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", false
	}
	return filepath.Clean(resolved), true
}

func resolveLinkedGitCommonDir(cwd string) (string, bool) {
	dotGit, ok := findDotGitFile(cwd)
	if !ok {
		return "", false
	}
	gitDir, ok := parseGitDirFile(dotGit)
	if !ok {
		return "", false
	}
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Join(filepath.Dir(dotGit), gitDir)
	}
	resolvedGitDir, err := filepath.EvalSymlinks(gitDir)
	if err != nil {
		return "", false
	}
	return validateWorktreeCommonDir(resolvedGitDir)
}

func findDotGitFile(start string) (string, bool) {
	cur := filepath.Clean(start)
	for {
		candidate := filepath.Join(cur, ".git")
		info, err := os.Lstat(candidate)
		if err == nil {
			return candidate, info.Mode().IsRegular()
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", false
		}
		cur = parent
	}
}

func parseGitDirFile(path string) (string, bool) {
	file, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, 64<<10))
	if err != nil {
		return "", false
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		target, ok := strings.CutPrefix(strings.TrimSpace(line), "gitdir:")
		if ok {
			trimmed := strings.TrimSpace(target)
			return trimmed, trimmed != ""
		}
	}
	return "", false
}

func validateWorktreeCommonDir(resolvedGitDir string) (string, bool) {
	if filepath.Base(filepath.Dir(resolvedGitDir)) != "worktrees" {
		return "", false
	}
	commonFile := filepath.Join(resolvedGitDir, "commondir")
	info, err := os.Lstat(commonFile)
	if err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	raw, err := os.ReadFile(commonFile)
	if err != nil {
		return "", false
	}
	target := strings.TrimSpace(string(raw))
	if target == "" {
		return "", false
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(resolvedGitDir, target)
	}
	commonDir, err := filepath.EvalSymlinks(target)
	if err != nil {
		return "", false
	}
	commonDir = filepath.Clean(commonDir)
	if !hasValidGitCommonDir(commonDir) {
		return "", false
	}
	return commonDir, true
}

func hasValidGitCommonDir(dir string) bool {
	headInfo, err := os.Lstat(filepath.Join(dir, "HEAD"))
	if err != nil || !headInfo.Mode().IsRegular() {
		return false
	}
	objInfo, err := os.Stat(filepath.Join(dir, "objects"))
	return err == nil && objInfo.IsDir()
}

func computeEnvOverrides(inherited []string, writableRoots []string, tempDir, cacheDir string) []string {
	targets := [][2]string{
		{"XDG_CACHE_HOME", cacheDir},
		{"GOCACHE", filepath.Join(cacheDir, "go-build")},
		{"npm_config_cache", filepath.Join(cacheDir, "npm")},
		{"PIP_CACHE_DIR", filepath.Join(cacheDir, "pip")},
		{"UV_CACHE_DIR", filepath.Join(cacheDir, "uv")},
		{"TMPDIR", tempDir},
		{"TEMP", tempDir},
		{"TMP", tempDir},
	}
	var overrides []string
	for _, pair := range targets {
		current := environmentValue(inherited, pair[0])
		if current == "" || !pathWithinWritableRoots(current, writableRoots) {
			overrides = append(overrides, pair[0]+"="+pair[1])
		}
	}
	return overrides
}

func pathWithinWritableRoots(candidate string, roots []string) bool {
	if strings.TrimSpace(candidate) == "" || !filepath.IsAbs(candidate) {
		return false
	}
	resolved := resolvePathWithAncestors(candidate)
	for _, root := range roots {
		if root == "" {
			continue
		}
		if sameOrChildPath(resolved, filepath.Clean(root)) {
			return true
		}
	}
	return false
}

func resolvePathWithAncestors(target string) string {
	cleaned := filepath.Clean(target)
	if resolved, err := filepath.EvalSymlinks(cleaned); err == nil {
		return filepath.Clean(resolved)
	}
	var tail []string
	cur := cleaned
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return cleaned
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			slices.Reverse(tail)
			parts := append([]string{resolved}, tail...)
			return filepath.Clean(filepath.Join(parts...))
		}
	}
}

func sameOrChildPath(candidate, root string) bool {
	if runtime.GOOS == "windows" {
		candidate = strings.ToLower(candidate)
		root = strings.ToLower(root)
	}
	if candidate == root {
		return true
	}
	sep := string(filepath.Separator)
	if strings.HasSuffix(root, sep) {
		return strings.HasPrefix(candidate, root)
	}
	return strings.HasPrefix(candidate, root+sep)
}

func dedupRoots(roots []string) []string {
	seen := make(map[string]struct{}, len(roots))
	out := make([]string, 0, len(roots))
	for _, root := range roots {
		if root == "" {
			continue
		}
		cleaned := filepath.Clean(root)
		key := canonicalRootKey(cleaned)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, cleaned)
	}
	return out
}

func canonicalRootKey(path string) string {
	if runtime.GOOS == "windows" {
		return strings.ToLower(path)
	}
	return path
}

func validateCanonicalRoots(roots []string) error {
	for _, root := range roots {
		if root == "" || !filepath.IsAbs(root) || filepath.Clean(root) != root {
			return fmt.Errorf("runner: non-canonical writable root %q", root)
		}
	}
	return nil
}
