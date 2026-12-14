package patch

import (
	"bytes"
	"fmt"
	"regexp"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/tool"
)

var generatedDeclaration = regexp.MustCompile(`^// Code generated .* DO NOT EDIT\.$`)

func refuseGenerated(files []*stagedFile) error {
	for _, file := range files {
		if !file.exists || !strings.HasSuffix(file.path, ".go") {
			continue
		}
		if err := checkGeneratedHeader(file); err != nil {
			return err
		}
	}
	return nil
}

func checkGeneratedHeader(file *stagedFile) error {
	number := 0
	for raw := range bytes.Lines(file.before) {
		number++
		line := bytes.TrimSuffix(bytes.TrimSuffix(raw, []byte("\n")), []byte("\r"))
		if !bytes.HasPrefix(line, []byte("//")) && len(bytes.TrimSpace(line)) != 0 {
			break
		}
		if generatedDeclaration.Match(line) {
			return reasoned(tool.ReasonObserverBlocked, refusalError(fmt.Sprintf("patch: %s line %d declares %q. Change its generator input, or ask the user to edit it. Nothing was written.", file.path, number, line)))
		}
	}
	return nil
}
