package state

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
)

var (
	boxThread   = ThreadKey{Endpoint: "box", Thread: "t9"}
	boxDraft    = DraftKey{Endpoint: "box", Window: "w2", Thread: "t9"}
	otherWindow = DraftKey{Endpoint: "local", Window: "w2", Thread: "t1"}
	savedDrafts = map[DraftKey]Draft{
		localDraft:  {Text: "unsent plan", Attachments: []Attachment{{ID: "a1", Kind: AttachmentText, Name: "notes.txt", Text: "context"}}},
		boxDraft:    {Text: "box draft"},
		otherWindow: {Text: "same thread in another window"},
	}
)

func saveSession(t *testing.T, dir string) {
	synctest.Test(t, func(t *testing.T) {
		runOwner(t, dir, func(t *testing.T, p *fakePort) {
			p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
			p.owner.Submit(OpenView{Window: "w2", Thread: boxThread})
			p.owner.Submit(OpenView{Window: "w2", Thread: localThread})
			for key, d := range savedDrafts {
				d.Revision = 4
				p.owner.Submit(PutDraft{Key: key, Draft: d})
			}
			synctest.Wait()
		})
	})
}

func restoredView(t *testing.T, dir string) (*View, int) {
	var v *View
	sent := 0
	synctest.Test(t, func(t *testing.T) {
		runOwner(t, dir, func(t *testing.T, p *fakePort) {
			v = settled(p)
			p.mu.Lock()
			sent = len(p.log) + p.connects["local"] + p.connects["box"]
			p.mu.Unlock()
		})
	})
	return v, sent
}

func draftsOf(v *View, keys ...DraftKey) map[DraftKey]Draft {
	out := map[DraftKey]Draft{}
	for _, key := range keys {
		if d := v.Draft(key); !d.empty() {
			out[key] = Draft{Text: d.Text, Attachments: d.Attachments}
		}
	}
	return out
}

func sameDrafts(a, b map[DraftKey]Draft) bool {
	return maps.EqualFunc(a, b, func(x, y Draft) bool {
		return x.Text == y.Text && slices.Equal(x.Attachments, y.Attachments)
	})
}

func sameWindows(a, b []WindowView) bool {
	return slices.EqualFunc(a, b, func(x, y WindowView) bool { return x.ID == y.ID && slices.Equal(x.Threads, y.Threads) })
}

func TestRestoreRecreatesWindowsAndDraftsWithoutSendingAnything(t *testing.T) {
	dir := t.TempDir()
	saveSession(t, dir)
	v, sent := restoredView(t, dir)
	want := []WindowView{{ID: "w1", Threads: []ThreadKey{localThread}}, {ID: "w2", Threads: []ThreadKey{boxThread, localThread}}}
	if !sameWindows(v.Windows(), want) || sent != 0 {
		t.Fatalf("restored windows %+v after %d sends, want %+v and none", v.Windows(), sent, want)
	}
	if got := draftsOf(v, localDraft, boxDraft, otherWindow); !sameDrafts(got, savedDrafts) {
		t.Fatalf("restored drafts %+v, want %+v", got, savedDrafts)
	}
	tv, ok := v.Thread(boxThread)
	if !ok || tv.Live || tv.Offline {
		t.Fatalf("a restored remote thread reads %+v, want an idle reference", tv)
	}
}

func TestRestoreSkipsADamagedDraftAndIgnoresAnInterruptedWrite(t *testing.T) {
	dir := t.TempDir()
	saveSession(t, dir)
	if err := os.WriteFile(filepath.Join(dir, draftFile(boxDraft)), []byte(`{"endpoint":"box","win`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "."+manifestName+"-interrupted"), []byte(`{"version":1,"windows":[`), 0o600); err != nil {
		t.Fatal(err)
	}
	v, sent := restoredView(t, dir)
	wantDrafts := maps.Clone(savedDrafts)
	delete(wantDrafts, boxDraft)
	got := draftsOf(v, localDraft, boxDraft, otherWindow)
	if !sameDrafts(got, wantDrafts) || len(v.Windows()) != 2 || sent != 0 {
		t.Fatalf("after damage: drafts %+v windows %+v sends %d", got, v.Windows(), sent)
	}
	if notices := noticeTexts(v); len(notices) != 1 || !strings.Contains(notices[0], "Could not restore a saved draft") {
		t.Fatalf("notices %q", notices)
	}
}

