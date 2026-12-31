package keyring

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	// DefaultService is the OS keyring service name used by agy CLI.
	DefaultService = "gemini"
	// DefaultAccount is the legacy OS keyring account name used by agy CLI.
	DefaultAccount = "antigravity"
	// DefaultUnifiedAccount is the unified OS keyring account name used by agy CLI.
	DefaultUnifiedAccount = "antigravity-unified"
)

// ErrNotFound is returned when no credential exists in the backend or file mirror.
var ErrNotFound = errors.New("credential not found")

// ErrKeyringLocked is returned when the OS keyring exists but is locked, unreachable,
// or refuses non-interactive access (e.g. headless Linux SSH or locked macOS Keychain).
var ErrKeyringLocked = errors.New("keyring is locked or unreachable")

// Backend abstracts OS-native secret storage (macOS Keychain / Linux Secret Service).
type Backend interface {
	Name() string
	Available() bool
	Get(ctx context.Context, service, account string) ([]byte, error)
	Set(ctx context.Context, service, account string, secret []byte) error
	Delete(ctx context.Context, service, account string) error
}

// Prober is optionally implemented by keyring backends that can test whether the
// OS keyring service is actively reachable and unlocked without modifying secrets.
type Prober interface {
	Probe(ctx context.Context) error
}

// IsKeyringLocked reports whether err indicates a locked or unreachable OS keyring.
func IsKeyringLocked(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrKeyringLocked) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	lower := strings.ToLower(err.Error())
	for _, needle := range []string{
		"keyring is locked",
		"collection is locked",
		"keychain is locked",
		"user interaction is not allowed",
		"cannot autolaunch d-bus",
		"org.freedesktop.secrets",
		"no such interface",
		"dismissed",
	} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}

// LiveCredential holds the active credential payload read from OS keyring,
// unified session file, unified OAuth token file, and/or legacy CLI token mirror file.
type LiveCredential struct {
	UnifiedSession       []byte `json:"unified_session,omitempty"`
	UnifiedSessionMarker bool   `json:"unified_session_marker,omitempty"`
	UnifiedKeyring       []byte `json:"unified_keyring,omitempty"`
	UnifiedToken         []byte `json:"unified_token,omitempty"`
	KeyringSecret        []byte `json:"keyring_secret,omitempty"`
	FileMirror           []byte `json:"file_mirror,omitempty"`
	UnifiedFound         bool   `json:"unified_found"`
	UnifiedKeyringFound  bool   `json:"unified_keyring_found"`
	UnifiedTokenFound    bool   `json:"unified_token_found"`
	KeyringFound         bool   `json:"keyring_found"`
	FileFound            bool   `json:"file_found"`
}

// SyncReport summarizes what storage layers were updated during a switch or clear.
type SyncReport struct {
	BackendName           string   `json:"backend_name"`
	UnifiedUpdated        bool     `json:"unified_updated"`
	UnifiedKeyringUpdated bool     `json:"unified_keyring_updated,omitempty"`
	UnifiedTokenUpdated   bool     `json:"unified_token_updated,omitempty"`
	KeyringUpdated        bool     `json:"keyring_updated"`
	FileUpdated           bool     `json:"file_updated"`
	Warnings              []string `json:"warnings"`
}

// TokenMeta holds non-secret metadata derived from a credential payload.
type TokenMeta struct {
	Email       string `json:"email,omitempty"`
	Fingerprint string `json:"fingerprint"`
}

// Manager coordinates reading and writing agy credentials across unified session,
// unified OAuth token file/keyring, and legacy token mirror file/keyring.
type Manager struct {
	Backend            Backend
	Service            string
	Account            string
	UnifiedAccount     string
	TokenFile          string
	UnifiedTokenFile   string
	UnifiedSessionFile string
}

// DefaultUnifiedSessionFile returns the default path for Antigravity's unified session file.
func DefaultUnifiedSessionFile() (string, error) {
	if custom := strings.TrimSpace(os.Getenv("AGY_UNIFIED_SESSION_FILE")); custom != "" {
		return custom, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolving home directory: %w", err)
	}
	return filepath.Join(home, ".gemini", "antigravity-unified-session"), nil
}

