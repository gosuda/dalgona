package rpcserver

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gosuda/dalgona/internal/dal/completion"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/tool/search"
)

const (
	fuzzyWalkLimit   = 100000
	fuzzyResultLimit = 50
	fuzzyQueryLimit  = 256
	fuzzyRootLimit   = 8
	fuzzyListTTL     = 5 * time.Second
)

var (
	fuzzyFiles = search.Files
	fuzzyNow   = time.Now
	fuzzyLists = &fuzzyListCache{entries: map[string]fuzzyListing{}, walking: map[string]chan struct{}{}}
)

type fuzzyListing struct {
	at    time.Time
	paths []string
}

type fuzzyListCache struct {
	mu      sync.Mutex
	entries map[string]fuzzyListing
	walking map[string]chan struct{}
}

func (c *fuzzyListCache) paths(root string) ([]string, error) {
	for {
		c.mu.Lock()
		if hit, ok := c.entries[root]; ok && fuzzyNow().Sub(hit.at) < fuzzyListTTL {
			c.mu.Unlock()
			return hit.paths, nil
		}
		if wait, busy := c.walking[root]; busy {
			c.mu.Unlock()
			<-wait
			continue
		}
		done := make(chan struct{})
		c.walking[root] = done
		c.mu.Unlock()
		return c.fill(root, done)
	}
}

func (c *fuzzyListCache) fill(root string, done chan struct{}) ([]string, error) {
	paths, err := fuzzyFiles(root, fuzzyWalkLimit)
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.walking, root)
	close(done)
	if err != nil {
		return nil, err
	}
	now := fuzzyNow()
	maps.DeleteFunc(c.entries, func(_ string, hit fuzzyListing) bool {
		return now.Sub(hit.at) >= fuzzyListTTL
	})
	c.entries[root] = fuzzyListing{at: now, paths: paths}
	return paths, nil
}

type fuzzySearch struct {
	cancel context.CancelFunc
}

type fuzzyParams struct {
	query string
	roots []string
	token string
}

func decodeFuzzyParams(params jsontext.Value) (fuzzyParams, error) {
	var p fuzzyParams
	err := decodeParams(params, func(name string, d *jsontext.Decoder) error {
		var err error
		switch name {
		case "query":
			p.query, err = rpc.ReadString(d)
		case "roots":
			err = rpc.ReadArray(d, func() error {
				root, readErr := rpc.ReadString(d)
				p.roots = append(p.roots, root)
				return readErr
			})
		case "cancellationToken":
			p.token, err = rpc.ReadString(d)
		default:
			err = d.SkipValue()
		}
		return err
	})
	return p, err
}

func (p fuzzyParams) validate() error {
	if p.query == "" {
		return invalidParams("query must not be empty")
	}
	if len(p.query) > fuzzyQueryLimit {
		return invalidParams("query is longer than 256 bytes")
	}
	if len(p.roots) == 0 || len(p.roots) > fuzzyRootLimit {
		return invalidParams("roots must hold 1 to 8 directories")
	}
	for _, root := range p.roots {
		if !filepath.IsAbs(root) {
			return invalidParams("root " + root + " must be absolute")
		}
		if info, err := os.Stat(root); err != nil || !info.IsDir() {
			return invalidParams("root " + root + " is not a directory")
		}
	}
	return nil
}

type fuzzyMatch struct {
	root, path string
	hit        completion.Match
}

type fuzzyResponse []fuzzyMatch

func (matches fuzzyResponse) Encode(o *rpc.Writer) {
	o.Open()
	o.Key("files")
	o.OpenArray()
	for _, m := range matches {
		o.Open()
		o.Str("root", m.root)
		o.Str("path", m.path)
		o.Str("file_name", filepath.Base(m.path))
		o.Str("match_type", "file")
		o.Int("score", int64(m.hit.Score))
		o.Key("indices")
		o.OpenArray()
		for _, index := range m.indices() {
			o.Token(jsontext.Int(int64(index)))
		}
		o.CloseArray()
		o.Close()
	}
	o.CloseArray()
	o.Close()
}

