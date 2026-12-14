package patch

import (
	"fmt"
	"go/scanner"
	"go/token"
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
	source := token.NewFileSet().AddFile(file.path, -1, len(file.before))
	var scan scanner.Scanner
	scan.Init(source, file.before, nil, scanner.ScanComments)
	for {
		pos, kind, comment := scan.Scan()
		if kind != token.COMMENT {
			return nil
		}
		number := source.PositionFor(pos, false).Line
		for line := range strings.SplitSeq(comment, "\n") {
			if generatedDeclaration.MatchString(line) {
				return reasoned(tool.ReasonObserverBlocked, refusalError(fmt.Sprintf("patch: %s line %d declares %q. Change its generator input, or ask the user to edit it. Nothing was written.", file.path, number, line)))
			}
			number++
		}
	}
}
