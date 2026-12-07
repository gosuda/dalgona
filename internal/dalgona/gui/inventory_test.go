package gui

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const (
	componentSpec    = "../../../docs/dalgona/spec/native-components.md"
	sourceComponents = 43
	allComponents    = 52
)

type proof struct {
	component string
	dir       string
	tests     []string
}

var inventory = []proof{
	{"C01", "shell", []string{"TestWideWorkspaceKeepsHeaderTranscriptDockOrder", "TestPanelRoutesReachTheirPanelAndBlockTheShell"}},
	{"C02", "shell", []string{"TestEqualThreadIDsOnTwoEndpointsAreDistinctRows", "TestLoadMoreAppendsThroughTheLaneAndStaysFocusableWhileLoading"}},
	{"C03", "transcript", []string{"TestTranscriptRendersEachRowKindFromPagedContent", "TestJumpToLatestAppearsWhenDetachedCountsNewItemsAndRestoresFollowing"}},
	{"C04", "shell", []string{"TestHeaderStateWords", "TestItemStateWords"}},
	{"C05", "shell", []string{"TestBandShowsEveryRegisteredValueWithTextNames"}},
	{"C06", "shell", []string{"TestMarkDescribesTheCandyUnlessDecorative"}},
	{"C07", "shell", []string{"TestStackHoldsFiveAndDropsTheOldest"}},
	{"C08", "shell", []string{"TestCompletionNotifiesOnceForATurnSeenRunning"}},
	{"C08", "../../../cmd/dalgona-gui", []string{"TestNotificationActivationChoosesTheWindowAlreadyShowingTheThread"}},
	{"C09", "composer", []string{"TestEnterSendsTypedTextThenPastedChip", "TestEnterSteersRunningTurnAndKeepsChips"}},
	{"C10", "composer", []string{"TestSlashCommandOpensPanelAndClearsField", "TestRankCommandsKeepsEveryRequiredCommand"}},
	{"C11", "composer", []string{"TestFileCompletionWaitsThenInsertsPath"}},
	{"C12", "composer", []string{"TestAttachImageFromPicker", "TestPastedImageChipShowsRendererThumbnail"}},
	{"C13", "composer", []string{"TestFollowUpQueueEditAndRemove"}},
	{"C14", "composer", []string{"TestKeywordsLineFollowsCurrentText"}},
	{"C15", "decision", []string{"TestEachApprovalControlSendsItsWireDecision"}},
	{"C16", "decision", []string{"TestSubmitSendsOriginalLabelsInDeclaredOrderThenTypedText"}},
	{"C17", "document", []string{"TestProjectionKeepsTypedMarkdownData"}},
	{"C17", "transcript", []string{"TestInlineFormulaReservesItsMeasuredBoxAndTheCacheKeyTracksIt"}},
	{"C18", "transcript", []string{"TestDiffCardShowsKindCountsPrefixesAndOmissions", "TestTranscriptDiffActionsNavigateAndCopyOriginalPatch"}},
	{"C19", "transcript", []string{"TestViewerPagesSpilledOutputAndRetriesTheFailedCursor", "TestFullTextTrapsKeyboardAndRestoresOpener"}},
	{"C20", "panel", []string{"TestTabAndShiftTabStayInsideThePanel", "TestEscapeClosesThePanelAndStopsWatching"}},
	{"C21", "panel", []string{"TestRunningTurnRefusesGuardedPanelsWithInterruptAndClose"}},
	{"C22", "panel", []string{"TestTurnListKeepsServerOrderPreviewsAndActiveMarker"}},
	{"C23", "panel", []string{"TestKeyListShowsTheFocusedContext"}},
	{"C24", "panel", []string{"TestModelPanelOffersOnlyVisibleModelsWithDescriptions"}},
	{"C25", "panel", []string{"TestSettingsSaveSendsOnlyChangedPaths"}},
	{"C26", "panel", []string{"TestAPIKeyFlowStartsWithoutCallbackAndSubmitsTheExactKey", "TestCursorFlowOmitsTheCallbackModeAndHandsOffToTheApplicationOnce"}},
	{"C27", "panel", []string{"TestSearchStartsAfterTheDelayWithTheUnchangedQuery", "TestEndpointConnectingAfterTheDelayIsSearchedOnce"}},
	{"C28", "panel", []string{"TestRemoteStartSendsTheTypedPathThroughTheChosenEndpoint"}},
	{"C29", "panel", []string{"TestCompactionExplainsTheJournalAndRefreshesOnSuccess"}},
	{"C30", "panel", []string{"TestForkSendsTheExactTurnAndOpensTheReturnedThread"}},
	{"C31", "panel", []string{"TestTreeShowsParentsAndLeafAndSetsTheExactTurn"}},
	{"C32", "panel", []string{"TestRewindPresetsTheUserTurnAndNeedsConfirmation"}},
	{"C33", "panel", []string{"TestAdvisorStatesStayDistinctAndActionsRefresh"}},
	{"C34", "panel", []string{"TestReviewPreservesInstructionsExactly"}},
	{"C35", "transcript", []string{"TestUserImagePreviewUsesTheVerifiedBytesAndTheSharedPixelCache", "TestTranscriptRendersEachRowKindFromPagedContent"}},
	{"C36", "transcript", []string{"TestThinkingShowsOnlyTheLatestLineWhileStreaming"}},
	{"C37", "transcript", []string{"TestRowsAreChosenByItemKindNotToolName"}},
	{"C38", "transcript", []string{"TestCommandTailShowsTenLinesAndTheTotal"}},
	{"C39", "transcript", []string{"TestToolOutputDropsOnlyMarkerLines", "TestVisibleToolArgumentCopyEnforcesProjectionBudget"}},
	{"C40", "transcript", []string{"TestDiffCardIsOneFoldableSectionPerFileInFileOrder", "TestLiveReviewLineUsesTheServerSummaryAndAnnouncesOnce"}},
	{"C41", "transcript", []string{"TestPlanChildrenAndAdvisorRows"}},
	{"C42", "transcript", []string{"TestPlanChildrenAndAdvisorRows"}},
	{"C43", "transcript", []string{"TestPlanChildrenAndAdvisorRows"}},
	{"C43", "shell", []string{"TestChildNavigationKeepsABackRoute"}},
	{"C44", "manage", []string{"TestRenameSetsTheExactTitleOnlyThroughTheThreadsEndpoint", "TestArchiveWaitsForTheRunningTurnAndOffersStop"}},
	{"C45", "manage", []string{"TestEndpointsShowEachPhaseAndActOnlyOnTheirTarget"}},
	{"C46", "manage", []string{"TestRunnerReadsItsThreadsBindingOnlyFromThatEndpoint"}},
	{"C47", "manage", []string{"TestServersMatchRuntimeRowsByExactNameAndSourceOfTheShownVersion"}},
	{"C48", "manage", []string{"TestFilesOpenTheThreadWorkspaceAndReadEveryChunkAtTheFirstRevision"}},
	{"C49", "manage", []string{"TestTerminalOpensOnTheThreadsEndpointAndRestoresTheChunkedCheckpoint"}},
	{"C50", "manage", []string{"TestDiagnosticsWaitForAnExplicitRunAndKeepTheirTarget"}},
	{"C51", "manage", []string{"TestReportingEnableRequiresTypedYesAndSendsTheShownHash", "TestFailureRecordOpensOnItsEndpointAndShowsTheMaskedFields"}},
	{"C52", "panel", []string{"TestMailPanelShowsStatusAndTogglesRunOnMail", "TestMailPanelReportsUnavailableAndUnreadableStatus"}},
}