// DefaultUnifiedTokenFile returns the default path for agy CLI's unified OAuth token file.
func DefaultUnifiedTokenFile() (string, error) {
	if custom := strings.TrimSpace(os.Getenv("AGY_UNIFIED_TOKEN_FILE")); custom != "" {
		return custom, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolving home directory: %w", err)
	}
	return filepath.Join(home, ".gemini", "antigravity-cli", "antigravity-oauth-token-unified"), nil
}

// DefaultTokenFile returns the default path for agy CLI's legacy token mirror file.
func DefaultTokenFile() (string, error) {
	if custom := strings.TrimSpace(os.Getenv("AGY_TOKEN_FILE")); custom != "" {
		return custom, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolving home directory: %w", err)
	}
	return filepath.Join(home, ".gemini", "antigravity-cli", "antigravity-oauth-token"), nil
}

// NewManager creates a Manager using the platform's native keyring backend and default token files.
func NewManager() (*Manager, error) {
	tokenFile, err := DefaultTokenFile()
	if err != nil {
		return nil, err
	}
	unifiedTokenFile, err := DefaultUnifiedTokenFile()
	if err != nil {
		return nil, err
	}
	unifiedFile, err := DefaultUnifiedSessionFile()
	if err != nil {
		return nil, err
	}
	return &Manager{
		Backend:            NewPlatformBackend(),
		Service:            DefaultService,
		Account:            DefaultAccount,
		UnifiedAccount:     DefaultUnifiedAccount,
		TokenFile:          tokenFile,
		UnifiedTokenFile:   unifiedTokenFile,
		UnifiedSessionFile: unifiedFile,
	}, nil
}

// ProbeBackend tests whether the configured keyring backend is available and unlocked.
func (m *Manager) ProbeBackend(ctx context.Context) error {
	if m == nil || m.Backend == nil || !m.Backend.Available() {
		return nil
	}
	prober, ok := m.Backend.(Prober)
	if !ok {
		return nil
	}
	return prober.Probe(ctx)
}

// PrimaryPayload returns the canonical secret bytes (preferring unified session,
// then unified keyring/token file, then legacy OS keyring/file mirror).
func (c *LiveCredential) PrimaryPayload() []byte {
	if len(c.UnifiedSession) > 0 {
		return c.UnifiedSession
	}
	if len(c.UnifiedKeyring) > 0 {
		return c.UnifiedKeyring
	}
	if len(c.UnifiedToken) > 0 {
		return c.UnifiedToken
	}
	if len(c.KeyringSecret) > 0 {
		return c.KeyringSecret
	}
	return c.FileMirror
}