func (s *server) fuzzyFileSearch(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	p, err := decodeFuzzyParams(params)
	if err != nil {
		return nil, err
	}
	if err = p.validate(); err != nil {
		return nil, err
	}
	ctx, done := s.beginFuzzy(ctx, p.token)
	defer done()
	matches, err := runFuzzy(ctx, p)
	if ctx.Err() != nil {
		return rpc.Marshal(fuzzyResponse(nil))
	}
	if err != nil {
		return nil, internalError(err)
	}
	return rpc.Marshal(fuzzyResponse(matches))
}

func (s *server) beginFuzzy(ctx context.Context, token string) (context.Context, func()) {
	if token == "" {
		return ctx, func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	current := &fuzzySearch{cancel: cancel}
	s.supersedeFuzzy(token, current)
	return ctx, func() {
		cancel()
		s.forgetFuzzy(token, current)
	}
}

func (s *server) supersedeFuzzy(token string, current *fuzzySearch) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.searches == nil {
		s.searches = map[string]*fuzzySearch{}
	}
	if previous := s.searches[token]; previous != nil {
		previous.cancel()
	}
	s.searches[token] = current
}

func (s *server) forgetFuzzy(token string, current *fuzzySearch) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.searches[token] == current {
		delete(s.searches, token)
	}
}

func runFuzzy(ctx context.Context, p fuzzyParams) ([]fuzzyMatch, error) {
	var matches fuzzyResponse
	for _, root := range p.roots {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		paths, err := fuzzyLists.paths(root)
		if err != nil {
			return nil, err
		}
		matches, err = matches.rankFiles(ctx, p.query, root, paths, fuzzyResultLimit)
		if err != nil {
			return nil, err
		}
	}
	return matches, nil
}

func compareFuzzy(a, b fuzzyMatch) int {
	return cmp.Or(cmp.Compare(b.hit.Score, a.hit.Score), cmp.Compare(a.hit.Field, b.hit.Field), cmp.Compare(a.path, b.path), cmp.Compare(a.root, b.root))
}

func isASCII(text string) bool {
	for i := range len(text) {
		if text[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

func shortMatchStart(rel string, short []rune) int {
	start := -1
	for i, c := range rel {
		if unicode.ToLower(c) != short[0] {
			continue
		}
		if start < 0 {
			start = i
		}
		short = short[1:]
		if len(short) == 0 {
			return start
		}
	}
	return -1
}

func fileFields(pair *[2]string, rel string, short []rune) []string {
	start := 0
	if len(short) > 0 && isASCII(rel) {
		start = shortMatchStart(rel, short)
		if start < 0 {
			return nil
		}
	}
	pair[0], pair[1] = filepath.Base(rel), rel
	if start >= len(rel)-len(pair[0]) {
		return pair[:1]
	}
	return pair[:]
}

func (matches fuzzyResponse) rankFiles(ctx context.Context, query, root string, paths []string, limit int) ([]fuzzyMatch, error) {
	var short []rune
	if len(query) <= 3 && isASCII(query) {
		for _, c := range query {
			short = append(short, unicode.ToLower(c))
		}
	}
	const batchSize = 1024
	candidates := make([]completion.Candidate, min(len(paths), batchSize))
	fields := make([][2]string, min(len(paths), batchSize))
	for batch := range slices.Chunk(paths, batchSize) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for i, rel := range batch {
			candidates[i].Fields = fileFields(&fields[i], rel, short)
		}
		for _, hit := range completion.Rank(query, candidates[:len(batch)], 0) {
			rel := batch[hit.Index]
			matches = append(matches, fuzzyMatch{root: root, path: rel, hit: hit})
		}
		slices.SortFunc(matches, compareFuzzy)
		if len(matches) > limit {
			clear(matches[limit:])
			matches = matches[:limit]
		}
	}
	return matches, nil
}

func (m fuzzyMatch) indices() []int {
	offset := 0
	if m.hit.Field == 0 {
		offset = baseStart(m.path)
	}
	var indices []int
	for _, span := range m.hit.Spans {
		for i := span.Start; i < span.End; i++ {
			indices = append(indices, offset+i)
		}
	}
	return indices
}

func baseStart(path string) int {
	dir, _, found := strings.CutLast(path, "/")
	if !found {
		return 0
	}
	return utf8.RuneCountInString(dir) + 1
}
