package syntax

import (
	"context"
	"crypto/sha256"
	"fmt"
	"sync"
	"unicode"
)

const symbolIndexBudget = 16 << 20

var workspaceSymbols = symbolIndex{files: make(map[symbolContentKey]symbolFileResult)}

type symbolContentKey struct {
	language string
	digest   [sha256.Size]byte
}

type symbolFileResult struct {
	symbols []Symbol
	letters uint64
	bytes   int
}

type symbolIndex struct {
	mu    sync.Mutex
	files map[symbolContentKey]symbolFileResult
	used  int
}

func (index *symbolIndex) lookup(ctx context.Context, parser *Parser, job workspaceJob) (symbolFileResult, error) {
	if err := ctx.Err(); err != nil {
		return symbolFileResult{}, fmt.Errorf("syntax: %w", err)
	}
	key := symbolContentKey{job.lang.Name(), sha256.Sum256(job.data)}
	index.mu.Lock()
	file, ok := index.files[key]
	index.mu.Unlock()
	if ok {
		return file, nil
	}
	syms, report, err := parser.Symbols(ctx, job.data)
	if err != nil || report.Stopped {
		return symbolFileResult{}, err
	}
	file = symbolFileResult{symbols: syms, letters: symbolLetters("."), bytes: 256 + cap(syms)*80}
	for _, sym := range syms {
		file.letters |= symbolLetters(sym.Name) | symbolLetters(sym.Owner)
		file.bytes += len(sym.Name) + len(sym.Owner)
	}
	index.store(key, file)
	return file, nil
}

func (index *symbolIndex) store(key symbolContentKey, file symbolFileResult) {
	if file.bytes > symbolIndexBudget {
		return
	}
	index.mu.Lock()
	defer index.mu.Unlock()
	if _, ok := index.files[key]; ok {
		return
	}
	for k, old := range index.files {
		if index.used+file.bytes <= symbolIndexBudget {
			break
		}
		delete(index.files, k)
		index.used -= old.bytes
	}
	index.files[key] = file
	index.used += file.bytes
}

func symbolBit(r rune) rune {
	if r >= '0' && r <= '9' {
		return r - '0'
	}
	return unicode.ToLower(r) & 63
}

func symbolLetters(text string) uint64 {
	var letters uint64
	for _, r := range text {
		letters |= 1 << symbolBit(r)
	}
	return letters
}

func mayMatchSymbol(letters uint64, query string) bool {
	consecutive := 0
	for i, r := range query {
		if letters&(1<<symbolBit(r)) == 0 {
			consecutive = 0
			continue
		}
		consecutive++
		if i == 0 || consecutive == 3 {
			return true
		}
	}
	return query == ""
}