// ReadLive reads the currently active credential from unified session file, unified
// keyring/token file, and legacy keyring/token mirror file.
func (m *Manager) ReadLive(ctx context.Context) (*LiveCredential, []string, error) {
	cred := &LiveCredential{}
	warnings := []string{}

	if m.UnifiedSessionFile != "" {
		data, err := os.ReadFile(m.UnifiedSessionFile)
		switch {
		case err == nil:
			cred.UnifiedSessionMarker = true
			if len(bytes.TrimSpace(data)) > 0 {
				cred.UnifiedSession = data
				cred.UnifiedFound = true
			}
		case !errors.Is(err, os.ErrNotExist):
			warnings = append(warnings, fmt.Sprintf("unified session read (%s): %v", m.UnifiedSessionFile, err))
		}
	}

	if m.Backend != nil && m.Backend.Available() {
		if m.UnifiedAccount != "" && m.UnifiedAccount != m.Account {
			secret, err := m.Backend.Get(ctx, m.Service, m.UnifiedAccount)
			switch {
			case err == nil && len(secret) > 0:
				cred.UnifiedKeyring = secret
				cred.UnifiedKeyringFound = true
			case err != nil && !errors.Is(err, ErrNotFound):
				warnings = append(warnings, fmt.Sprintf("unified keyring read (%s): %v", m.Backend.Name(), err))
			}
		}
		if m.Account != "" {
			secret, err := m.Backend.Get(ctx, m.Service, m.Account)
			switch {
			case err == nil && len(secret) > 0:
				cred.KeyringSecret = secret
				cred.KeyringFound = true
			case err != nil && !errors.Is(err, ErrNotFound):
				warnings = append(warnings, fmt.Sprintf("keyring read (%s): %v", m.Backend.Name(), err))
			}
		}
	}

	if m.UnifiedTokenFile != "" {
		data, err := os.ReadFile(m.UnifiedTokenFile)
		switch {
		case err == nil && len(bytes.TrimSpace(data)) > 0:
			cred.UnifiedToken = data
			cred.UnifiedTokenFound = true
		case err != nil && !errors.Is(err, os.ErrNotExist):
			warnings = append(warnings, fmt.Sprintf("unified token file read (%s): %v", m.UnifiedTokenFile, err))
		}
	}

	if m.TokenFile != "" {
		data, err := os.ReadFile(m.TokenFile)
		switch {
		case err == nil && len(bytes.TrimSpace(data)) > 0:
			cred.FileMirror = data
			cred.FileFound = true
		case err != nil && !errors.Is(err, os.ErrNotExist):
			warnings = append(warnings, fmt.Sprintf("token file read (%s): %v", m.TokenFile, err))
		}
	}

	if !cred.UnifiedFound && !cred.UnifiedKeyringFound && !cred.UnifiedTokenFound && !cred.KeyringFound && !cred.FileFound {
		return nil, warnings, ErrNotFound
	}

	return cred, warnings, nil
}

