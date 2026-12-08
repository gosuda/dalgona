//go:build unix && !linux

package fsutil

import (
	"fmt"
	"os"
)

func openPinned(root, rel string) (*os.File, error) {
	dir, err := os.Open(root)
	if err != nil {
		return nil, fmt.Errorf("fsutil: pinned open %s: %w", rel, err)
	}
	return walkNoFollow(dir, rel)
}
