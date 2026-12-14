//go:build !unix

package rpcserver

import "testing"

func checkLiveShell(t *testing.T, _ settingsHost) {
	t.Skip("login shell fixture requires /bin/sh")
}
