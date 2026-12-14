package prompt

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const (
	MemoryHeading                = "\n\n## Project memory\n\nPatch .dalgona/MEMORY.md only to keep standing facts the user explicitly asked you to keep.\n\n"
	DefaultProjectMemoryMaxBytes = 32 * 1024
	projectMemoryRelativePath    = ".dalgona/MEMORY.md"
)

func MemorySuffix(memory string) string {
	return MemoryHeading + strings.TrimSpace(memory)
}

func AppendMemory(base, memory string) string {
	return base + MemorySuffix(memory)
}

func ReadProjectMemory(cwd string, maxBytes int) (string, bool, error) {
	if cwd == "" {
		return "", false, nil
	}
	if maxBytes <= 0 {
		maxBytes = DefaultProjectMemoryMaxBytes
	}
	resolved, exists, err := resolveProjectMemoryPath(cwd)
	if err != nil || !exists {
		return "", false, err
	}
	data, err := readBoundedMemoryFile(resolved, maxBytes)
	if err != nil {
		return "", false, err
	}
	truncated := truncateUTF8Bytes(data, maxBytes)
	if !utf8.ValidString(truncated) {
		return "", true, errors.New("memory: MEMORY.md is not valid UTF-8")
	}
	return strings.TrimSpace(truncated), true, nil
}

func resolveProjectMemoryPath(cwd string) (string, bool, error) {
	root, err := filepath.EvalSymlinks(filepath.Clean(cwd))
	if err != nil {
		return "", false, err
	}
	candidate := filepath.Join(root, filepath.FromSlash(projectMemoryRelativePath))
	if _, statErr := os.Lstat(candidate); errors.Is(statErr, os.ErrNotExist) {
		return "", false, nil
	}
	resolved, ok := regularWorkspaceFile(root, candidate)
	return resolved, ok, nil
}

func readBoundedMemoryFile(path string, maxBytes int) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	data, readErr := io.ReadAll(io.LimitReader(file, int64(maxBytes)+1))
	return data, errors.Join(readErr, file.Close())
}

func truncateUTF8Bytes(data []byte, limit int) string {
	if len(data) <= limit {
		return string(data)
	}
	end := limit
	for end > 0 && !utf8.RuneStart(data[end]) {
		end--
	}
	return string(data[:end])
}
