//go:build gui

package guitest_test

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"errors"
	"image"
	"slices"
	"strings"
	"sync"
	"testing"

	"gioui.org/io/key"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases/assistant"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases/documents"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases/navigation"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases/records"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func require(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func focusChoice(t *testing.T, r *guitest.Rig, choice platform.SemanticNode) {
	t.Helper()
	for range 16 {
		if r.Access.Tree.Snapshot().Focus() == choice.ID {
			break
		}
		require(t, r.Key(key.NameTab, 0))
	}
	if r.Access.Tree.Snapshot().Focus() != choice.ID || choice.Bounds.Empty() || !choice.Bounds.In(image.Rectangle{Max: r.Size}) {
		t.Fatalf("Tab did not reach a visible %s choice: %+v", choice.Name, choice)
	}
}

func TestSceneKeyboardChangesSettingsChoice(t *testing.T) {
	assets, err := guitest.LoadAssets()
	require(t, err)
	r, err := guitest.New(t, assets, guitest.Scene{Size: image.Pt(1280, 800), Theme: theme.Night})
	require(t, err)
	require(t, r.Key(",", key.ModShortcut))
	require(t, r.Wait("Verbosity", "Low"))
	low := r.Access.Find(t, "Low", platform.RoleRadioButton)
	if low.Checked || !r.Access.Find(t, "Medium", platform.RoleRadioButton).Checked {
		t.Fatal("verbosity did not start at medium")
	}
	focusChoice(t, r, low)
	require(t, r.Key(key.NameReturn, 0))
	if !r.Access.Find(t, "Low", platform.RoleRadioButton).Checked || r.Access.Find(t, "Medium", platform.RoleRadioButton).Checked {
		t.Fatal("Enter did not move the verbosity selection from medium to low")
	}
}

func TestSceneKeyboardOpensEndpointsAtIndependentTextScales(t *testing.T) {
	assets, err := guitest.LoadAssets()
	require(t, err)
	var widths [2]int
	for i, scale := range []float32{1, 2} {
		t.Run([]string{"normal", "large"}[i], func(t *testing.T) {
			scene := guitest.Scene{Size: image.Pt(1280, 800), Theme: theme.Day, Density: 1.25, TextScale: scale}
			r, err := guitest.New(t, assets, scene)
			require(t, err)
			require(t, r.Key("K", key.ModShortcut))
			require(t, r.Wait("Command palette"))
			require(t, r.Input(key.EditEvent{Text: "Endpoints"}))
			require(t, r.Wait("Endpoints"))
			require(t, r.Key(key.NameReturn, 0))
			require(t, r.Wait("Add remote"))
			r.Access.Find(t, "Endpoints", platform.RoleDialog)
			add := r.Access.Find(t, "Add remote", platform.RoleButton)
			img, err := r.Capture()
			require(t, err)
			if img.Bounds() != image.Rect(0, 0, 1600, 1000) || add.Disabled || add.Bounds.Empty() || !add.Bounds.In(img.Bounds()) {
				t.Fatalf("unusable management action %+v in %v", add, img.Bounds())
			}
			widths[i] = add.Bounds.Dx()
		})
	}
	if widths[1] <= widths[0] {
		t.Fatalf("increasing only the text scale did not enlarge Add remote: %v", widths)
	}
}

func sceneCase(t *testing.T, all []cases.Case, name string) cases.Case {
	t.Helper()
	for _, c := range all {
		if c.Name() == name {
			return c
		}
	}
	t.Fatalf("missing %s", name)
	return cases.Case{}
}

func TestSceneStillMarkdownRepaintPreservesPixels(t *testing.T) {
	assets, err := guitest.LoadAssets()
	require(t, err)
	sc := guitest.Scene{Size: image.Pt(320, 320), TextScale: 2, Theme: theme.Night}
	r, err := guitest.New(t, assets, sc)
	require(t, err)
	viewport := r.Access.Find(t, "Transcript", platform.RoleDocument).Bounds.Intersect(image.Rectangle{Max: sc.Size})
	if !slices.ContainsFunc(r.Access.Nodes, func(n platform.SemanticNode) bool {
		return n.Role == platform.RoleCode && n.Description == "go" && n.Bounds.Overlaps(viewport)
	}) {
		t.Fatalf("ready transcript has no Go code row in %v", viewport)
	}
	first, err := r.Capture()
	require(t, err)
	require(t, r.Advance(0))
	next, err := r.Capture()
	require(t, err)
	if first.Bounds().Size() != sc.Size || next.Bounds() != first.Bounds() || !bytes.Equal(first.Pix, next.Pix) {
		t.Fatalf("still Markdown changed on repaint at the same time: %v to %v", first.Bounds(), next.Bounds())
	}
}

func TestSceneReviewFollowsCompletedTranscript(t *testing.T) {
	c := sceneCase(t, assistant.Cases(), "review/started/follow-thread")
	assets, err := guitest.LoadAssets()
	require(t, err)
	sc := c.Scene
	sc.Size, sc.TextScale, sc.Theme = image.Pt(320, 320), 2, theme.Night
	r, err := guitest.New(t, assets, sc)
	require(t, err)
	c.Exercise(t, r)
	open := r.Shell.Open()
	if open.Endpoint != guitest.EndpointID || open.Thread != "desktop-review" {
		t.Fatalf("review opened %v instead of the local review destination", open)
	}
	snapshot := r.Access.Tree.Snapshot()
	root, ok := snapshot.Node(snapshot.Root())
	if !ok || root.Bounds != (image.Rectangle{Max: sc.Size}) || r.Size != sc.Size {
		t.Fatalf("review rendered at %v for a %v capture, want %v", root.Bounds, r.Size, sc.Size)
	}
	if !slices.ContainsFunc(r.Access.Nodes, func(n platform.SemanticNode) bool {
		return n.Role == platform.RoleCode && strings.Contains(n.Value, "captureHeadless(")
	}) {
		t.Fatal("the review destination is missing the answer's code block")
	}
}

func TestSceneCommandPagesSurviveHeaderClipping(t *testing.T) {
	assets, err := guitest.LoadAssets()
	require(t, err)
	all := slices.Concat(documents.Cases(), records.Cases())
	medium, compact := image.Pt(900, 600), image.Pt(320, 320)
	for _, tc := range []struct {
		name string
		size image.Point
	}{
		{"review-output/full-text/open-latest", medium},
		{"review-output/full-text/search", medium},
		{"review-output/full-text/dismiss", medium},
		{"review-output/export-failed/save", medium},
		{"command/failed/tail", medium},
		{"command/running/output", compact},
		{"command/blocked/awaiting-approval", compact},
	} {
		c := sceneCase(t, all, tc.name)
		for _, palette := range []struct {
			name  string
			theme theme.Name
		}{{"day", theme.Day}, {"night", theme.Night}} {
			t.Run(tc.name+"/"+palette.name, func(t *testing.T) {
				img := c.Render(t, assets, cases.Viewport{Size: tc.size, TextScale: 2, Theme: palette.theme})
				if got := img.Bounds().Size(); got != tc.size {
					t.Fatalf("command capture ended at %v, want %v", got, tc.size)
				}
			})
		}
	}
}

func TestSceneTabDispatchBeforeFocusTraversal(t *testing.T) {
	assets, err := guitest.LoadAssets()
	require(t, err)
	c := sceneCase(t, navigation.Cases(), "threads/ready/keyboard-switch")
	sc := c.Scene
	sc.Size, sc.Theme = image.Pt(1280, 800), theme.Day
	r, err := guitest.New(t, assets, sc)
	require(t, err)
	first := r.Access.Find(t, r.Fixture.Threads[0].Name, platform.RoleButton)
	second := r.Access.Find(t, r.Fixture.Threads[1].Name, platform.RoleButton)
	r.Access.Request(t, second, platform.ActionFocus)
	require(t, r.Advance(0))
	require(t, r.Key(key.NameTab, key.ModShift))
	if got := r.Access.Tree.Snapshot().Focus(); got != first.ID {
		t.Fatalf("unhandled Shift+Tab focused %q, want %q", got, first.ID)
	}

	c.Exercise(t, r)
	require(t, r.Key("K", key.ModShortcut))
	require(t, r.Wait("Command palette", "Model"))
	field := r.Access.Find(t, "Command palette", platform.RoleTextField)
	if !r.Access.Find(t, "Model", platform.RoleMenuItem).Selected {
		t.Fatal("palette did not start on Model")
	}
	require(t, r.Key(key.NameTab, 0))
	if !r.Access.Find(t, "Settings", platform.RoleMenuItem).Selected || r.Access.Tree.Snapshot().Focus() != field.ID {
		t.Fatal("palette Tab must select Settings without moving focus out of the query")
	}
}

func TestSceneSeesReplyAfterTheLastViewChange(t *testing.T) {
	assets, err := guitest.LoadAssets()
	require(t, err)
	r, err := guitest.New(t, assets, guitest.Scene{Empty: true, Size: image.Pt(900, 600), Theme: theme.Night})
	require(t, err)
	first := true
	var replies sync.WaitGroup
	defer replies.Wait()
	release := sync.OnceFunc(func() {
		replies.Go(func() {
			if replyErr := r.Fixture.Respond(t.Context(), client.Link{}, "decision", "declined"); replyErr != nil {
				t.Error(replyErr)
			}
		})
	})
	require(t, r.Until("reply without another view change", func() bool {
		if first {
			first = false
			return false
		}
		if answer, ok := r.Fixture.Response("decision"); ok {
			return answer == "declined"
		}
		release()
		return false
	}))
}

func TestSceneRejectsUnsettledHistoryBehindPanel(t *testing.T) {
	assets, err := guitest.LoadAssets()
	require(t, err)
	started := make(chan struct{}, 1)
	scene := guitest.Scene{
		Size:  image.Pt(900, 600),
		Theme: theme.Night,
		Panel: "help",
		Label: "All shortcuts",
		Setup: func(f *guitest.Fixture) error {
			f.Handlers["dalgona/history/content/read"] = func(ctx context.Context, _ jsontext.Value) (any, error) {
				select {
				case started <- struct{}{}:
				default:
				}
				<-ctx.Done()
				return nil, ctx.Err()
			}
			return nil
		},
	}
	rig, err := guitest.New(t, assets, scene)
	select {
	case <-started:
	default:
		t.Fatal("no history read reached the transport")
	}
	if err == nil || rig != nil {
		t.Fatal("Help opened while its background was still loading")
	}
}

func TestSceneRejectsUnconfiguredCalls(t *testing.T) {
	var f guitest.Fixture
	const method = "dalgona/unconfigured"
	for _, err := range []error{
		f.Call(t.Context(), client.Link{}, method, nil, nil),
		f.CallOperation(t.Context(), client.Link{}, rpc.Operation{Method: method}, nil, nil),
	} {
		if err == nil || !strings.Contains(err.Error(), method) {
			t.Fatalf("missing RPC was not identified: %v", err)
		}
	}
}

func TestSceneRejectsSetupEvents(t *testing.T) {
	stop := errors.New("setup complete")
	_, err := guitest.New(t, guitest.Assets{}, guitest.Scene{Setup: func(f *guitest.Fixture) error {
		require(t, f.Respond(t.Context(), client.Link{}, "earlier", "declined"))
		if value, ok := f.Response("earlier"); !ok || value != "declined" {
			t.Fatal("setup lost an earlier response")
		}
		if err := f.Phase(guitest.EndpointID, client.PhaseOffline); err == nil {
			t.Error("phase accepted before owner startup")
		}
		if err := f.Notify(rpc.MethodWorkspaceChanged, struct{}{}); err == nil {
			t.Error("notification accepted before hub startup")
		}
		if err := f.Request("early", "item/commandExecution/requestApproval", struct{}{}); err == nil {
			t.Error("request accepted before owner startup")
		}
		return stop
	}})
	if !errors.Is(err, stop) {
		t.Fatalf("setup failure was lost: %v", err)
	}
}
