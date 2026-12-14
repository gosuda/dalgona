//go:build linux && !amd64 && !arm64

package runner

func installSocketFloor() error {
	return errSocketFloorArch
}
