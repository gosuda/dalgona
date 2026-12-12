//go:build !linux

package runner

func RegisterConfinedShimPID(int) {}

func UnregisterConfinedShimPID(int) {}

func IsConfinedShimPID(int) bool { return false }
