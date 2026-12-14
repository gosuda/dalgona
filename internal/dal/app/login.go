package app

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/charmbracelet/x/term"
	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/auth/oauth"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/decide"
	"github.com/gosuda/dalgona/internal/dal/model/claudesub"
)

func Login(ctx context.Context, store *auth.Store, provider string, env CLIEnv) error {
	return loginWithMode(ctx, store, provider, env, false)
}

func loginWithMode(ctx context.Context, store *auth.Store, provider string, env CLIEnv, add bool) error {
	lines := bufio.NewReader(env.Stdin)
	out := env.Stdout
	switch {
	case provider == "claudesub":
		return claudesubLogin(ctx, store, lines, out, add)
	case slices.Contains(auth.OAuthProviders(), provider):
		token, err := oauthLogin(ctx, provider, lines, out, env.providerLookup())
		if err != nil {
			return fmt.Errorf("login %s: %w", provider, err)
		}
		return saveStoreCredential(store, provider, credentialFrom(token), add)
	case slices.Contains(auth.APIKeyProviders(), provider):
		key, err := readSecretInput(env, apiKeyPrompt(provider))
		if err != nil {
			return fmt.Errorf("login %s: %w", provider, err)
		}
		return saveStoreAPIKey(ctx, store, provider, key, add)
	default:
		return fmt.Errorf("unknown provider %q; known providers: %s", provider, strings.Join(auth.Providers(), ", "))
	}
}

func apiKeyPrompt(provider string) string {
	if vendor, ok := decide.LookupVendor(provider); ok {
		return vendor.Label + "\n" + vendor.KeyHint + "\nAPI key: "
	}
	return fmt.Sprintf("Paste the %s API key: ", provider)
}

func LoginDevice(ctx context.Context, store *auth.Store, provider string, env CLIEnv) error {
	return loginDeviceWithMode(ctx, store, provider, env, false)
}

func loginDeviceWithMode(ctx context.Context, store *auth.Store, provider string, env CLIEnv, add bool) error {
	definition, _ := env.providerLookup()(provider)
	token, err := oauth.DeviceCode(ctx, definition, func(code, url string) {
		printDeviceCode(env.Stdout, provider, url, code)
	})
	if err != nil {
		return fmt.Errorf("login %s: %w", provider, err)
	}
	return saveStoreCredential(store, provider, credentialFrom(token), add)
}

func saveStoreCredential(store *auth.Store, provider string, cred auth.Credential, add bool) error {
	if add {
		return store.AddSlot(provider, cred)
	}
	return store.SetCredential(provider, cred)
}

func saveStoreAPIKey(ctx context.Context, store *auth.Store, provider, key string, add bool) error {
	if vendor, ok := decide.LookupVendor(provider); ok && vendor.DecisionsOnly {
		if err := vendor.CheckKey(ctx, key); err != nil {
			return err
		}
	}
	return saveStoreCredential(store, provider, auth.Credential{Type: "api_key", Key: key}, add)
}

func claudesubLogin(ctx context.Context, store *auth.Store, lines *bufio.Reader, out io.Writer, add bool) error {
	baseDir := claudesubConfigDir(config.Config{}, store)
	stageDir, err := claudesub.PrepareSlotStageDir(baseDir)
	if err != nil {
		return fmt.Errorf("login claudesub: %w", err)
	}
	promoted := false
	defer func() {
		if !promoted {
			_ = os.RemoveAll(stageDir)
		}
	}()
	done := make(chan struct{})
	defer close(done)
	codeCh := startClaudeCodeInput(done, lines)
	status, err := claudesub.Login(ctx, claudesub.LoginOptions{
		ConfigDir: stageDir,
		Method:    claudesub.LoginMethodBrowser,
		OnURL:     writeClaudeLoginURL(out, "Open this URL to log in to anthropic:\n%s\n"),
		OnManual:  writeClaudeLoginURL(out, "Or open this URL manually:\n%s\n"),
		CodeInput: codeCh,
	})
	if err != nil {
		return fmt.Errorf("login claudesub: %w", err)
	}
	if err := finalizeClaudeSubLogin(ctx, store, stageDir, status, add); err != nil {
		return err
	}
	promoted = true
	return nil
}

func writeClaudeLoginURL(out io.Writer, format string) func(string) {
	return func(u string) {
		if out != nil {
			_, _ = fmt.Fprintf(out, format, u)
		}
	}
}

func finalizeClaudeSubLogin(ctx context.Context, store *auth.Store, stageDir string, status claudesub.AuthStatus, add bool) error {
	baseDir := claudesubConfigDir(config.Config{}, store)
	cred := buildClaudeSubCredential(status)
	var stale []auth.Credential
	if !add {
		stale = staleClaudeSubSlots(ctx, store, cred.IdentityKey())
	}
	if err := claudesub.PromoteSlotDir(stageDir, claudesub.SlotConfigDir(baseDir, cred.IdentityKey())); err != nil {
		return fmt.Errorf("login claudesub: %w", err)
	}
	if err := saveStoreCredential(store, "anthropic", cred, add); err != nil {
		return err
	}
	for _, old := range stale {
		claudesub.RemoveSlotConfigDir(ctx, "", baseDir, old.IdentityKey(), nil)
	}
	return nil
}

