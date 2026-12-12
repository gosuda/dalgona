package runner

import (
	"context"
	"io/fs"
	"slices"
	"sync"
	"time"
)

type SandboxMode string

const (
	SandboxWorkspaceWrite SandboxMode = "workspace-write"
	SandboxReadOnly       SandboxMode = "read-only"
	SandboxOff            SandboxMode = "off"
)

type NetworkMode string

const (
	NetworkAllow NetworkMode = "allow"
	NetworkDeny  NetworkMode = "deny"
)

type SandboxProfile string

const (
	ProfileWorkspace SandboxProfile = "workspace"
	ProfileStrict    SandboxProfile = "strict"
)

type SkippedRoot struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

type Sandbox struct {
	Mode          SandboxMode
	Network       NetworkMode
	Profile       SandboxProfile
	WritableRoots []string
	DeniedSockets []string
	CacheDir      string
	SkippedRoots  []SkippedRoot
}

type EffectiveConfinement struct {
	Engine        string        `json:"engine"`
	Mode          SandboxMode   `json:"mode"`
	Network       NetworkMode   `json:"network"`
	NetworkDetail string        `json:"network_detail,omitempty"`
	WritableRoots []string      `json:"writable_roots,omitempty"`
	SkippedRoots  []SkippedRoot `json:"skipped_roots,omitempty"`
	OuterSandbox  bool          `json:"outer_sandbox,omitzero"`
	Fallback      bool          `json:"fallback,omitzero"`
}

type Capabilities struct {
	Backend            string        `json:"backend"`
	Available          bool          `json:"available"`
	UnavailableCause   string        `json:"unavailable_cause,omitempty"`
	Modes              []SandboxMode `json:"modes,omitempty"`
	NetworkEnforcement string        `json:"network_enforcement"`
	NetworkDetail      string        `json:"network_detail,omitempty"`
	SocketIsolation    string        `json:"socket_isolation,omitempty"`
	OuterSandbox       bool          `json:"outer_sandbox,omitzero"`
	OuterSandboxReason string        `json:"outer_sandbox_reason,omitempty"`
	Detail             string        `json:"detail,omitempty"`
}

var hostCapabilitiesOnce = sync.OnceValue(detectHostCapabilities)

func HostCapabilities() Capabilities {
	caps := hostCapabilitiesOnce()
	caps.Modes = slices.Clone(caps.Modes)
	return caps
}

func UnavailableCause() string {
	return HostCapabilities().UnavailableCause
}

type ProcessSpec struct {
	ID          string
	Argv        []string
	Dir         string
	Env         []string
	EnvResolved bool
	Sandbox     Sandbox
	Lease       time.Duration
}

type Exit struct {
	Code    int       `json:"code"`
	Signal  string    `json:"signal"`
	EndedAt time.Time `json:"ended_at"`
}

type Output struct {
	Data  []byte
	Next  int64
	Exit  *Exit
	Alive bool
	Path  string
}

type Signal int

const (
	SignalTerm Signal = iota + 1
	SignalKill
)

type FileInfo struct {
	Name    string
	Size    int64
	Mode    fs.FileMode
	ModTime time.Time
}

type Processes interface {
	Start(ctx context.Context, spec ProcessSpec) error
	Read(ctx context.Context, id string, offset int64) (Output, error)
	Signal(ctx context.Context, id string, s Signal) error
}

const MaxProcessPageBytes = readPageSize

func ReadProcessPage(ctx context.Context, run Processes, id string, offset, limit int64) (Output, error) {
	type pager interface {
		ReadPage(context.Context, string, int64, int64) (Output, error)
	}
	limit = clampPage(limit)
	if paged, ok := run.(pager); ok {
		return paged.ReadPage(ctx, id, offset, limit)
	}
	out, err := run.Read(ctx, id, offset)
	if int64(len(out.Data)) > limit {
		out.Data = out.Data[:limit]
		out.Next = offset + limit
	}
	return out, err
}

func RenewProcessLease(ctx context.Context, run Processes, id string, lease time.Duration) error {
	type leaseRenewer interface {
		RenewLease(context.Context, string, time.Duration) error
	}
	if renewer, ok := run.(leaseRenewer); ok {
		return renewer.RenewLease(ctx, id, lease)
	}
	return nil
}

type Files interface {
	ReadFile(ctx context.Context, path string) ([]byte, error)
	WriteFile(ctx context.Context, path string, data []byte, perm fs.FileMode) error
	Stat(ctx context.Context, path string) (FileInfo, error)
	ReadDir(ctx context.Context, path string) ([]FileInfo, error)
	Remove(ctx context.Context, path string) error
}

type Runner interface {
	Processes
	Files
	Close() error
}
