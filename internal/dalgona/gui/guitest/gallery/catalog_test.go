//go:build gui

package gallery

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dalgona/gui/figure"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases/assistant"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases/compose"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases/decisions"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases/documents"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases/history"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases/management"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases/navigation"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases/preferences"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases/records"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases/workspace"
	"github.com/gosuda/dalgona/internal/dalgona/gui/panel"
)

func TestMain(m *testing.M) {
	if figure.IsChild(os.Args) {
		fonts, err := documents.FigureFonts()
		if err != nil {
			fmt.Fprintln(os.Stderr, "load gallery figure fonts:", err)
			os.Exit(2)
		}
		os.Exit(figure.ServeChild(fonts))
	}
	os.Exit(m.Run())
}

func catalog() []cases.Case {
	return slices.Concat(chrome.Cases(), navigation.Cases(), compose.Cases(), decisions.Cases(), documents.Cases(),
		preferences.Cases(), history.Cases(), assistant.Cases(), records.Cases(), management.Cases(), workspace.Cases())
}

var scenePart = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

const componentCount = 52

const expectedRoutes = "advisor advisor-note agents approval archive archived attachments btw bug changes clear command compact completion composer copy doctor document failures file-change files flow fork handoff help keywords login mail mark mcp message model new notices notifications palette panel plan preset question queue remote rename resume revert review review-output runner sandbox settings shell status subagents terminal text thinking threads tool transcript tree turns undo-files usage"

func inventory(scenes []cases.Case) error {
	var covered [componentCount + 1]bool
	seen := make(map[string]bool, len(scenes))
	routes := map[string]bool{}
	for _, sc := range scenes {
		if sc.Component < 1 || sc.Component > componentCount || seen[sc.Name()] {
			return fmt.Errorf("unknown component or duplicate scene %q (C%02d)", sc.Name(), sc.Component)
		}
		for _, part := range []string{sc.Route, sc.State, sc.Step} {
			if !scenePart.MatchString(part) {
				return fmt.Errorf("invalid scene key %q", sc.Name())
			}
		}
		covered[sc.Component], routes[sc.Route], seen[sc.Name()] = true, true, true
	}
	return checkCoverage(covered, routes)
}

func checkCoverage(covered [componentCount + 1]bool, routes map[string]bool) error {
	var gaps []string
	for i := 1; i <= componentCount; i++ {
		if !covered[i] {
			gaps = append(gaps, fmt.Sprintf("C%02d", i))
		}
	}
	for _, route := range strings.Fields(expectedRoutes) {
		if !routes[route] {
			gaps = append(gaps, route)
		}
		delete(routes, route)
	}
	if len(routes) > 0 {
		return fmt.Errorf("unregistered desktop routes: %v", routes)
	}
	if len(gaps) > 0 {
		return fmt.Errorf("missing desktop scenes: %s", strings.Join(gaps, ", "))
	}
	return nil
}

func TestGalleryCoverage(t *testing.T) {
	scenes := catalog()
	if err := inventory(scenes); err != nil {
		t.Fatal(err)
	}
	t.Logf("%d scenes across %d components", len(scenes), componentCount)
}

func TestGalleryRejectsMissingRoute(t *testing.T) {
	filtered := slices.DeleteFunc(catalog(), func(sc cases.Case) bool { return sc.Route == "settings" })
	if err := inventory(filtered); err == nil || !strings.Contains(err.Error(), "settings") {
		t.Fatalf("missing settings route was not identified: %v", err)
	}
}

func TestGalleryCoversEveryRegisteredPanel(t *testing.T) {
	expected := make(map[string]bool)
	for _, route := range strings.Fields(expectedRoutes) {
		expected[route] = true
	}
	for _, route := range panel.RouteNames() {
		if !expected[route] {
			t.Errorf("panel route %q is not listed in expectedRoutes", route)
		}
	}
}
