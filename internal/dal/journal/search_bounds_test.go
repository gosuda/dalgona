package journal

import (
	"strconv"
	"testing"
)

func TestSearchExcludesStoredBlobText(t *testing.T) {
	store := mustOpen(t, t.TempDir())
	defer closeStore(t, store)
	const body = "needle in stored content"
	digest, err := store.PutBlob([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	ref := `{"blob":` + strconv.Quote(digest) + `,"bytes":` + strconv.Itoa(len(body)) + `}`
	appendRaw(t, store, "blob", []byte(`{"type":"user.message","item_id":"u","turn_id":"t","text":"","text_blob":`+ref+`,"kind":"prompt"}`))
	appendRaw(t, store, "inline", searchUser(body))
	requireSearchEqualsOracle(t, store, "needle")
}

func TestSearchCapsMatchingThreads(t *testing.T) {
	store := mustOpen(t, t.TempDir())
	defer closeStore(t, store)
	message := searchUser("needle")
	for i := range 1001 {
		appendRaw(t, store, "thread"+strconv.Itoa(i), message)
	}
	for _, limit := range []int{0, 1001} {
		hits, err := store.Search(t.Context(), SearchQuery{Text: "needle", Limit: limit})
		if err != nil {
			t.Fatal(err)
		}
		if len(hits) != 1000 {
			t.Errorf("limit %d returned %d threads, want 1000", limit, len(hits))
		}
	}
}
