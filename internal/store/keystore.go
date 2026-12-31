package store

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"agy-account/internal/keyring"
)

const (
	// MasterKeyService is the OS keyring service name used to store agy-account's local AES master key.
	MasterKeyService = "agy-account"
	masterKeyBytes   = 32
	keyOpTimeout     = 8 * time.Second
)

// KeyStorageStatus describes where the local store's AES-256 master key is persisted.
type KeyStorageStatus struct {
	Mode          string      `json:"mode"` // "os-keyring", "file", "uninitialized"
	BackendName   string      `json:"backend_name,omitempty"`
	KeyPath       string      `json:"key_path"`
	KeyFileExists bool        `json:"key_file_exists"`
	KeyFileMode   os.FileMode `json:"key_file_mode,omitempty"`
	HasEncrypted  bool        `json:"has_encrypted_files"`
}

// KeyProvider abstracts loading, generating, and inspecting the store's 32-byte AES-256 key.
type KeyProvider interface {
	LoadOrCreateKey(ctx context.Context) ([]byte, error)
	Status(ctx context.Context) (*KeyStorageStatus, error)
}

// KeyringKeyProvider stores the store's master AES-256 key in the OS keyring
// (macOS Keychain / Linux Secret Service) and automatically migrates legacy
// plaintext `encryption.key` files when the keyring is available and unlocked.
type KeyringKeyProvider struct {
	BaseDir string
	Backend keyring.Backend
}

// NewKeyringKeyProvider constructs a KeyringKeyProvider bound to baseDir and backend.
func NewKeyringKeyProvider(baseDir string, backend keyring.Backend) *KeyringKeyProvider {
	return &KeyringKeyProvider{
		BaseDir: baseDir,
		Backend: backend,
	}
}

// MasterKeyAccount returns the keyring account identifier scoped to baseDir.
func MasterKeyAccount(baseDir string) string {
	clean := filepath.Clean(strings.TrimSpace(baseDir))
	sum := sha256.Sum256([]byte(clean))
	return "master-key-" + hex.EncodeToString(sum[:8])
}

func useFileKeyBackendOnly() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv("AGY_ACCOUNT_KEY_BACKEND")), "file")
}

// LoadOrCreateKey loads the 32-byte AES-256 key from the OS keyring (migrating any legacy
// `encryption.key` file if possible), falling back to a `0600` key file when unavailable.
func (k *KeyringKeyProvider) LoadOrCreateKey(ctx context.Context) ([]byte, error) {
	keyPath := filepath.Join(k.BaseDir, keyFileName)
	if useFileKeyBackendOnly() || k.Backend == nil || !k.Backend.Available() {
		return loadOrCreateFileKeySafe(k.BaseDir, keyPath)
	}

	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), keyOpTimeout)
		defer cancel()
	}

	account := MasterKeyAccount(k.BaseDir)
	rawKR, krErr := k.Backend.Get(ctx, MasterKeyService, account)
	switch {
	case krErr == nil:
		key, decErr := decodeHexKey(rawKR)
		if decErr != nil {
			return nil, fmt.Errorf("decoding keyring master key: %w", decErr)
		}
		// Clean up redundant legacy plaintext key file if it holds the exact same key.
		if fileKey, fErr := readExistingKeyFile(keyPath); fErr == nil && bytes.Equal(fileKey, key) {
			_ = os.Remove(keyPath)
		}
		return key, nil

	case errors.Is(krErr, keyring.ErrKeyringUnavailable):
		return loadOrCreateFileKeySafe(k.BaseDir, keyPath)
	case !errors.Is(krErr, keyring.ErrNotFound):
		// Keyring may be locked (e.g. headless SSH): allow legacy file key if present,
		// otherwise fail closed rather than generating a conflicting key.
		if fileKey, fErr := readExistingKeyFile(keyPath); fErr == nil {
			return fileKey, nil
		}
		return nil, fmt.Errorf("reading master key from %s: %w", k.Backend.Name(), krErr)
	}

	// Keyring has no master key yet. Migrate existing encryption.key if present.
	if fileKey, fErr := readExistingKeyFile(keyPath); fErr == nil {
		if k.persistAndVerify(ctx, account, fileKey) == nil {
			_ = os.Remove(keyPath)
		}
		return fileKey, nil
	} else if !errors.Is(fErr, os.ErrNotExist) {
		return nil, fmt.Errorf("reading key file %q: %w", keyPath, fErr)
	}

	if hasEncryptedData(k.BaseDir) {
		return nil, fmt.Errorf(
			"encrypted snapshots exist under %s, but master key is missing from %s and %s",
			k.BaseDir,
			k.Backend.Name(),
			keyPath,
		)
	}

	// Fresh store: generate a new random 32-byte key and prefer storing it in OS keyring.
	key := make([]byte, masterKeyBytes)
	if _, err := io.ReadFull(rand.Reader, key); err != nil {
		return nil, fmt.Errorf("generating random key: %w", err)
	}
	if k.persistAndVerify(ctx, account, key) == nil {
		return key, nil
	}

	// Fallback to 0600 file if keyring write fails (e.g. locked keyring).
	if err := os.MkdirAll(filepath.Dir(keyPath), 0o700); err != nil {
		return nil, fmt.Errorf("creating key directory: %w", err)
	}
	encoded := []byte(hex.EncodeToString(key) + "\n")
	if err := writeFileAtomic(keyPath, encoded, 0o600); err != nil {
		return nil, fmt.Errorf("saving key %q: %w", keyPath, err)
	}
	return key, nil
}

