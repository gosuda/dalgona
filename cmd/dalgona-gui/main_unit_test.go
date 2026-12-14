//go:build gui && !guiintegration

package main

import (
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	serveFigureChildIfRequested()
	os.Exit(m.Run())
}