func TestRestoreOfAnUnreadableManifestStartsEmptyAndSaysSo(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, manifestName), []byte(`{"version":9,"windows":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	v, sent := restoredView(t, dir)
	if notices := noticeTexts(v); len(v.Windows()) != 0 || sent != 0 || len(notices) != 1 || !strings.Contains(notices[0], "unknown format") {
		t.Fatalf("windows %+v sends %d notices %q", v.Windows(), sent, notices)
	}
}

func TestDraftsBeyondTheSizeLimitStayInMemoryMarkedUnsaved(t *testing.T) {
	dir := t.TempDir()
	huge := Draft{Text: strings.Repeat("x", draftFileLimit), Revision: 1}
	synctest.Test(t, func(t *testing.T) {
		runOwner(t, dir, func(t *testing.T, p *fakePort) {
			p.owner.Submit(PutDraft{Key: localDraft, Draft: huge})
			p.owner.Submit(PutDraft{Key: boxDraft, Draft: Draft{Text: "small", Revision: 1}})
			v := settled(p)
			if !v.Unsaved(localDraft) || v.Unsaved(boxDraft) || v.Draft(localDraft).Text != huge.Text {
				t.Fatalf("unsaved local %v box %v, draft kept %v", v.Unsaved(localDraft), v.Unsaved(boxDraft), v.Draft(localDraft).Text == huge.Text)
			}
		})
	})
	v, _ := restoredView(t, dir)
	if v.Draft(localDraft).Text != "" || v.Draft(boxDraft).Text != "small" {
		t.Fatalf("restored oversized %d bytes and small %q", len(v.Draft(localDraft).Text), v.Draft(boxDraft).Text)
	}
}

func TestWindowDraftsListsOnlyThatWindowsUnsentContent(t *testing.T) {
	typed := DraftKey{Endpoint: "local", Window: "w1", Thread: "a"}
	attached := DraftKey{Endpoint: "box", Window: "w1", Thread: "a"}
	cleared := DraftKey{Endpoint: "local", Window: "w1", Thread: "e"}
	queued := DraftKey{Endpoint: "local", Window: "w1", Thread: "q"}
	elsewhere := DraftKey{Endpoint: "local", Window: "w2", Thread: "a"}
	v := Snapshot{
		Drafts: map[DraftKey]Draft{
			typed: {Text: "x"}, attached: {Attachments: []Attachment{{ID: "i", Kind: AttachmentImage}}},
			cleared: {Revision: 3}, elsewhere: {Text: "y"},
		},
		FollowUps: map[DraftKey][]FollowUp{queued: {{ID: 1, Text: "later"}}, cleared: {}, elsewhere: {{ID: 2}}},
	}.View()
	want := []DraftKey{attached, typed, queued}
	if got := v.WindowDrafts("w1"); !slices.Equal(got, want) {
		t.Fatalf("window drafts %+v, want %+v", got, want)
	}
	if got := v.WindowDrafts("w3"); len(got) != 0 {
		t.Fatalf("a window without drafts lists %+v", got)
	}
}

func TestWindowFrameSurvivesARestartAndABadSavedFrameIsDropped(t *testing.T) {
	dir := t.TempDir()
	frame := WindowFrame{Width: 900, Height: 700, X: -40, Y: 60, Placed: true, Maximized: true}
	synctest.Test(t, func(t *testing.T) {
		runOwner(t, dir, func(t *testing.T, p *fakePort) {
			p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
			p.owner.Submit(OpenView{Window: "w2", Thread: boxThread})
			p.owner.Submit(PlaceWindow{Window: "w1", Frame: frame})
			synctest.Wait()
		})
	})
	saved, err := os.ReadFile(filepath.Join(dir, manifestName))
	wire := `{"id":"w1","threads":[{"endpoint":"local","thread":"t1"}],"frame":{"width":900,"height":700,"x":-40,"y":60,"placed":true,"maximized":true}},{"id":"w2","threads":[{"endpoint":"box","thread":"t9"}]}`
	if err != nil || !strings.Contains(string(saved), wire) {
		t.Fatalf("the manifest reads %s (%v), want windows %s", saved, err, wire)
	}
	v, _ := restoredView(t, dir)
	if ws := v.Windows(); len(ws) != 2 || ws[0].Frame != frame || ws[1].Frame != (WindowFrame{}) {
		t.Fatalf("restored windows %+v, want %+v on w1 and no frame on w2", ws, frame)
	}
	expectBadFramesDropped(t, dir)
}

func expectBadFramesDropped(t *testing.T, dir string) {
	t.Helper()
	for _, bad := range []string{
		`{"width":0,"height":700}`,
		`{"width":900,"height":-1}`,
		`{"width":40000,"height":700}`,
		`{"width":900,"height":700,"x":-40000,"placed":true}`,
		`{"width":900,"height":700,"drawerWidth":-10}`,
		`{"width":900,"height":700,"drawerWidth":40000}`,
	} {
		manifest := `{"version":1,"endpoints":["local"],"windows":[{"id":"w1","threads":[{"endpoint":"local","thread":"t1"}],"frame":` + bad + `}],"drafts":[]}`
		if err := os.WriteFile(filepath.Join(dir, manifestName), []byte(manifest), 0o600); err != nil {
			t.Fatal(err)
		}
		v, _ := restoredView(t, dir)
		if ws := v.Windows(); len(ws) != 1 || ws[0].Frame != (WindowFrame{}) || !slices.Equal(ws[0].Threads, []ThreadKey{localThread}) {
			t.Fatalf("frame %s restored as %+v, want the window without a frame", bad, ws)
		}
	}
}

func TestWindowFramePersistsDrawerWidthWithoutDrawerOpenState(t *testing.T) {
	dir := t.TempDir()
	frame := WindowFrame{Width: 1280, Height: 820, DrawerWidth: 512}
	synctest.Test(t, func(t *testing.T) {
		runOwner(t, dir, func(t *testing.T, p *fakePort) {
			p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
			p.owner.Submit(PlaceWindow{Window: "w1", Frame: frame})
			synctest.Wait()
		})
	})
	saved, err := os.ReadFile(filepath.Join(dir, manifestName))
	if err != nil || !strings.Contains(string(saved), `"drawerWidth":512`) {
		t.Fatalf("manifest reads %s (%v), want drawerWidth 512", saved, err)
	}
	v, _ := restoredView(t, dir)
	if ws := v.Windows(); len(ws) != 1 || ws[0].Frame != frame {
		t.Fatalf("restored windows %+v, want frame %+v", ws, frame)
	}
}

func TestClosingAWindowForgetsItsFrame(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		frame := WindowFrame{Width: 640, Height: 480}
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		p.owner.Submit(PlaceWindow{Window: "w1", Frame: frame})
		if ws := settled(p).Windows(); len(ws) != 1 || ws[0].Frame != frame {
			t.Fatalf("placed windows %+v, want frame %+v", ws, frame)
		}
		p.owner.Submit(CloseWindow{Window: "w1"})
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		if ws := settled(p).Windows(); len(ws) != 1 || ws[0].Frame != (WindowFrame{}) {
			t.Fatalf("a reopened window id kept %+v", ws)
		}
	})
}

func mustWrite(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func draftBody(key DraftKey, text string) string {
	return fmt.Sprintf(`{"endpoint":%q,"window":%q,"thread":%q,"text":%q,"attachments":[]}`, key.Endpoint, key.Window, key.Thread, text)
}

func padded(body string, size int) string {
	return body + strings.Repeat(" ", size-len(body))
}

func TestRestoreShowsOneNoticeForEachSkippedDraft(t *testing.T) {
	dir := t.TempDir()
	saveSession(t, dir)
	for key := range savedDrafts {
		mustWrite(t, filepath.Join(dir, draftFile(key)), `{"endpoint":`)
	}
	v, sent := restoredView(t, dir)
	notices := noticeTexts(v)
	if got := draftsOf(v, localDraft, boxDraft, otherWindow); len(got) != 0 || len(notices) != 3 || sent != 0 {
		t.Fatalf("three damaged drafts restored %+v with notices %q after %d sends, want none, three notices, none", got, notices, sent)
	}
	for key := range savedDrafts {
		named := fmt.Sprintf("thread %s on %s (%s)", key.Thread, key.Endpoint, draftFile(key))
		if !slices.ContainsFunc(notices, func(text string) bool { return strings.Contains(text, named) }) {
			t.Fatalf("no notice names %q in %q", named, notices)
		}
	}
}

type referenceLimits struct {
	name                     string
	views, endpoints, drafts int
	size                     int
	refusal                  string
}

func writeReferenceManifest(t *testing.T, dir string, c referenceLimits) {
	t.Helper()
	var views, endpoints, drafts []string
	for i := range c.views {
		views = append(views, fmt.Sprintf(`{"endpoint":"e%d","thread":"t%d"}`, i/8, i))
	}
	for i := range c.endpoints {
		endpoints = append(endpoints, fmt.Sprintf(`"e%d"`, i))
	}
	for i := range c.drafts {
		key := DraftKey{Endpoint: "e0", Window: "w1", Thread: fmt.Sprintf("d%d", i)}
		mustWrite(t, filepath.Join(dir, draftFile(key)), draftBody(key, "kept"))
		drafts = append(drafts, fmt.Sprintf(`{"endpoint":"e0","window":"w1","thread":"d%d","file":%q}`, i, draftFile(key)))
	}
	body := fmt.Sprintf(`{"version":1,"endpoints":[%s],"windows":[{"id":"w1","threads":[%s]}],"drafts":[%s]}`, strings.Join(endpoints, ","), strings.Join(views, ","), strings.Join(drafts, ","))
	if c.size > 0 {
		body = padded(body, c.size)
	}
	mustWrite(t, filepath.Join(dir, manifestName), body)
}

func restoredReferences(v *View, drafts int) (shown, kept int) {
	for _, w := range v.Windows() {
		shown += len(w.Threads)
	}
	for i := range drafts {
		if v.Draft(DraftKey{Endpoint: "e0", Window: "w1", Thread: fmt.Sprintf("d%d", i)}).Text == "kept" {
			kept++
		}
	}
	return shown, kept
}

func expectReferencesRefused(t *testing.T, v *View, sent int, c referenceLimits) {
	t.Helper()
	shown, kept := restoredReferences(v, c.drafts)
	notices := noticeTexts(v)
	if shown != 0 || kept != 0 || sent != 0 || len(notices) != 1 || !strings.Contains(notices[0], c.refusal) {
		t.Fatalf("restored %d views and %d drafts after %d sends with notices %q, want nothing and one notice with %q", shown, kept, sent, notices, c.refusal)
	}
}

func expectReferencesRestored(t *testing.T, v *View, sent int, c referenceLimits) {
	t.Helper()
	shown, kept := restoredReferences(v, c.drafts)
	notices := noticeTexts(v)
	if shown != c.views || kept != c.drafts || sent != 0 || len(notices) != 0 {
		t.Fatalf("restored %d views and %d drafts after %d sends with notices %q, want %d, %d, none, none", shown, kept, sent, notices, c.views, c.drafts)
	}
}

func TestRestoreHoldsTheManifestToItsReferenceLimits(t *testing.T) {
	cases := []referenceLimits{
		{"at every limit", 32, 32, 64, 0, ""},
		{"33 thread references", 33, 1, 0, 0, "more references than the limits allow"},
		{"33 endpoint references", 1, 33, 0, 0, "more references than the limits allow"},
		{"65 draft references", 1, 1, 65, 0, "more references than the limits allow"},
		{"1 MiB", 1, 1, 0, 1 << 20, ""},
		{"1 MiB and one byte", 1, 1, 0, 1<<20 + 1, "restore.json exceeds 1048576 bytes"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			writeReferenceManifest(t, dir, c)
			v, sent := restoredView(t, dir)
			if c.refusal != "" {
				expectReferencesRefused(t, v, sent, c)
				return
			}
			expectReferencesRestored(t, v, sent, c)
		})
	}
}

func moveBoxReference(t *testing.T, dir string) {
	t.Helper()
	boxFile := draftFile(boxDraft)
	saved, err := os.ReadFile(filepath.Join(dir, manifestName))
	if err != nil || strings.Count(string(saved), boxFile) != 1 {
		t.Fatalf("the manifest %s (%v) does not name %s once", saved, err, boxFile)
	}
	mustWrite(t, filepath.Join(dir, manifestName), strings.Replace(string(saved), boxFile, "00000000000000000000000000000000.draft", 1))
	mustWrite(t, filepath.Join(dir, "00000000000000000000000000000000.draft"), draftBody(boxDraft, "moved"))
}

func expectBoxDraftNotice(t *testing.T, notices []string, notice string) {
	t.Helper()
	if notice == "" && len(notices) != 0 || notice != "" && (len(notices) != 1 || !strings.Contains(notices[0], notice) || !strings.Contains(notices[0], "thread t9 on box")) {
		t.Fatalf("notices %q, want %q for thread t9 on box", notices, notice)
	}
}

func TestRestoreSkipsADraftThatNamesAnotherKeyOrIsTooLarge(t *testing.T) {
	boxFile := draftFile(boxDraft)
	atLimit := padded(draftBody(boxDraft, "fits"), 1<<20)
	cases := []struct {
		name   string
		damage func(t *testing.T, dir string)
		notice string
		text   string
	}{
		{"the file holds another key", func(t *testing.T, dir string) {
			mustWrite(t, filepath.Join(dir, boxFile), draftBody(otherWindow, "stolen"))
		}, "belongs to another thread", ""},
		{"the reference names another draft's file", moveBoxReference, "unknown format", ""},
		{"1 MiB and one byte", func(t *testing.T, dir string) {
			mustWrite(t, filepath.Join(dir, boxFile), atLimit+" ")
		}, "exceeds 1048576 bytes", ""},
		{"1 MiB", func(t *testing.T, dir string) {
			mustWrite(t, filepath.Join(dir, boxFile), atLimit)
		}, "", "fits"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			saveSession(t, dir)
			c.damage(t, dir)
			v, sent := restoredView(t, dir)
			notices := noticeTexts(v)
			others := draftsOf(v, localDraft, otherWindow)
			if v.Draft(boxDraft).Text != c.text || len(others) != 2 || others[otherWindow].Text != "same thread in another window" || len(v.Windows()) != 2 || sent != 0 {
				t.Fatalf("restored box draft %q beside %+v in windows %+v after %d sends, want %q and the two other drafts untouched", v.Draft(boxDraft).Text, others, v.Windows(), sent, c.text)
			}
			expectBoxDraftNotice(t, notices, c.notice)
		})
	}
}

func stateFiles(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, entry := range entries {
		if runtime.GOOS == "windows" {
			out = append(out, entry.Name())
			continue
		}
		info, err := entry.Info()
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, fmt.Sprintf("%s %04o", entry.Name(), info.Mode().Perm()))
	}
	return out
}

func private(names ...string) []string {
	out := make([]string, 0, len(names))
	for _, name := range names {
		if runtime.GOOS == "windows" {
			out = append(out, name)
			continue
		}
		out = append(out, name+" 0600")
	}
	slices.Sort(out)
	return out
}

func expectPrivateDir(t *testing.T, dir string) {
	t.Helper()
	info, err := os.Stat(dir)
	if runtime.GOOS == "windows" {
		if err != nil || !info.IsDir() {
			t.Fatalf("the state directory status = %v (%v), want directory", info, err)
		}
		return
	}
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("the state directory has mode %v (%v), want 0700", info, err)
	}
}

func mustRemove(t *testing.T, path string) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
}

func blockManifest(t *testing.T, dir string) {
	t.Helper()
	mustRemove(t, filepath.Join(dir, manifestName))
	if err := os.Mkdir(filepath.Join(dir, manifestName), 0o700); err != nil {
		t.Fatal(err)
	}
}

func expectManifestRefs(t *testing.T, dir, local, other, dropped string) {
	t.Helper()
	saved, err := os.ReadFile(filepath.Join(dir, manifestName))
	if err != nil || !strings.Contains(string(saved), other) || !strings.Contains(string(saved), local) || strings.Contains(string(saved), dropped) {
		t.Fatalf("the manifest reads %s (%v), want references to %s and %s only", saved, err, local, other)
	}
}

func TestRestoreFilesArePrivateAndDraftsAreWrittenBeforeTheManifestAndOrphansRemovedAfterIt(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	local, box, other := draftFile(localDraft), draftFile(boxDraft), draftFile(otherWindow)
	synctest.Test(t, func(t *testing.T) {
		runOwner(t, dir, func(t *testing.T, p *fakePort) {
			p.owner.Submit(PutDraft{Key: localDraft, Draft: Draft{Text: "keep", Revision: 1}})
			p.owner.Submit(PutDraft{Key: boxDraft, Draft: Draft{Text: "drop", Revision: 1}})
			synctest.Wait()
			expectPrivateDir(t, dir)
			if got, want := stateFiles(t, dir), private(manifestName, local, box); !slices.Equal(got, want) {
				t.Fatalf("after the first save the directory holds %q, want %q", got, want)
			}
			blockManifest(t, dir)
			p.owner.Submit(PutDraft{Key: boxDraft, Draft: Draft{Revision: 2}})
			p.owner.Submit(PutDraft{Key: otherWindow, Draft: Draft{Text: "new", Revision: 1}})
			v := settled(p)
			blocked := manifestName
			if runtime.GOOS != "windows" {
				blocked += " 0700"
			}
			want := append(private(local, box, other), blocked)
			slices.Sort(want)
			if got := stateFiles(t, dir); !slices.Equal(got, want) {
				t.Fatalf("after a failed manifest write the directory holds %q, want the new draft, the old draft, and no temporary file: %q", got, want)
			}
			expectSaveFailureNotices(t, v)
			mustRemove(t, filepath.Join(dir, manifestName))
			p.owner.Submit(PutDraft{Key: localDraft, Draft: Draft{Text: "keep more", Revision: 2}})
			synctest.Wait()
			if got, want := stateFiles(t, dir), private(manifestName, local, other); !slices.Equal(got, want) {
				t.Fatalf("after the manifest write the directory holds %q, want %q without the unreferenced draft", got, want)
			}
			expectManifestRefs(t, dir, local, other, box)
		})
	})
}

func expectSaveFailureNotices(t *testing.T, v *View) {
	t.Helper()
	notices := noticeTexts(v)
	if len(notices) < 1 || len(notices) > 2 {
		t.Fatalf("a failed manifest write showed %q", notices)
	}
	for _, notice := range notices {
		if !strings.Contains(notice, "Could not save open windows and drafts") {
			t.Fatalf("a failed manifest write showed %q", notices)
		}
	}
}