func staleClaudeSubSlots(ctx context.Context, store *auth.Store, keepIdentity string) []auth.Credential {
	if store == nil {
		return nil
	}
	slots, err := store.StoredSlots(ctx, "anthropic")
	if err != nil {
		return nil
	}
	var out []auth.Credential
	for _, slot := range slots {
		if isClaudeSubCredential(slot) && slot.IdentityKey() != keepIdentity {
			out = append(out, slot)
		}
	}
	return out
}

func buildClaudeSubCredential(status claudesub.AuthStatus) auth.Credential {
	accountID := ""
	if strings.TrimSpace(status.Email) == "" && strings.TrimSpace(status.OrgID) == "" {
		accountID = claudesub.NewSlotID()
	}
	return auth.Credential{
		Type:      "claudesub",
		Access:    "claudesub",
		Account:   cmp.Or(status.SubscriptionType, "claude.ai"),
		AccountID: accountID,
		Email:     status.Email,
		OrgID:     status.OrgID,
		OrgName:   status.OrgName,
		Source:    "claudesub",
	}
}

func startClaudeCodeInput(done <-chan struct{}, lines *bufio.Reader) <-chan string {
	if lines == nil {
		return nil
	}
	codeCh := make(chan string, 1)
	go func() {
		for {
			line, err := lines.ReadString('\n')
			if trimmed := strings.TrimSpace(line); trimmed != "" {
				select {
				case codeCh <- trimmed:
				case <-done:
					return
				}
			}
			if err != nil {
				<-done
				return
			}
		}
	}()
	return codeCh
}

func readSecretInput(env CLIEnv, prompt string) (string, error) {
	if env.Stdin == nil {
		return "", errors.New("no API key was entered")
	}
	if file, ok := env.Stdin.(*os.File); ok && term.IsTerminal(file.Fd()) {
		return readTTYSecret(file, env.Stdout, prompt)
	}
	return readPipedSecret(env.Stdin, env.Stdout, prompt)
}

func readTTYSecret(file *os.File, out io.Writer, prompt string) (string, error) {
	writePrompt(out, prompt)
	raw, err := term.ReadPassword(file.Fd())
	if out != nil {
		_, _ = fmt.Fprintln(out)
	}
	return trimSecretResult(string(raw), err)
}

func readPipedSecret(in io.Reader, out io.Writer, prompt string) (string, error) {
	writePrompt(out, prompt)
	line, err := bufio.NewReader(in).ReadString('\n')
	return trimSecretResult(line, err)
}

func writePrompt(out io.Writer, prompt string) {
	if prompt != "" && out != nil {
		_, _ = fmt.Fprint(out, prompt)
	}
}

func trimSecretResult(raw string, err error) (string, error) {
	key := strings.TrimSpace(raw)
	if key == "" {
		return "", errors.Join(errors.New("no API key was entered"), ignoreEOF(err))
	}
	return key, nil
}

func printDeviceCode(out io.Writer, provider, url, code string) {
	fmt.Fprintf(out, "Open %s and enter the code %s to log in to %s.\n", url, code, provider)
}

func ignoreEOF(err error) error {
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

func printBrowserLogin(out io.Writer, provider, url string) error {
	if provider == "openrouter" {
		if _, err := fmt.Fprintln(out, "OpenRouter sign-in enables both chat and the decision model."); err != nil {
			return err
		}
	}
	_, err := fmt.Fprintf(out, "Open this URL to log in to %s:\n%s\n", provider, url)
	return err
}

func oauthLogin(ctx context.Context, provider string, lines *bufio.Reader, out io.Writer, lookup func(string) (oauth.Provider, bool)) (oauth.Token, error) {
	definition, ok := lookup(provider)
	if !ok {
		return oauth.Token{}, fmt.Errorf("no OAuth flow for %s", provider)
	}
	open := func(url string) error {
		return printBrowserLogin(out, provider, url)
	}
	if provider == "cursor" {
		return oauth.CursorPoll(ctx, definition, open, nil)
	}
	if provider == "copilot" || provider == "muse-code" || provider == "xai" || provider == "kimi" {
		return oauth.DeviceCode(ctx, definition, func(code, url string) { printDeviceCode(out, provider, url, code) })
	}
	paste := func(ctx context.Context) (string, error) {
		fmt.Fprint(out, "Or paste the redirect URL or code here: ")
		line, err := lines.ReadString('\n')
		if line = strings.TrimSpace(line); line != "" {
			return line, nil
		}
		if errors.Is(err, io.EOF) {
			<-ctx.Done()
			return "", ctx.Err()
		}
		return "", err
	}
	return oauth.PKCE(ctx, definition, open, paste)
}
