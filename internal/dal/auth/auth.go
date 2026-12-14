package auth

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
)

var (
	ErrNoCredential = errors.New("auth: no credential")
	ErrSlotNotFound = errors.New("auth: credential slot not found")
)

type (
	Credential struct {
		Type      string `json:"type"`
		Key       string `json:"key,omitempty"`
		Access    string `json:"access,omitempty"`
		Refresh   string `json:"refresh,omitempty"`
		Expires   string `json:"expires,omitempty"`
		Account   string `json:"account,omitempty"`
		Email     string `json:"email,omitempty"`
		AccountID string `json:"account_id,omitempty"`
		OrgID     string `json:"org_id,omitempty"`
		OrgName   string `json:"org_name,omitempty"`
		Source    string `json:"source,omitempty"`
	}
	Store struct {
		mu           sync.Mutex
		dir          string
		slots        map[string][]Credential
		raw          map[string]jsontext.Value
		authInfo     os.FileInfo
		env          func(string) string
		secrets      map[string]string
		patterns     []pattern
		builtin      bool
		maskErr      error
		secretsDirty bool
	}
)

func (c Credential) IdentityKey() string {
	if c.Type == "api_key" || (c.Key != "" && c.Access == "" && c.Refresh == "") {
		sum := sha256.Sum256([]byte(c.Key))
		return "api_key:" + hex.EncodeToString(sum[:8])
	}
	account := strings.TrimSpace(cmp.Or(c.AccountID, c.Account))
	email := strings.ToLower(strings.TrimSpace(c.Email))
	orgID := strings.TrimSpace(c.OrgID)
	if account != "" || email != "" || orgID != "" {
		return "oauth:" + account + "|" + orgID + "|" + email
	}
	sum := sha256.Sum256([]byte(cmp.Or(c.Refresh, c.Access)))
	return "oauth:tok:" + hex.EncodeToString(sum[:8])
}

func (c Credential) DisplayLabel(index int) string {
	if label := cmp.Or(c.Email, c.AccountID, c.Account, c.OrgName, c.OrgID); label != "" {
		return label
	}
	if c.Type == "api_key" {
		return fmt.Sprintf("api-key-%d", index+1)
	}
	return fmt.Sprintf("slot-%d", index+1)
}

func Load(home string) (*Store, error) { return NewWithPatterns(home, nil) }

type Option func(*Store)

func WithBuiltinPatterns(enabled bool) Option {
	return func(store *Store) { store.builtin = enabled }
}

func NewWithPatterns(home string, patterns []string, options ...Option) (*Store, error) {
	store := &Store{
		dir: home, slots: map[string][]Credential{}, raw: map[string]jsontext.Value{},
		env: os.Getenv, secrets: map[string]string{}, builtin: true,
	}
	for _, option := range options {
		option(store)
	}
	if err := store.loadAuth(); err != nil {
		return nil, err
	}
	if err := store.loadSecrets(); err != nil {
		return nil, err
	}
	compiled, err := compilePatterns(patterns)
	if err != nil {
		return nil, err
	}
	store.patterns = compiled
	return store, nil
}

func (s *Store) authPath() string { return filepath.Join(s.dir, "auth.json") }

func (s *Store) loadAuth() error {
	info, raw, err := readSecureInfo(s.authPath())
	if err != nil {
		return err
	}
	slots, rawEntries := map[string][]Credential{}, map[string]jsontext.Value{}
	if raw != nil {
		err = readObject(raw, func(provider string, value jsontext.Value) error {
			decoded, decodeErr := decodeCredentialSlots(value)
			if decodeErr != nil {
				return fmt.Errorf("provider %q: %w", provider, decodeErr)
			}
			if len(decoded) > 0 {
				slots[provider] = decoded
			}
			rawEntries[provider] = value
			return nil
		})
	}
	if err != nil {
		return fmt.Errorf("auth.json: %w", err)
	}
	s.slots, s.raw, s.authInfo = slots, rawEntries, info
	return nil
}

func (s *Store) AdoptExternalChanges() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reloadAuthIfChanged()
}

func (s *Store) reloadAuthIfChanged() error {
	info, err := os.Lstat(s.authPath())
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		info = nil
	} else if err != nil {
		return fmt.Errorf("inspect auth.json: %w", err)
	}
	if sameAuthFile(s.authInfo, info) {
		return nil
	}
	return s.loadAuth()
}