// WriteLive restores a saved credential across unified session file, unified
// keyring/token file, and legacy keyring/token mirror file while clearing stale shadowing files.
func (m *Manager) WriteLive(ctx context.Context, cred *LiveCredential) (*SyncReport, error) {
	if cred == nil || len(cred.PrimaryPayload()) == 0 {
		return nil, errors.New("cannot write empty credential")
	}

	report := &SyncReport{
		Warnings: []string{},
	}
	if m.Backend != nil {
		report.BackendName = m.Backend.Name()
	}

	unifiedKeyringPayload := cred.UnifiedKeyring
	if len(unifiedKeyringPayload) == 0 {
		unifiedKeyringPayload = cred.UnifiedToken
	}
	unifiedFilePayload := cred.UnifiedToken
	if len(unifiedFilePayload) == 0 {
		unifiedFilePayload = cred.UnifiedKeyring
	}

	if m.UnifiedSessionFile != "" {
		switch {
		case len(cred.UnifiedSession) > 0:
			if err := os.MkdirAll(filepath.Dir(m.UnifiedSessionFile), 0o700); err != nil {
				report.Warnings = append(report.Warnings, fmt.Sprintf("creating unified session dir failed: %v", err))
			} else if err := writeFileAtomic(m.UnifiedSessionFile, cred.UnifiedSession, 0o600); err != nil {
				report.Warnings = append(report.Warnings, fmt.Sprintf("writing unified session %q failed: %v", m.UnifiedSessionFile, err))
			} else {
				report.UnifiedUpdated = true
			}
		case cred.UnifiedSessionMarker || len(unifiedFilePayload) > 0 || len(unifiedKeyringPayload) > 0:
			// Preserve the empty unified-session marker file so agy stays in unified storage mode.
			if err := os.MkdirAll(filepath.Dir(m.UnifiedSessionFile), 0o700); err != nil {
				report.Warnings = append(report.Warnings, fmt.Sprintf("creating unified session dir failed: %v", err))
			} else if err := writeFileAtomic(m.UnifiedSessionFile, []byte{}, 0o600); err != nil {
				report.Warnings = append(report.Warnings, fmt.Sprintf("writing unified session marker %q failed: %v", m.UnifiedSessionFile, err))
			}
		default:
			if err := os.Remove(m.UnifiedSessionFile); err != nil && !errors.Is(err, os.ErrNotExist) {
				report.Warnings = append(report.Warnings, fmt.Sprintf("removing stale unified session %q failed: %v", m.UnifiedSessionFile, err))
			}
		}
	}

	if m.UnifiedAccount != "" && m.UnifiedAccount != m.Account {
		if len(unifiedKeyringPayload) > 0 {
			if m.Backend != nil && m.Backend.Available() {
				if err := m.Backend.Set(ctx, m.Service, m.UnifiedAccount, unifiedKeyringPayload); err != nil {
					report.Warnings = append(report.Warnings, fmt.Sprintf("unified keyring write (%s) failed: %v", m.Backend.Name(), err))
				} else {
					report.UnifiedKeyringUpdated = true
				}
			}
		} else if m.Backend != nil && m.Backend.Available() {
			if err := m.Backend.Delete(ctx, m.Service, m.UnifiedAccount); err != nil && !errors.Is(err, ErrNotFound) {
				report.Warnings = append(report.Warnings, fmt.Sprintf("removing stale unified keyring item failed: %v", err))
			}
		}
	}

	if m.UnifiedTokenFile != "" {
		if len(unifiedFilePayload) > 0 {
			if err := os.MkdirAll(filepath.Dir(m.UnifiedTokenFile), 0o700); err != nil {
				report.Warnings = append(report.Warnings, fmt.Sprintf("creating unified token dir failed: %v", err))
			} else if err := writeFileAtomic(m.UnifiedTokenFile, unifiedFilePayload, 0o600); err != nil {
				report.Warnings = append(report.Warnings, fmt.Sprintf("writing unified token %q failed: %v", m.UnifiedTokenFile, err))
			} else {
				report.UnifiedTokenUpdated = true
			}
		} else if err := os.Remove(m.UnifiedTokenFile); err != nil && !errors.Is(err, os.ErrNotExist) {
			report.Warnings = append(report.Warnings, fmt.Sprintf("removing stale unified token %q failed: %v", m.UnifiedTokenFile, err))
		}
	}

	keyringPayload := cred.KeyringSecret
	if len(keyringPayload) == 0 {
		keyringPayload = cred.FileMirror
	}
	filePayload := cred.FileMirror
	if len(filePayload) == 0 {
		filePayload = cred.KeyringSecret
	}

	if len(keyringPayload) > 0 {
		if m.Backend != nil && m.Backend.Available() && m.Account != "" {
			if err := m.Backend.Set(ctx, m.Service, m.Account, keyringPayload); err != nil {
				report.Warnings = append(report.Warnings, fmt.Sprintf("keyring write (%s) failed: %v", m.Backend.Name(), err))
			} else {
				report.KeyringUpdated = true
			}
		} else if m.Backend != nil && !report.UnifiedUpdated && !report.UnifiedTokenUpdated {
			report.Warnings = append(
				report.Warnings,
				fmt.Sprintf("keyring backend %q unavailable; wrote file storage only", m.Backend.Name()),
			)
		}
	} else if m.Backend != nil && m.Backend.Available() && m.Account != "" {
		// Clear stale legacy keyring item when restoring a unified-only snapshot.
		if err := m.Backend.Delete(ctx, m.Service, m.Account); err != nil && !errors.Is(err, ErrNotFound) {
			report.Warnings = append(report.Warnings, fmt.Sprintf("removing stale legacy keyring item failed: %v", err))
		}
	}

	if m.TokenFile != "" {
		if len(filePayload) > 0 {
			if err := os.MkdirAll(filepath.Dir(m.TokenFile), 0o700); err != nil {
				report.Warnings = append(report.Warnings, fmt.Sprintf("creating token mirror dir failed: %v", err))
			} else if err := writeFileAtomic(m.TokenFile, filePayload, 0o600); err != nil {
				report.Warnings = append(report.Warnings, fmt.Sprintf("writing token mirror %q failed: %v", m.TokenFile, err))
			} else {
				report.FileUpdated = true
			}
		} else if err := os.Remove(m.TokenFile); err != nil && !errors.Is(err, os.ErrNotExist) {
			report.Warnings = append(report.Warnings, fmt.Sprintf("removing stale token mirror %q failed: %v", m.TokenFile, err))
		}
	}

	if !report.UnifiedUpdated && !report.UnifiedKeyringUpdated && !report.UnifiedTokenUpdated && !report.KeyringUpdated && !report.FileUpdated {
		return report, fmt.Errorf("failed to update unified session, unified token, keyring, and token file: %s", strings.Join(report.Warnings, "; "))
	}

	return report, nil
}

