package journal

import "testing"

func TestRetryDoesNotSkipSearchableJournalRecords(t *testing.T) {
	for _, failure := range []string{"zero", "boundary", "sync", "mirror", "boundaryThenMirror"} {
		t.Run(failure, func(t *testing.T) {
			dir := t.TempDir()
			s := mustOpen(t, dir)
			requireAppend(t, s, 1, searchNamed("original"))
			user, answer := searchUser("walnut"), searchAssistant("apricot")
			switch failure {
			case "mirror":
				failSearchMirror(t, s, 3, user, answer)
			case "boundaryThenMirror":
				failSearchWrite(t, s, "boundary", user, answer)
				failSearchMirror(t, s, 3, answer)
			default:
				failSearchWrite(t, s, failure, user, answer)
			}
			remaining := map[string][][]byte{"zero": {user, answer}, "boundary": {answer}}
			requireAppend(t, s, 4, append(remaining[failure], searchUser("peach"))...)
			checkRetrySearch(t, s)
			closeStore(t, s)
			checkRetrySearch(t, mustOpen(t, dir))
		})
	}
}

func failSearchWrite(t *testing.T, s *Store, failure string, events ...[]byte) {
	t.Helper()
	st := s.sessions["s"]
	batch, err := buildBatch(st, events)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.persistBatch("s", st, batch, failedWriter{st.file, failure}); err == nil {
		t.Fatal("write fault did not reach append")
	}
}

func failSearchMirror(t *testing.T, s *Store, seq uint64, events ...[]byte) {
	t.Helper()
	mirror := s.mirror
	s.mirror = nil
	defer func() { s.mirror = mirror }()
	requireAppendFails(t, s, seq, errMirrorClosed, events...)
}

func checkRetrySearch(t *testing.T, s *Store) {
	t.Helper()
	for i, term := range []string{"original", "walnut", "apricot", "peach"} {
		hits, err := s.Search(t.Context(), SearchQuery{Text: term})
		if err != nil || len(hits) != 1 || hits[0].Session != "s" || hits[0].Seq != uint64(i+1) || hits[0].Body != term {
			t.Errorf("search %q at seq %d: got %v, %v", term, i+1, hits, err)
		}
	}
}