func sameAuthFile(previous, current os.FileInfo) bool {
	if previous == nil || current == nil {
		return previous == nil && current == nil
	}
	return os.SameFile(previous, current) && previous.ModTime().Equal(current.ModTime()) && previous.Size() == current.Size()
}

func openAuthLock(dir string) (*os.File, error) {
	if dirErr := ProtectHomeDir(dir); dirErr != nil {
		return nil, fmt.Errorf("create credential directory: %w", dirErr)
	}
	file, err := os.OpenFile(filepath.Join(dir, "auth.lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open auth.lock: %w", err)
	}
	return file, nil
}

func (s *Store) updateAuth(apply func()) error {
	return s.updateAuthErr(func() error {
		apply()
		return nil
	})
}

func (s *Store) updateAuthErr(apply func() error) error {
	unlock, err := LockHome(s.dir)
	if err != nil {
		return err
	}
	err = s.rewriteAuthErr(apply)
	if err != nil {
		if loadErr := s.loadAuth(); loadErr != nil {
			s.authInfo = nil
		}
	}
	return errors.Join(err, unlock())
}

func (s *Store) rewriteAuthErr(apply func() error) error {
	if err := s.loadAuth(); err != nil {
		return err
	}
	if err := apply(); err != nil {
		return err
	}
	if err := WriteSecure(s.authPath(), s.encodeAuth); err != nil {
		return err
	}
	info, err := os.Lstat(s.authPath())
	if err != nil {
		return fmt.Errorf("inspect auth.json: %w", err)
	}
	s.authInfo = info
	return nil
}

func (s *Store) loadSecrets() error {
	_, raw, err := readSecureInfo(filepath.Join(s.dir, "secrets.json"))
	if err != nil || raw == nil {
		return err
	}
	err = readObject(raw, func(placeholder string, value jsontext.Value) error {
		secret, decodeErr := jsonString(value)
		if decodeErr != nil {
			return fmt.Errorf("placeholder %q: %w", placeholder, decodeErr)
		}
		s.secrets[placeholder] = secret
		return nil
	})
	if err != nil {
		return fmt.Errorf("secrets.json: %w", err)
	}
	return nil
}

func readObject(raw []byte, visit func(string, jsontext.Value) error) error {
	decoder := jsontext.NewDecoder(bytes.NewReader(raw))
	start, err := decoder.ReadToken()
	if err != nil {
		return fmt.Errorf("read object start: %w", err)
	}
	if start.Kind() != jsontext.KindBeginObject {
		return errors.New("expected a JSON object")
	}
	for decoder.PeekKind() != jsontext.KindEndObject {
		name, err := decoder.ReadToken()
		if err != nil {
			return fmt.Errorf("read object name: %w", err)
		}
		provider := name.String()
		value, err := decoder.ReadValue()
		if err != nil {
			return fmt.Errorf("read object value: %w", err)
		}
		value = bytes.Clone(value)
		if err := visit(provider, value); err != nil {
			return err
		}
	}
	if _, err := decoder.ReadToken(); err != nil {
		return fmt.Errorf("read object end: %w", err)
	}
	if _, err := decoder.ReadToken(); !errors.Is(err, io.EOF) {
		return errors.New("unexpected data after JSON object")
	}
	return nil
}

func decodeCredentialSlots(raw jsontext.Value) ([]Credential, error) {
	if raw.Kind() != '[' {
		credential, err := decodeCredential(raw)
		if err != nil {
			return nil, err
		}
		return []Credential{credential}, nil
	}
	decoder := jsontext.NewDecoder(bytes.NewReader(raw))
	if _, err := decoder.ReadToken(); err != nil {
		return nil, fmt.Errorf("read slots array start: %w", err)
	}
	var slots []Credential
	for decoder.PeekKind() != ']' {
		item, err := decoder.ReadValue()
		if err != nil {
			return nil, fmt.Errorf("read slot %d: %w", len(slots), err)
		}
		credential, err := decodeCredential(bytes.Clone(item))
		if err != nil {
			return nil, fmt.Errorf("slot %d: %w", len(slots), err)
		}
		slots = append(slots, credential)
	}
	if _, err := decoder.ReadToken(); err != nil {
		return nil, fmt.Errorf("read slots array end: %w", err)
	}
	if _, err := decoder.ReadToken(); !errors.Is(err, io.EOF) {
		return nil, errors.New("unexpected data after credential array")
	}
	return slots, nil
}

