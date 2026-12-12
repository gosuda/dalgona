package runner

import (
	"os"
	"strings"
)

const outerSandboxEnvironment = "DALGONA_OUTER_SANDBOX"

var containerCgroupMarkers = [...]string{
	"docker",
	"kubepods",
	"containerd",
	"libpod",
	"crio-",
	"lxc",
}

func DetectOuterSandbox() (bool, string) {
	return detectOuterSandbox(os.Getenv(outerSandboxEnvironment), statPath, os.ReadFile)
}

func statPath(path string) error {
	_, err := os.Stat(path)
	return err
}

func detectOuterSandbox(envVal string, stat func(string) error, readFile func(string) ([]byte, error)) (bool, string) {
	if envVal == "1" {
		return true, outerSandboxEnvironment + "=1"
	}
	if stat("/.dockerenv") == nil {
		return true, "/.dockerenv"
	}
	if stat("/run/.containerenv") == nil {
		return true, "/run/.containerenv"
	}
	for _, path := range []string{"/proc/1/cgroup", "/proc/self/cgroup"} {
		data, err := readFile(path)
		if err != nil {
			continue
		}
		if marker, ok := matchCgroupMarker(string(data)); ok {
			return true, "cgroup:" + marker
		}
	}
	return false, ""
}

func matchCgroupMarker(content string) (string, bool) {
	for line := range strings.SplitSeq(content, "\n") {
		fields := strings.SplitN(line, ":", 3)
		if len(fields) < 3 {
			continue
		}
		cgroupPath := strings.ToLower(fields[2])
		for _, marker := range containerCgroupMarkers {
			if strings.Contains(cgroupPath, marker) {
				return marker, true
			}
		}
	}
	return "", false
}