var (
	sectionHeading = regexp.MustCompile(`(?m)^## (C[0-9]{2}): `)
	sourceRow      = regexp.MustCompile(`(?m)^\| (C[0-9]{2}) \|`)
)

func identifiers(pattern *regexp.Regexp, text string) []string {
	var out []string
	for _, m := range pattern.FindAllStringSubmatch(text, -1) {
		out = append(out, m[1])
	}
	return out
}

func numbered(count int) []string {
	out := make([]string, count)
	for i := range out {
		out[i] = fmt.Sprintf("C%02d", i+1)
	}
	return out
}

func isTopLevelTest(fn *ast.FuncDecl) bool {
	return fn.Recv == nil && fn.Body != nil && len(fn.Type.Params.List) == 1
}

func declaredTests(t *testing.T, dir string) map[string]bool {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read the test directory %s: %v", dir, err)
	}
	found := map[string]bool{}
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, entry.Name()), nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("parse %s: %v", entry.Name(), err)
		}
		for _, decl := range file.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && isTopLevelTest(fn) {
				found[fn.Name.Name] = true
			}
		}
	}
	return found
}

func TestSpecificationNumbersEveryComponent(t *testing.T) {
	raw, err := os.ReadFile(componentSpec)
	if err != nil {
		t.Fatal(err)
	}
	if got := identifiers(sectionHeading, string(raw)); !slices.Equal(got, numbered(allComponents)) {
		t.Fatalf("component sections %v, want C01 through C%02d in order", got, allComponents)
	}
	if got := identifiers(sourceRow, string(raw)); !slices.Equal(got, append(numbered(sourceComponents), "C52")) {
		t.Fatalf("source inventory rows %v, want C01 through C%02d and C52 in order", got, sourceComponents)
	}
}

func TestInventoryNamesAnExistingTestForEveryComponent(t *testing.T) {
	var covered []string
	declared := map[string]map[string]bool{}
	for _, p := range inventory {
		if !slices.Contains(covered, p.component) {
			covered = append(covered, p.component)
		}
		if len(p.tests) == 0 {
			t.Errorf("%s in %s names no test", p.component, p.dir)
		}
		if declared[p.dir] == nil {
			declared[p.dir] = declaredTests(t, p.dir)
		}
		for _, name := range p.tests {
			if !strings.HasPrefix(name, "Test") || !declared[p.dir][name] {
				t.Errorf("%s names %s, which %s does not declare as a test", p.component, name, p.dir)
			}
		}
	}
	if !slices.Equal(covered, numbered(allComponents)) {
		t.Fatalf("the inventory covers %v, want every component from C01 through C%02d in order", covered, allComponents)
	}
}