func decodeCredential(raw jsontext.Value) (Credential, error) {
	var c Credential
	err := readObject(raw, func(name string, value jsontext.Value) error {
		return assignCredentialField(&c, name, value)
	})
	return c, err
}

func assignCredentialField(c *Credential, name string, value jsontext.Value) error {
	target := credentialFieldPointer(c, name)
	if target == nil {
		return nil
	}
	text, err := jsonString(value)
	if err != nil {
		return fmt.Errorf("field %q: %w", name, err)
	}
	*target = text
	return nil
}

func credentialFieldPointer(c *Credential, name string) *string {
	if target := coreFieldPointer(c, name); target != nil {
		return target
	}
	return metadataFieldPointer(c, name)
}

func coreFieldPointer(c *Credential, name string) *string {
	switch name {
	case "type":
		return &c.Type
	case "key":
		return &c.Key
	case "access":
		return &c.Access
	case "refresh":
		return &c.Refresh
	case "expires":
		return &c.Expires
	case "account":
		return &c.Account
	default:
		return nil
	}
}

func metadataFieldPointer(c *Credential, name string) *string {
	switch name {
	case "email":
		return &c.Email
	case "account_id", "accountId":
		return &c.AccountID
	case "org_id", "orgId":
		return &c.OrgID
	case "org_name", "orgName":
		return &c.OrgName
	case "source":
		return &c.Source
	default:
		return nil
	}
}

func jsonString(raw jsontext.Value) (string, error) {
	decoder := jsontext.NewDecoder(bytes.NewReader(raw))
	token, err := decoder.ReadToken()
	if err != nil {
		return "", fmt.Errorf("read string: %w", err)
	}
	if token.Kind() != jsontext.KindString {
		return "", errors.New("expected a JSON string")
	}
	text := token.String()
	if _, err := decoder.ReadToken(); !errors.Is(err, io.EOF) {
		return "", errors.New("unexpected data after JSON string")
	}
	return text, nil
}

func readSecureInfo(path string) (os.FileInfo, []byte, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("inspect %s: %w", filepath.Base(path), err)
	}
	insecure := info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular()
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		insecure = true
	}
	if insecure {
		return nil, nil, fmt.Errorf("%s must be a regular file with mode 0600", filepath.Base(path))
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, fmt.Errorf("read %s: %w", filepath.Base(path), err)
	}
	return info, raw, nil
}