// ClearLive deletes active credentials from unified session file, unified token/keyring,
// and legacy keyring/token mirror file.
func (m *Manager) ClearLive(ctx context.Context) (*SyncReport, error) {
	report := &SyncReport{
		Warnings: []string{},
	}
	if m.UnifiedSessionFile != "" {
		err := os.Remove(m.UnifiedSessionFile)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			report.Warnings = append(report.Warnings, fmt.Sprintf("removing unified session file failed: %v", err))
		} else {
			report.UnifiedUpdated = true
		}
	}

	if m.Backend != nil {
		report.BackendName = m.Backend.Name()
		if m.Backend.Available() {
			if m.UnifiedAccount != "" && m.UnifiedAccount != m.Account {
				err := m.Backend.Delete(ctx, m.Service, m.UnifiedAccount)
				if err != nil && !errors.Is(err, ErrNotFound) {
					report.Warnings = append(report.Warnings, fmt.Sprintf("unified keyring delete failed: %v", err))
				} else {
					report.UnifiedKeyringUpdated = true
				}
			}
			if m.Account != "" {
				err := m.Backend.Delete(ctx, m.Service, m.Account)
				if err != nil && !errors.Is(err, ErrNotFound) {
					report.Warnings = append(report.Warnings, fmt.Sprintf("keyring delete failed: %v", err))
				} else {
					report.KeyringUpdated = true
				}
			}
		}
	}

	if m.UnifiedTokenFile != "" {
		err := os.Remove(m.UnifiedTokenFile)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			report.Warnings = append(report.Warnings, fmt.Sprintf("removing unified token file failed: %v", err))
		} else {
			report.UnifiedTokenUpdated = true
		}
	}

	if m.TokenFile != "" {
		err := os.Remove(m.TokenFile)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			report.Warnings = append(report.Warnings, fmt.Sprintf("removing token file failed: %v", err))
		} else {
			report.FileUpdated = true
		}
	}

	return report, nil
}

// InspectMetadata extracts a non-secret fingerprint and best-effort email from raw credential bytes.
func InspectMetadata(raw []byte) TokenMeta {
	trimmed := bytes.TrimSpace(raw)
	sum := sha256.Sum256(trimmed)
	meta := TokenMeta{
		Fingerprint: hex.EncodeToString(sum[:6]),
	}

	var obj map[string]any
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return meta
	}

	if email := findEmailInMap(obj); email != "" {
		meta.Email = email
		return meta
	}

	// Check nested JWT (e.g. id_token) without logging or exposing the token itself.
	for _, key := range []string{"id_token", "idToken"} {
		if tok, ok := obj[key].(string); ok {
			if email := extractEmailFromJWT(tok); email != "" {
				meta.Email = email
				return meta
			}
		}
	}

	return meta
}

func findEmailInMap(m map[string]any) string {
	for _, key := range []string{"email", "account_email", "user_email", "userEmail"} {
		if val, ok := m[key].(string); ok && strings.Contains(val, "@") {
			return strings.TrimSpace(val)
		}
	}
	for _, val := range m {
		nested, ok := val.(map[string]any)
		if !ok {
			continue
		}
		if email := findEmailInMap(nested); email != "" {
			return email
		}
	}
	return ""
}

func extractEmailFromJWT(token string) string {
	parts := strings.Split(token, ".")
	if len(parts) < 2 {
		return ""
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ""
	}
	var claims map[string]any
	if err := json.Unmarshal(payload, &claims); err != nil {
		return ""
	}
	if email, ok := claims["email"].(string); ok && strings.Contains(email, "@") {
		return strings.TrimSpace(email)
	}
	return ""
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}
