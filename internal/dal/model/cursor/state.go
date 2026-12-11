package cursor

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const (
	conversationIDFile = "conversation-id"
	checkpointFile     = "checkpoint"
	rotationFile       = "rotation.json"
	blobDir            = "blobs"
	maxConvRotations   = 3
	errPoisonedMessage = "cursor: conversation is poisoned for this session; use another provider"
)

type rotationRecord struct {
	BaseID      string `json:"base_id"`
	WireID      string `json:"wire_id"`
	PoisonCount int    `json:"poison_count"`
	Skip        bool   `json:"skip"`
}

type conversation struct {
	mu          sync.Mutex
	dir         string
	id          string
	wireID      string
	poisonCount int
	skip        bool
	checkpoint  []byte
	blobs       map[string][]byte
}

func openConversation(dir string) (*conversation, error) {
	conv := &conversation{dir: dir, blobs: make(map[string][]byte)}
	if dir == "" {
		id, err := randomUUID()
		conv.id = id
		conv.wireID = id
		return conv, err
	}
	if err := os.MkdirAll(filepath.Join(dir, blobDir), 0o700); err != nil {
		return nil, fmt.Errorf("cursor: create state dir: %w", err)
	}
	id, err := conv.loadID()
	if err != nil {
		return nil, err
	}
	conv.id = id
	conv.wireID = id
	if rotErr := conv.loadRotation(); rotErr != nil {
		return nil, rotErr
	}
	checkpoint, err := os.ReadFile(filepath.Join(dir, checkpointFile))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("cursor: read checkpoint: %w", err)
	}
	conv.checkpoint = checkpoint
	return conv, nil
}

func (c *conversation) loadRotation() error {
	raw, err := os.ReadFile(filepath.Join(c.dir, rotationFile))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("cursor: read rotation state: %w", err)
	}
	var rec rotationRecord
	if json.Unmarshal(raw, &rec) != nil || rec.BaseID != c.id || rec.WireID == "" {
		return nil
	}
	if rec.Skip {
		fresh, err := randomUUID()
		if err != nil {
			return err
		}
		c.wireID = fresh
		c.poisonCount = 0
		c.skip = false
		return c.persistRotationLocked()
	}
	c.wireID = rec.WireID
	c.poisonCount = rec.PoisonCount
	c.skip = rec.Skip
	return nil
}

func (c *conversation) persistRotationLocked() error {
	if c.dir == "" {
		return nil
	}
	rec := rotationRecord{
		BaseID:      c.id,
		WireID:      c.wireID,
		PoisonCount: c.poisonCount,
		Skip:        c.skip,
	}
	payload, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("cursor: encode rotation state: %w", err)
	}
	return writeAtomic(filepath.Join(c.dir, rotationFile), payload)
}

func (c *conversation) currentID() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.wireID != "" {
		return c.wireID
	}
	return c.id
}

func (c *conversation) recordZeroTokenPoison() (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.skip || c.poisonCount >= maxConvRotations {
		c.skip = true
		_ = c.persistRotationLocked()
		return false, errors.New(errPoisonedMessage)
	}
	fresh, err := randomUUID()
	if err != nil {
		return false, err
	}
	c.wireID = fresh
	c.poisonCount++
	if err := c.persistRotationLocked(); err != nil {
		return false, err
	}
	return true, nil
}

func (c *conversation) loadID() (string, error) {
	path := filepath.Join(c.dir, conversationIDFile)
	raw, err := os.ReadFile(path)
	if err == nil && len(strings.TrimSpace(string(raw))) != 0 {
		return strings.TrimSpace(string(raw)), nil
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("cursor: read conversation id: %w", err)
	}
	id, err := randomUUID()
	if err != nil {
		return "", err
	}
	return id, writeAtomic(path, []byte(id))
}

func (c *conversation) storeBlob(data []byte) []byte {
	sum := sha256.Sum256(data)
	c.mu.Lock()
	c.blobs[hex.EncodeToString(sum[:])] = data
	c.mu.Unlock()
	return sum[:]
}

func (c *conversation) blob(id []byte) []byte {
	key := hex.EncodeToString(id)
	c.mu.Lock()
	if data, ok := c.blobs[key]; ok {
		c.mu.Unlock()
		return data
	}
	dir := c.dir
	c.mu.Unlock()
	if dir == "" {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(dir, blobDir, key))
	if err != nil {
		return nil
	}
	c.mu.Lock()
	c.blobs[key] = data
	c.mu.Unlock()
	return data
}

func (c *conversation) setBlob(id, data []byte) error {
	key := hex.EncodeToString(id)
	owned := bytes.Clone(data)
	c.mu.Lock()
	c.blobs[key] = owned
	dir := c.dir
	c.mu.Unlock()
	if dir == "" {
		return nil
	}
	return writeAtomic(filepath.Join(dir, blobDir, key), owned)
}

func (c *conversation) saveCheckpoint(state []byte) error {
	c.mu.Lock()
	c.checkpoint = append(c.checkpoint[:0], state...)
	snapshot := bytes.Clone(c.checkpoint)
	dir := c.dir
	c.mu.Unlock()
	if dir == "" {
		return nil
	}
	return writeAtomic(filepath.Join(dir, checkpointFile), snapshot)
}

func (c *conversation) currentCheckpoint() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return bytes.Clone(c.checkpoint)
}

func writeAtomic(path string, data []byte) (err error) {
	temp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return fmt.Errorf("cursor: write %s: %w", filepath.Base(path), err)
	}
	name := temp.Name()
	defer func() {
		_ = temp.Close()
		if err != nil {
			_ = os.Remove(name)
		}
	}()
	if _, err = temp.Write(data); err != nil {
		return fmt.Errorf("cursor: write %s: %w", filepath.Base(path), err)
	}
	if err = temp.Close(); err != nil {
		return fmt.Errorf("cursor: write %s: %w", filepath.Base(path), err)
	}
	if err = os.Chmod(name, 0o600); err != nil {
		return fmt.Errorf("cursor: write %s: %w", filepath.Base(path), err)
	}
	if err = os.Rename(name, path); err != nil {
		return fmt.Errorf("cursor: write %s: %w", filepath.Base(path), err)
	}
	return nil
}

func randomUUID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("cursor: random id: %w", err)
	}
	raw[6] = raw[6]&0x0f | 0x40
	raw[8] = raw[8]&0x3f | 0x80
	hexed := hex.EncodeToString(raw[:])
	return hexed[0:8] + "-" + hexed[8:12] + "-" + hexed[12:16] + "-" + hexed[16:20] + "-" + hexed[20:32], nil
}
