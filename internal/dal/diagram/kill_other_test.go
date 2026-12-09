//go:build !unix

package diagram

func processAlive(int) bool { return false }
