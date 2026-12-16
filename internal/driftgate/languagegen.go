//go:build ignore

package main

import (
	"fmt"
	"os"

	"github.com/gosuda/dalgona/internal/driftgate"
)

func main() {
	if err := os.WriteFile("../../"+driftgate.WebLanguage, []byte(driftgate.RenderWebLanguage()), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "generate web language:", err)
		os.Exit(1)
	}
}