func (s *Store) Token(ctx context.Context, provider string) (Credential, error) {
	if err := ctx.Err(); err != nil {
		return Credential{}, fmt.Errorf("read %s credential: %w", provider, err)
	}
	if cred, ok := s.EnvCredential(provider, ""); ok {
		return cred, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.reloadAuthIfChanged(); err != nil {
		return Credential{}, fmt.Errorf("read %s credential: %w", provider, err)
	}
	list := s.slots[provider]
	if len(list) == 0 {
		return Credential{}, fmt.Errorf("%w for %s", ErrNoCredential, provider)
	}
	return list[0], nil
}

func (s *Store) TokenWithEnv(ctx context.Context, provider, apiEnv string) (Credential, error) {
	if err := ctx.Err(); err != nil {
		return Credential{}, fmt.Errorf("read %s credential: %w", provider, err)
	}
	if cred, ok := s.EnvCredential(provider, apiEnv); ok {
		return cred, nil
	}
	return s.Token(ctx, provider)
}

func (s *Store) EnvCredential(provider, apiEnv string) (Credential, bool) {
	creds := s.EnvCredentials(provider, apiEnv)
	if len(creds) == 0 {
		return Credential{}, false
	}
	return creds[0], true
}

func (s *Store) EnvCredentials(provider, apiEnv string) []Credential {
	return resolveEnvCredentials(s.env, provider, apiEnv)
}

func resolveEnvCredentials(lookup func(string) string, provider, apiEnv string) []Credential {
	if lookup == nil {
		return nil
	}
	id := strings.ToLower(strings.TrimSpace(provider))
	if id == WorkersAI {
		return workersEnvCredentials(lookup)
	}
	seen := make(map[string]struct{}, 4)
	var out []Credential
	if name := strings.TrimSpace(apiEnv); name != "" {
		out = appendEnvAPIKey(out, seen, lookup, name)
	}
	if spec, ok := providerEnvRegistry[id]; ok {
		for _, name := range spec.oauthEnvs {
			out = appendEnvOAuth(out, seen, lookup, name)
		}
		for _, name := range spec.apiKeyEnvs {
			out = appendEnvAPIKey(out, seen, lookup, name)
		}
		return out
	}
	if id != "" {
		out = appendEnvAPIKey(out, seen, lookup, synthesizedEnvKey(id))
	}
	return out
}

func appendEnvOAuth(out []Credential, seen map[string]struct{}, lookup func(string) string, envName string) []Credential {
	value := strings.TrimSpace(lookup(envName))
	if value == "" {
		return out
	}
	return appendUniqueEnvCred(out, seen, Credential{Type: "oauth", Access: value, Source: "env"})
}

func appendEnvAPIKey(out []Credential, seen map[string]struct{}, lookup func(string) string, envName string) []Credential {
	value := strings.TrimSpace(lookup(envName))
	if value == "" {
		return out
	}
	return appendUniqueEnvCred(out, seen, Credential{Type: "api_key", Key: value, Source: "env"})
}

func appendUniqueEnvCred(out []Credential, seen map[string]struct{}, cred Credential) []Credential {
	key := cred.IdentityKey()
	if _, dup := seen[key]; dup {
		return out
	}
	seen[key] = struct{}{}
	return append(out, cred)
}

func (s *Store) StoredSlots(ctx context.Context, provider string) ([]Credential, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("read %s slots: %w", provider, err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.reloadAuthIfChanged(); err != nil {
		return nil, fmt.Errorf("read %s slots: %w", provider, err)
	}
	return slices.Clone(s.slots[provider]), nil
}

func (s *Store) SetAPIKey(provider, key string) error {
	return s.SetCredential(provider, Credential{Type: "api_key", Key: key})
}

func (s *Store) SetCredential(provider string, c Credential) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	err := s.updateAuth(func() {
		s.slots[provider] = []Credential{c}
		delete(s.raw, provider)
	})
	if err != nil {
		return fmt.Errorf("store %s credential: %w", provider, err)
	}
	return nil
}

func (s *Store) AddSlot(provider string, c Credential) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	err := s.updateAuth(func() {
		existing := slices.Clone(s.slots[provider])
		identity := c.IdentityKey()
		replaced := false
		for index, item := range existing {
			if item.IdentityKey() == identity {
				existing[index] = c
				replaced = true
				break
			}
		}
		if !replaced {
			existing = append(existing, c)
		}
		s.slots[provider] = existing
		delete(s.raw, provider)
	})
	if err != nil {
		return fmt.Errorf("store %s credential slot: %w", provider, err)
	}
	return nil
}

func (s *Store) RemoveSlot(provider string, index int) error {
	_, err := s.RemoveSlotAt(provider, index)
	return err
}

func (s *Store) RemoveSlotAt(provider string, index int) (Credential, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var removed Credential
	err := s.updateAuthErr(func() error {
		existing := s.slots[provider]
		if index < 0 || index >= len(existing) {
			return fmt.Errorf("%w: slot %d out of range for %s", ErrSlotNotFound, index, provider)
		}
		removed = s.deleteSlotAtLocked(provider, index)
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrSlotNotFound) {
			return Credential{}, err
		}
		return Credential{}, fmt.Errorf("remove %s credential slot: %w", provider, err)
	}
	return removed, nil
}

func (s *Store) RemoveSlotByIdentity(provider, slotID string) (Credential, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var removed Credential
	err := s.updateAuthErr(func() error {
		idx := findSlotBySelector(provider, s.slots[provider], slotID)
		if idx < 0 {
			return fmt.Errorf("%w: slot %q for %s", ErrSlotNotFound, slotID, provider)
		}
		removed = s.deleteSlotAtLocked(provider, idx)
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrSlotNotFound) {
			return Credential{}, err
		}
		return Credential{}, fmt.Errorf("remove %s credential slot: %w", provider, err)
	}
	return removed, nil
}

