// Package preferences persists non-secret CLI defaults (quota group, minimum quota,
// and restart policy) inside the encrypted profile store directory.
package preferences

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"agy-account/internal/store"
)

const (
	// RestartAuto restarts a running agy server immediately when needed.
	RestartAuto = "auto"
	// RestartWait waits for active turns before restarting the agy server.
	RestartWait = "wait"
	// RestartNever skips restarting the agy server.
	RestartNever = "never"
)

const (
	// GroupAll means no quota group filter.
	GroupAll = "all"
	// GroupGemini filters quota to Gemini buckets.
	GroupGemini = "gemini"
	// Group3P filters quota to third-party (Claude/GPT) buckets.
	Group3P = "3p"
)

const (
	preferencesFileName = "preferences.json"
	minQuotaLimit       = 100
)

// Settings holds persistent non-secret CLI defaults.
type Settings struct {
	Group    string `json:"group"`
	MinQuota int    `json:"min_quota"`
	Restart  string `json:"restart"`
}

// DefaultSettings returns the built-in defaults used when no preferences file exists.
func DefaultSettings() Settings {
	return Settings{
		Group:    GroupAll,
		MinQuota: 0,
		Restart:  RestartAuto,
	}
}

// RestartMode returns the effective restart mode: an explicitly set
// AGY_ACCOUNT_AUTO_RESTART environment variable overrides the saved default.
func (s Settings) RestartMode() string {
	if env := strings.ToLower(strings.TrimSpace(os.Getenv("AGY_ACCOUNT_AUTO_RESTART"))); env != "" {
		switch env {
		case "0", "false", "no", "off":
			return RestartNever
		default:
			return RestartAuto
		}
	}
	switch strings.ToLower(strings.TrimSpace(s.Restart)) {
	case RestartWait:
		return RestartWait
	case RestartNever:
		return RestartNever
	default:
		return RestartAuto
	}
}

// Path resolves the preferences file path inside baseDir (or the default store dir).
func Path(baseDir string) (string, error) {
	dir := strings.TrimSpace(baseDir)
	if dir == "" {
		var err error
		dir, err = store.DefaultBaseDir()
		if err != nil {
			return "", err
		}
	}
	return filepath.Join(dir, preferencesFileName), nil
}

// Load reads persisted preferences. A missing file yields DefaultSettings; malformed
// or invalid files return an error so callers can suggest `agy-account config --reset`.
func Load(baseDir string) (Settings, error) {
	defaults := DefaultSettings()
	path, err := Path(baseDir)
	if err != nil {
		return defaults, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return defaults, nil
	}
	if err != nil {
		return defaults, fmt.Errorf("reading preferences: %w", err)
	}
	var raw Settings
	if err := json.Unmarshal(data, &raw); err != nil {
		return defaults, fmt.Errorf("parsing preferences %q: %w", path, err)
	}
	normalized, err := Normalize(raw)
	if err != nil {
		return defaults, fmt.Errorf("invalid preferences %q: %w", path, err)
	}
	return normalized, nil
}

// Save validates, normalizes, and atomically writes preferences with private permissions.
func Save(baseDir string, settings Settings) (Settings, error) {
	normalized, err := Normalize(settings)
	if err != nil {
		return Settings{}, err
	}
	path, err := Path(baseDir)
	if err != nil {
		return Settings{}, err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Settings{}, fmt.Errorf("creating preferences dir %q: %w", dir, err)
	}

	data, err := json.MarshalIndent(normalized, "", "  ")
	if err != nil {
		return Settings{}, fmt.Errorf("encoding preferences: %w", err)
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(dir, ".preferences-*.tmp")
	if err != nil {
		return Settings{}, fmt.Errorf("creating temporary preferences file: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return Settings{}, fmt.Errorf("setting preferences permissions: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return Settings{}, fmt.Errorf("writing preferences: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return Settings{}, fmt.Errorf("syncing preferences: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return Settings{}, fmt.Errorf("closing preferences: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return Settings{}, fmt.Errorf("replacing preferences %q: %w", path, err)
	}
	cleanup = false
	return normalized, nil
}

// Reset removes the saved preferences file so built-in defaults apply again.
func Reset(baseDir string) error {
	path, err := Path(baseDir)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("removing preferences %q: %w", path, err)
	}
	return nil
}

// Normalize validates and canonicalizes settings values.
func Normalize(settings Settings) (Settings, error) {
	group, err := normalizeGroup(settings.Group)
	if err != nil {
		return Settings{}, err
	}
	if settings.MinQuota < 0 || settings.MinQuota > minQuotaLimit {
		return Settings{}, fmt.Errorf("min_quota must be between 0 and %d (got %d)", minQuotaLimit, settings.MinQuota)
	}
	restart, err := normalizeRestart(settings.Restart)
	if err != nil {
		return Settings{}, err
	}
	return Settings{
		Group:    group,
		MinQuota: settings.MinQuota,
		Restart:  restart,
	}, nil
}

func normalizeGroup(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "all":
		return GroupAll, nil
	case "gemini", "g":
		return GroupGemini, nil
	case "3p", "claude", "third-party", "thirdparty":
		return Group3P, nil
	default:
		return "", fmt.Errorf("invalid group %q: expected gemini, 3p, or all", raw)
	}
}

func normalizeRestart(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", RestartAuto:
		return RestartAuto, nil
	case RestartWait:
		return RestartWait, nil
	case RestartNever:
		return RestartNever, nil
	default:
		return "", fmt.Errorf("invalid restart mode %q: expected auto, wait, or never", raw)
	}
}
