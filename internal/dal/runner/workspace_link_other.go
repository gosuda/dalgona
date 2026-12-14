//go:build !unix

package runner

import "io/fs"

func unlinkedWorkspaceRoot(fs.FileInfo) bool { return false }