func (s *Store) deleteSlotAtLocked(provider string, index int) Credential {
	existing := s.slots[provider]
	removed := existing[index]
	next := slices.Delete(slices.Clone(existing), index, index+1)
	if len(next) == 0 {
		delete(s.slots, provider)
	} else {
		s.slots[provider] = next
	}
	delete(s.raw, provider)
	return removed
}

func findSlotBySelector(provider string, list []Credential, slotID string) int {
	for index, item := range list {
		key := item.IdentityKey()
		if slotID == key || slotID == provider+":"+key {
			return index
		}
	}
	return -1
}

func (s *Store) SetCredentialIfUnchanged(provider string, previous, next Credential) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	written := false
	err := s.updateAuth(func() {
		var current Credential
		if len(s.slots[provider]) > 0 {
			current = s.slots[provider][0]
		}
		if current != previous {
			return
		}
		updated := slices.Clone(s.slots[provider])
		if len(updated) == 0 {
			updated = []Credential{next}
		} else {
			updated[0] = next
		}
		s.slots[provider] = updated
		delete(s.raw, provider)
		written = true
	})
	if err != nil {
		return false, fmt.Errorf("store %s credential: %w", provider, err)
	}
	return written, nil
}

func (s *Store) RefreshSlotUnderLock(ctx context.Context, provider, identityKey string, refresh func(context.Context, Credential) (Credential, bool, error)) (Credential, error) {
	if err := ctx.Err(); err != nil {
		return Credential{}, fmt.Errorf("refresh %s slot: %w", provider, err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	unlock, err := LockHome(s.dir)
	if err != nil {
		return Credential{}, err
	}
	result, refreshErr := s.refreshSlotLocked(ctx, provider, identityKey, refresh)
	return result, errors.Join(refreshErr, unlock())
}

func (s *Store) refreshSlotLocked(ctx context.Context, provider, identityKey string, refresh func(context.Context, Credential) (Credential, bool, error)) (Credential, error) {
	if err := s.loadAuth(); err != nil {
		return Credential{}, err
	}
	list := s.slots[provider]
	slotIndex := findSlotIndex(list, identityKey)
	if slotIndex < 0 {
		return Credential{}, fmt.Errorf("%w for %s slot %q", ErrNoCredential, provider, identityKey)
	}
	next, changed, err := refresh(ctx, list[slotIndex])
	if err != nil || !changed {
		return next, err
	}
	updated := slices.Clone(list)
	updated[slotIndex] = next
	s.slots[provider] = updated
	delete(s.raw, provider)
	if err := WriteSecure(s.authPath(), s.encodeAuth); err != nil {
		if loadErr := s.loadAuth(); loadErr != nil {
			s.authInfo = nil
		}
		return Credential{}, err
	}
	if info, statErr := os.Lstat(s.authPath()); statErr == nil {
		s.authInfo = info
	}
	return next, nil
}

func findSlotIndex(list []Credential, identityKey string) int {
	for index, item := range list {
		if item.IdentityKey() == identityKey {
			return index
		}
	}
	return -1
}

func (s *Store) Logout(provider string) error {
	_, err := s.LogoutCredentials(provider)
	return err
}

func (s *Store) LogoutCredentials(provider string) ([]Credential, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var removed []Credential
	err := s.updateAuth(func() {
		removed = slices.Clone(s.slots[provider])
		delete(s.slots, provider)
		delete(s.raw, provider)
	})
	if err != nil {
		return nil, fmt.Errorf("remove %s credential: %w", provider, err)
	}
	return removed, nil
}

type ProviderEntry struct {
	ID         string
	Credential Credential
	Slots      []Credential
}

func (s *Store) Entries() []ProviderEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reloadForMask()
	entries := make([]ProviderEntry, 0, len(s.slots))
	for _, id := range sortedSlotIDs(s.slots) {
		list := slices.Clone(s.slots[id])
		if len(list) == 0 {
			continue
		}
		entries = append(entries, ProviderEntry{ID: id, Credential: list[0], Slots: list})
	}
	return entries
}

func sortedSlotIDs(credentials map[string][]Credential) []string {
	return slices.Sorted(maps.Keys(credentials))
}

func (s *Store) encodeAuth(encoder *jsontext.Encoder) error {
	if err := encoder.WriteToken(jsontext.BeginObject); err != nil {
		return fmt.Errorf("write auth object: %w", err)
	}
	keys := make(map[string]struct{}, len(s.slots)+len(s.raw))
	for id := range s.slots {
		keys[id] = struct{}{}
	}
	for id := range s.raw {
		keys[id] = struct{}{}
	}
	for _, provider := range slices.Sorted(maps.Keys(keys)) {
		if err := encoder.WriteToken(jsontext.String(provider)); err != nil {
			return fmt.Errorf("write provider name: %w", err)
		}
		if err := writeAuthValue(encoder, s.raw[provider], s.slots[provider]); err != nil {
			return fmt.Errorf("write provider %s: %w", provider, err)
		}
	}
	if err := encoder.WriteToken(jsontext.EndObject); err != nil {
		return fmt.Errorf("finish auth object: %w", err)
	}
	return nil
}

func writeAuthValue(encoder *jsontext.Encoder, raw jsontext.Value, list []Credential) error {
	if raw != nil {
		if err := encoder.WriteValue(raw); err != nil {
			return fmt.Errorf("write raw credential: %w", err)
		}
		return nil
	}
	if len(list) == 1 {
		return writeCredential(encoder, list[0])
	}
	return writeCredentialSlots(encoder, list)
}

func writeCredentialSlots(encoder *jsontext.Encoder, list []Credential) error {
	if err := encoder.WriteToken(jsontext.BeginArray); err != nil {
		return fmt.Errorf("write credential slots: %w", err)
	}
	for _, c := range list {
		if err := writeCredential(encoder, c); err != nil {
			return err
		}
	}
	if err := encoder.WriteToken(jsontext.EndArray); err != nil {
		return fmt.Errorf("finish credential slots: %w", err)
	}
	return nil
}

func writeCredential(encoder *jsontext.Encoder, c Credential) error {
	if err := encoder.WriteToken(jsontext.BeginObject); err != nil {
		return fmt.Errorf("write credential: %w", err)
	}
	fields := []struct{ name, val string }{
		{"type", c.Type},
		{"key", c.Key},
		{"access", c.Access},
		{"refresh", c.Refresh},
		{"expires", c.Expires},
		{"account", c.Account},
		{"email", c.Email},
		{"account_id", c.AccountID},
		{"org_id", c.OrgID},
		{"org_name", c.OrgName},
		{"source", c.Source},
	}
	for _, f := range fields {
		if f.val == "" {
			continue
		}
		if err := encoder.WriteToken(jsontext.String(f.name)); err != nil {
			return fmt.Errorf("write credential field: %w", err)
		}
		if err := encoder.WriteToken(jsontext.String(f.val)); err != nil {
			return fmt.Errorf("write credential value: %w", err)
		}
	}
	if err := encoder.WriteToken(jsontext.EndObject); err != nil {
		return fmt.Errorf("finish credential: %w", err)
	}
	return nil
}

func WriteSecure(path string, encode func(*jsontext.Encoder) error) error {
	if dirErr := ProtectHomeDir(filepath.Dir(path)); dirErr != nil {
		return fmt.Errorf("create credential directory: %w", dirErr)
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".credentials-*.tmp")
	if err != nil {
		return fmt.Errorf("create temporary credential file: %w", err)
	}
	temporary := file.Name()
	defer func() { _ = os.Remove(temporary) }()
	if err := file.Chmod(0o600); err != nil {
		return errors.Join(fmt.Errorf("secure temporary credential file: %w", err), file.Close())
	}
	if err := encode(jsontext.NewEncoder(file)); err != nil {
		return errors.Join(err, file.Close())
	}
	if err := file.Sync(); err != nil {
		return errors.Join(fmt.Errorf("sync credential file: %w", err), file.Close())
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close credential file: %w", err)
	}
	if err := os.Rename(temporary, path); err != nil {
		return fmt.Errorf("replace %s: %w", filepath.Base(path), err)
	}
	return syncDir(filepath.Dir(path))
}

func syncDir(dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	directory, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("open %s: %w", dir, err)
	}
	syncErr := directory.Sync()
	closeErr := directory.Close()
	if syncErr != nil {
		return fmt.Errorf("fsync %s: %w", dir, syncErr)
	}
	return closeErr
}

func (s *Store) Dir() string { return s.dir }