// Status inspects where the store's master key currently resides without modifying anything.
func (k *KeyringKeyProvider) Status(ctx context.Context) (*KeyStorageStatus, error) {
	keyPath := filepath.Join(k.BaseDir, keyFileName)
	st := &KeyStorageStatus{
		Mode:         "uninitialized",
		KeyPath:      keyPath,
		HasEncrypted: hasEncryptedData(k.BaseDir),
	}
	if info, err := os.Stat(keyPath); err == nil {
		st.KeyFileExists = true
		st.KeyFileMode = info.Mode().Perm()
		st.Mode = "file"
	} else if !errors.Is(err, os.ErrNotExist) {
		return st, fmt.Errorf("cannot stat encryption key %s: %w", keyPath, err)
	}

	if useFileKeyBackendOnly() || k.Backend == nil || !k.Backend.Available() {
		return st, nil
	}

	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), keyOpTimeout)
		defer cancel()
	}
	st.BackendName = k.Backend.Name()

	rawKR, krErr := k.Backend.Get(ctx, MasterKeyService, MasterKeyAccount(k.BaseDir))
	switch {
	case krErr == nil:
		if _, decErr := decodeHexKey(rawKR); decErr == nil {
			st.Mode = "os-keyring"
		}
		return st, nil
	case errors.Is(krErr, keyring.ErrNotFound), errors.Is(krErr, keyring.ErrKeyringUnavailable):
		return st, nil
	default:
		return st, krErr
	}
}

func (k *KeyringKeyProvider) persistAndVerify(ctx context.Context, account string, key []byte) error {
	encoded := []byte(hex.EncodeToString(key))
	if err := k.Backend.Set(ctx, MasterKeyService, account, encoded); err != nil {
		return err
	}
	readBack, err := k.Backend.Get(ctx, MasterKeyService, account)
	if err != nil {
		return err
	}
	decoded, err := decodeHexKey(readBack)
	if err != nil {
		return err
	}
	if !bytes.Equal(decoded, key) {
		return errors.New("keyring readback verification mismatch")
	}
	return nil
}

func loadOrCreateFileKeySafe(baseDir, keyPath string) ([]byte, error) {
	if key, err := readExistingKeyFile(keyPath); err == nil {
		return key, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("reading key %q: %w", keyPath, err)
	}

	if hasEncryptedData(baseDir) {
		return nil, fmt.Errorf("encrypted snapshots exist under %s, but key file %s is missing", baseDir, keyPath)
	}

	if err := os.MkdirAll(filepath.Dir(keyPath), 0o700); err != nil {
		return nil, fmt.Errorf("creating key directory: %w", err)
	}
	key := make([]byte, masterKeyBytes)
	if _, err := io.ReadFull(rand.Reader, key); err != nil {
		return nil, fmt.Errorf("generating random key: %w", err)
	}
	encoded := []byte(hex.EncodeToString(key) + "\n")
	if err := writeFileAtomic(keyPath, encoded, 0o600); err != nil {
		return nil, fmt.Errorf("saving key %q: %w", keyPath, err)
	}
	return key, nil
}

func readExistingKeyFile(keyPath string) ([]byte, error) {
	data, err := os.ReadFile(keyPath)
	if err != nil {
		return nil, err
	}
	return decodeHexKey(data)
}

func decodeHexKey(raw []byte) ([]byte, error) {
	key, err := hex.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil {
		return nil, err
	}
	if len(key) != masterKeyBytes {
		return nil, fmt.Errorf("invalid key length: got %d, want %d", len(key), masterKeyBytes)
	}
	return key, nil
}

func hasEncryptedData(baseDir string) bool {
	for _, sub := range []string{accountsDir, backupsDir} {
		entries, err := os.ReadDir(filepath.Join(baseDir, sub))
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".enc") {
				return true
			}
		}
	}
	return false
}
