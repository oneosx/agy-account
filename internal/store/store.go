package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"agy-account/internal/crypto"
	"agy-account/internal/keyring"
)

const (
	keyFileName       = "encryption.key"
	indexFileName     = "index.json"
	lockFileName      = ".lock"
	accountsDir       = "accounts"
	backupsDir        = "backups"
	DefaultMaxBackups = 20
)

var (
	// ErrAccountNotFound is returned when an alias does not exist in the store.
	ErrAccountNotFound = errors.New("account not found")
	// ErrAccountExists is returned when trying to rename to an already existing alias.
	ErrAccountExists = errors.New("account alias already exists")

	aliasPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)
)

// QuotaBucket represents a single quota window (e.g. 5h or weekly) for a model group.
type QuotaBucket struct {
	Group             string    `json:"group"`
	ID                string    `json:"id"`
	Window            string    `json:"window,omitempty"`
	RemainingFraction float64   `json:"remaining_fraction"`
	RemainingPercent  int       `json:"remaining_percent"`
	ResetTime         time.Time `json:"reset_time,omitempty"`
}

// QuotaSnapshot caches the latest non-secret quota summary observed for an account.
type QuotaSnapshot struct {
	CheckedAt time.Time     `json:"checked_at"`
	Summary   string        `json:"summary,omitempty"`
	Buckets   []QuotaBucket `json:"buckets,omitempty"`
}

// AccountMeta contains non-secret metadata persisted in index.json.
type AccountMeta struct {
	Alias       string         `json:"alias"`
	Email       string         `json:"email,omitempty"`
	Note        string         `json:"note,omitempty"`
	Priority    int            `json:"priority,omitempty"`
	Disabled    bool           `json:"disabled,omitempty"`
	Fingerprint string         `json:"fingerprint"`
	CreatedAt   time.Time      `json:"created_at"`
	UpdatedAt   time.Time      `json:"updated_at"`
	LastUsedAt  time.Time      `json:"last_used_at,omitempty"`
	Quota       *QuotaSnapshot `json:"quota,omitempty"`
}

// MetaPatch specifies optional metadata fields to update on a saved account.
type MetaPatch struct {
	Email    *string
	Note     *string
	Priority *int
	Disabled *bool
}

// BackupInfo describes an encrypted safety backup stored under backups/.
type BackupInfo struct {
	Name    string    `json:"name"`
	Path    string    `json:"path"`
	Size    int64     `json:"size"`
	ModTime time.Time `json:"mod_time"`
}

// ExportBundle is the plaintext payload encrypted inside a portable export file.
type ExportBundle struct {
	Version    int               `json:"version"`
	ExportedAt time.Time         `json:"exported_at"`
	Accounts   []ExportedAccount `json:"accounts"`
}

// ExportedAccount pairs metadata with its decrypted credential snapshot inside an encrypted export.
type ExportedAccount struct {
	Meta     AccountMeta     `json:"meta"`
	Snapshot AccountSnapshot `json:"snapshot"`
}

// ExportSummary reports what was included in an encrypted export bundle.
type ExportSummary struct {
	Count   int      `json:"count"`
	Aliases []string `json:"aliases"`
}

// ImportSummary reports how accounts were imported from an encrypted bundle.
type ImportSummary struct {
	Imported []string `json:"imported"`
	Updated  []string `json:"updated"`
	Skipped  []string `json:"skipped"`
}

// AccountSnapshot is the encrypted payload saved per account under accounts/<alias>.enc.
type AccountSnapshot struct {
	Alias                string    `json:"alias"`
	Email                string    `json:"email,omitempty"`
	UnifiedSession       []byte    `json:"unified_session,omitempty"`
	UnifiedSessionMarker bool      `json:"unified_session_marker,omitempty"`
	UnifiedKeyring       []byte    `json:"unified_keyring,omitempty"`
	UnifiedToken         []byte    `json:"unified_token,omitempty"`
	KeyringSecret        []byte    `json:"keyring_secret,omitempty"`
	FileMirror           []byte    `json:"file_mirror,omitempty"`
	SavedAt              time.Time `json:"saved_at"`
}

type indexFile struct {
	ActiveAlias   string        `json:"active_alias"`
	PreviousAlias string        `json:"previous_alias,omitempty"`
	Accounts      []AccountMeta `json:"accounts"`
}

// Store manages AES-256-GCM encrypted account snapshots and non-secret metadata.
type Store struct {
	BaseDir     string
	KeyProvider KeyProvider
	mu          sync.Mutex
	lockCtx     context.Context
}

// DefaultBaseDir resolves the storage root, preferring AGY_ACCOUNT_HOME,
// then XDG_CONFIG_HOME/agy-account, then ~/.config/agy-account.
func DefaultBaseDir() (string, error) {
	if custom := strings.TrimSpace(os.Getenv("AGY_ACCOUNT_HOME")); custom != "" {
		return custom, nil
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(xdg, "agy-account"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolving home directory: %w", err)
	}
	return filepath.Join(home, ".config", "agy-account"), nil
}

// Open initializes a Store at baseDir (or DefaultBaseDir when empty).
func Open(baseDir string) (*Store, error) {
	if strings.TrimSpace(baseDir) == "" {
		var err error
		baseDir, err = DefaultBaseDir()
		if err != nil {
			return nil, err
		}
	}
	return &Store{BaseDir: baseDir}, nil
}

// ValidateAlias checks that alias is safe for filenames and CLI usage.
func ValidateAlias(alias string) error {
	if !aliasPattern.MatchString(alias) {
		return fmt.Errorf("invalid alias %q: must start with alphanumeric and contain only [a-zA-Z0-9._-] (max 64 chars)", alias)
	}
	return nil
}

// Save encrypts and stores a live credential snapshot under alias.
func (s *Store) Save(alias, email, note string, live *keyring.LiveCredential) (*AccountMeta, error) {
	if err := ValidateAlias(alias); err != nil {
		return nil, err
	}
	if live == nil || len(live.PrimaryPayload()) == 0 {
		return nil, errors.New("cannot save empty live credential")
	}

	var saved AccountMeta
	err := s.withLock(true, func() error {
		if err := s.ensureDirs(); err != nil {
			return err
		}
		key, err := s.loadOrCreateKeyLocked()
		if err != nil {
			return err
		}

		metaInfo := keyring.InspectMetadata(live.PrimaryPayload())
		resolvedEmail := strings.TrimSpace(email)
		if resolvedEmail == "" {
			resolvedEmail = metaInfo.Email
		}

		now := time.Now().UTC()
		snap := AccountSnapshot{
			Alias:                alias,
			Email:                resolvedEmail,
			UnifiedSession:       live.UnifiedSession,
			UnifiedSessionMarker: live.UnifiedSessionMarker,
			UnifiedKeyring:       live.UnifiedKeyring,
			UnifiedToken:         live.UnifiedToken,
			KeyringSecret:        live.KeyringSecret,
			FileMirror:           live.FileMirror,
			SavedAt:              now,
		}
		idx, err := s.loadIndex()
		if err != nil {
			return err
		}

		updated := false
		for i := range idx.Accounts {
			if idx.Accounts[i].Alias != alias {
				continue
			}
			if resolvedEmail != "" {
				idx.Accounts[i].Email = resolvedEmail
			}
			if strings.TrimSpace(note) != "" {
				idx.Accounts[i].Note = strings.TrimSpace(note)
			}
			idx.Accounts[i].Fingerprint = metaInfo.Fingerprint
			idx.Accounts[i].UpdatedAt = now
			idx.Accounts[i].LastUsedAt = now
			saved = idx.Accounts[i]
			updated = true
			break
		}
		if !updated {
			saved = AccountMeta{
				Alias:       alias,
				Email:       resolvedEmail,
				Note:        strings.TrimSpace(note),
				Fingerprint: metaInfo.Fingerprint,
				CreatedAt:   now,
				UpdatedAt:   now,
				LastUsedAt:  now,
			}
			idx.Accounts = append(idx.Accounts, saved)
		}

		if idx.ActiveAlias != alias || idx.PreviousAlias == alias {
			idx.PreviousAlias = ""
		}
		idx.ActiveAlias = alias
		sortAccounts(idx.Accounts)
		return s.commitSnapshot(idx, key, snap)
	})
	if err != nil {
		return nil, err
	}
	return &saved, nil
}

// List returns all saved accounts sorted by alias alongside the recorded active alias.
func (s *Store) List() ([]AccountMeta, string, error) {
	var accounts []AccountMeta
	var activeAlias string
	err := s.withLock(false, func() error {
		idx, err := s.loadIndex()
		if err != nil {
			return err
		}
		accounts = make([]AccountMeta, len(idx.Accounts))
		copy(accounts, idx.Accounts)
		sortAccounts(accounts)
		activeAlias = idx.ActiveAlias
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	return accounts, activeAlias, nil
}

// GetSnapshot loads and decrypts the credential snapshot for alias.
func (s *Store) GetSnapshot(alias string) (*AccountSnapshot, error) {
	if err := ValidateAlias(alias); err != nil {
		return nil, err
	}
	var snap *AccountSnapshot
	err := s.withLock(false, func() error {
		var err error
		snap, err = s.getSnapshotLocked(alias)
		return err
	})
	if err != nil {
		return nil, err
	}
	return snap, nil
}

func (s *Store) getSnapshotLocked(alias string) (*AccountSnapshot, error) {
	path := s.accountPath(alias)
	ciphertext, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%w: %q", ErrAccountNotFound, alias)
		}
		return nil, fmt.Errorf("reading snapshot %q: %w", alias, err)
	}

	key, err := s.loadOrCreateKeyLocked()
	if err != nil {
		return nil, err
	}
	plaintext, err := crypto.Decrypt(key, ciphertext)
	if err != nil {
		return nil, fmt.Errorf("decrypting snapshot %q: %w", alias, err)
	}

	var snap AccountSnapshot
	if err := json.Unmarshal(plaintext, &snap); err != nil {
		return nil, fmt.Errorf("parsing snapshot %q: %w", alias, err)
	}
	// The index and filename are authoritative after an alias rename.
	snap.Alias = alias
	return &snap, nil
}

// BackupLive writes an encrypted safety backup of live credentials before modifying active state.
func (s *Store) BackupLive(reason string, live *keyring.LiveCredential) (string, error) {
	if live == nil || len(live.PrimaryPayload()) == 0 {
		return "", nil
	}
	var backupPath string
	err := s.withLock(true, func() error {
		if err := s.ensureDirs(); err != nil {
			return err
		}
		key, err := s.loadOrCreateKeyLocked()
		if err != nil {
			return err
		}

		safeReason := sanitizeReason(reason)
		stamp := time.Now().UTC().Format("20060102T150405.000000000Z")
		backupPath = filepath.Join(s.BaseDir, backupsDir, fmt.Sprintf("%s-%s.enc", stamp, safeReason))

		meta := keyring.InspectMetadata(live.PrimaryPayload())
		snap := AccountSnapshot{
			Alias:                "backup-" + safeReason,
			Email:                meta.Email,
			UnifiedSession:       live.UnifiedSession,
			UnifiedSessionMarker: live.UnifiedSessionMarker,
			UnifiedKeyring:       live.UnifiedKeyring,
			UnifiedToken:         live.UnifiedToken,
			KeyringSecret:        live.KeyringSecret,
			FileMirror:           live.FileMirror,
			SavedAt:              time.Now().UTC(),
		}
		if err := s.writeEncrypted(backupPath, key, snap); err != nil {
			return fmt.Errorf("writing encrypted backup: %w", err)
		}
		_ = s.pruneBackupsLocked(s.maxBackups())
		return nil
	})
	if err != nil {
		return "", err
	}
	return backupPath, nil
}

// Backfill updates an existing account's encrypted credential snapshot (for example after
// agy refreshes OAuth tokens) without modifying ActiveAlias, Note, or CreatedAt.
func (s *Store) Backfill(alias, email string, live *keyring.LiveCredential) (*AccountMeta, error) {
	if err := ValidateAlias(alias); err != nil {
		return nil, err
	}
	if live == nil || len(live.PrimaryPayload()) == 0 {
		return nil, errors.New("cannot backfill empty live credential")
	}

	var updated AccountMeta
	err := s.withLock(true, func() error {
		idx, err := s.loadIndex()
		if err != nil {
			return err
		}
		targetIdx := -1
		for i := range idx.Accounts {
			if idx.Accounts[i].Alias == alias {
				targetIdx = i
				break
			}
		}
		if targetIdx < 0 {
			return fmt.Errorf("%w: %q", ErrAccountNotFound, alias)
		}

		if err := s.ensureDirs(); err != nil {
			return err
		}
		key, err := s.loadOrCreateKeyLocked()
		if err != nil {
			return err
		}

		metaInfo := keyring.InspectMetadata(live.PrimaryPayload())
		resolvedEmail := strings.TrimSpace(email)
		if resolvedEmail == "" {
			resolvedEmail = metaInfo.Email
		}
		if resolvedEmail == "" {
			resolvedEmail = idx.Accounts[targetIdx].Email
		}

		now := time.Now().UTC()
		snap := AccountSnapshot{
			Alias:                alias,
			Email:                resolvedEmail,
			UnifiedSession:       live.UnifiedSession,
			UnifiedSessionMarker: live.UnifiedSessionMarker,
			UnifiedKeyring:       live.UnifiedKeyring,
			UnifiedToken:         live.UnifiedToken,
			KeyringSecret:        live.KeyringSecret,
			FileMirror:           live.FileMirror,
			SavedAt:              now,
		}
		if resolvedEmail != "" {
			idx.Accounts[targetIdx].Email = resolvedEmail
		}
		idx.Accounts[targetIdx].Fingerprint = metaInfo.Fingerprint
		idx.Accounts[targetIdx].UpdatedAt = now
		updated = idx.Accounts[targetIdx]

		return s.commitSnapshot(idx, key, snap)
	})
	if err != nil {
		return nil, err
	}
	return &updated, nil
}

// UpdateQuota caches a non-secret quota snapshot on an existing account in index.json.
func (s *Store) UpdateQuota(alias string, quota *QuotaSnapshot) error {
	if err := ValidateAlias(alias); err != nil {
		return err
	}
	if quota == nil {
		return nil
	}
	return s.withLock(true, func() error {
		idx, err := s.loadIndex()
		if err != nil {
			return err
		}
		found := false
		for i := range idx.Accounts {
			if idx.Accounts[i].Alias == alias {
				qCopy := *quota
				if len(quota.Buckets) > 0 {
					qCopy.Buckets = append([]QuotaBucket(nil), quota.Buckets...)
				}
				idx.Accounts[i].Quota = &qCopy
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("%w: %q", ErrAccountNotFound, alias)
		}
		return s.saveIndex(idx)
	})
}

// UpdateMeta updates non-secret metadata (email, note, priority, disabled) on an existing account.
func (s *Store) UpdateMeta(alias string, patch MetaPatch) (*AccountMeta, error) {
	if err := ValidateAlias(alias); err != nil {
		return nil, err
	}
	var updated AccountMeta
	err := s.withLock(true, func() error {
		idx, err := s.loadIndex()
		if err != nil {
			return err
		}
		targetIdx := -1
		for i := range idx.Accounts {
			if idx.Accounts[i].Alias == alias {
				targetIdx = i
				break
			}
		}
		if targetIdx < 0 {
			return fmt.Errorf("%w: %q", ErrAccountNotFound, alias)
		}

		if patch.Email != nil {
			idx.Accounts[targetIdx].Email = strings.TrimSpace(*patch.Email)
		}
		if patch.Note != nil {
			idx.Accounts[targetIdx].Note = strings.TrimSpace(*patch.Note)
		}
		if patch.Priority != nil {
			idx.Accounts[targetIdx].Priority = *patch.Priority
		}
		if patch.Disabled != nil {
			idx.Accounts[targetIdx].Disabled = *patch.Disabled
		}
		idx.Accounts[targetIdx].UpdatedAt = time.Now().UTC()

		updated = idx.Accounts[targetIdx]
		sortAccounts(idx.Accounts)
		return s.saveIndex(idx)
	})
	if err != nil {
		return nil, err
	}
	return &updated, nil
}

// SetDisabled toggles whether an account is excluded from smart rotation.
func (s *Store) SetDisabled(alias string, disabled bool) (*AccountMeta, error) {
	return s.UpdateMeta(alias, MetaPatch{Disabled: &disabled})
}

// ListBackups returns encrypted backup files sorted newest first.
func (s *Store) ListBackups() ([]BackupInfo, error) {
	var backups []BackupInfo
	err := s.withLock(false, func() error {
		var err error
		backups, err = s.listBackupsLocked()
		return err
	})
	if err != nil {
		return nil, err
	}
	return backups, nil
}

func (s *Store) listBackupsLocked() ([]BackupInfo, error) {
	dir := filepath.Join(s.BaseDir, backupsDir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []BackupInfo{}, nil
		}
		return nil, fmt.Errorf("reading backups directory: %w", err)
	}

	backups := make([]BackupInfo, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".enc") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		backups = append(backups, BackupInfo{
			Name:    entry.Name(),
			Path:    filepath.Join(dir, entry.Name()),
			Size:    info.Size(),
			ModTime: info.ModTime().UTC(),
		})
	}

	slices.SortFunc(backups, func(a, b BackupInfo) int {
		if !a.ModTime.Equal(b.ModTime) {
			if a.ModTime.After(b.ModTime) {
				return -1
			}
			return 1
		}
		return strings.Compare(b.Name, a.Name)
	})
	return backups, nil
}

// GetBackupSnapshot decrypts a backup selected by filename, "latest", or full path within backups/.
func (s *Store) GetBackupSnapshot(target string) (*AccountSnapshot, BackupInfo, error) {
	target = strings.TrimSpace(target)
	var snap *AccountSnapshot
	var info BackupInfo
	err := s.withLock(false, func() error {
		backups, err := s.listBackupsLocked()
		if err != nil {
			return err
		}
		if target == "" || target == "latest" {
			if len(backups) == 0 {
				return errors.New("no backups found")
			}
			snap, info, err = s.readBackupFileLocked(backups[0])
			return err
		}
		for _, b := range backups {
			if b.Name == target || b.Path == target {
				snap, info, err = s.readBackupFileLocked(b)
				return err
			}
		}
		return fmt.Errorf("backup %q not found", target)
	})
	if err != nil {
		return nil, info, err
	}
	return snap, info, nil
}

func (s *Store) readBackupFileLocked(info BackupInfo) (*AccountSnapshot, BackupInfo, error) {
	ciphertext, err := os.ReadFile(info.Path)
	if err != nil {
		return nil, info, fmt.Errorf("reading backup %q: %w", info.Name, err)
	}
	key, err := s.loadOrCreateKeyLocked()
	if err != nil {
		return nil, info, err
	}
	plaintext, err := crypto.Decrypt(key, ciphertext)
	if err != nil {
		return nil, info, fmt.Errorf("decrypting backup %q: %w", info.Name, err)
	}
	var snap AccountSnapshot
	if err := json.Unmarshal(plaintext, &snap); err != nil {
		return nil, info, fmt.Errorf("parsing backup %q: %w", info.Name, err)
	}
	return &snap, info, nil
}

func (s *Store) maxBackups() int {
	if raw := strings.TrimSpace(os.Getenv("AGY_ACCOUNT_MAX_BACKUPS")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			return n
		}
	}
	return DefaultMaxBackups
}

func (s *Store) pruneBackupsLocked(keep int) error {
	if keep <= 0 {
		return nil
	}
	backups, err := s.listBackupsLocked()
	if err != nil || len(backups) <= keep {
		return err
	}
	for _, old := range backups[keep:] {
		_ = os.Remove(old.Path)
	}
	return nil
}

// Export encrypts the selected (or all) accounts into a portable passphrase-protected bundle.
func (s *Store) Export(aliases []string, passphrase string) ([]byte, *ExportSummary, error) {
	var sealed []byte
	var summary *ExportSummary
	err := s.withLock(false, func() error {
		idx, err := s.loadIndex()
		if err != nil {
			return err
		}

		filter := map[string]bool{}
		for _, a := range aliases {
			a = strings.TrimSpace(a)
			if a != "" {
				filter[a] = true
			}
		}

		metaByAlias := make(map[string]AccountMeta, len(idx.Accounts))
		for _, acc := range idx.Accounts {
			metaByAlias[acc.Alias] = acc
		}
		if len(filter) > 0 {
			for alias := range filter {
				if _, ok := metaByAlias[alias]; !ok {
					return fmt.Errorf("%w: %q", ErrAccountNotFound, alias)
				}
			}
		}

		bundle := ExportBundle{
			Version:    1,
			ExportedAt: time.Now().UTC(),
			Accounts:   make([]ExportedAccount, 0, len(idx.Accounts)),
		}
		exportedAliases := make([]string, 0, len(idx.Accounts))

		sortAccounts(idx.Accounts)
		for _, acc := range idx.Accounts {
			if len(filter) > 0 && !filter[acc.Alias] {
				continue
			}
			snap, err := s.getSnapshotLocked(acc.Alias)
			if err != nil {
				return err
			}
			bundle.Accounts = append(bundle.Accounts, ExportedAccount{
				Meta:     acc,
				Snapshot: *snap,
			})
			exportedAliases = append(exportedAliases, acc.Alias)
		}
		if len(bundle.Accounts) == 0 {
			return errors.New("no accounts available to export")
		}

		plaintext, err := json.Marshal(bundle)
		if err != nil {
			return fmt.Errorf("marshaling export bundle: %w", err)
		}
		sealed, err = crypto.EncryptWithPassphrase(passphrase, plaintext)
		if err != nil {
			return err
		}

		summary = &ExportSummary{
			Count:   len(exportedAliases),
			Aliases: exportedAliases,
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return sealed, summary, nil
}

// Import decrypts a portable export bundle and re-encrypts accounts with the local store key.
func (s *Store) Import(data []byte, passphrase string, overwrite bool) (*ImportSummary, error) {
	plaintext, err := crypto.DecryptWithPassphrase(passphrase, data)
	if err != nil {
		return nil, err
	}

	var bundle ExportBundle
	if err := json.Unmarshal(plaintext, &bundle); err != nil {
		return nil, fmt.Errorf("parsing export bundle: %w", err)
	}
	if bundle.Version != 1 {
		return nil, fmt.Errorf("unsupported export bundle version: %d", bundle.Version)
	}

	var summary *ImportSummary
	err = s.withLock(true, func() error {
		if err := s.ensureDirs(); err != nil {
			return err
		}
		key, err := s.loadOrCreateKeyLocked()
		if err != nil {
			return err
		}
		idx, err := s.loadIndex()
		if err != nil {
			return err
		}

		existingPos := make(map[string]int, len(idx.Accounts))
		for i, acc := range idx.Accounts {
			existingPos[acc.Alias] = i
		}

		summary = &ImportSummary{
			Imported: []string{},
			Updated:  []string{},
			Skipped:  []string{},
		}

		for _, item := range bundle.Accounts {
			alias := strings.TrimSpace(item.Meta.Alias)
			if alias == "" {
				alias = strings.TrimSpace(item.Snapshot.Alias)
			}
			if err := ValidateAlias(alias); err != nil {
				return fmt.Errorf("invalid alias in bundle: %w", err)
			}

			pos, exists := existingPos[alias]
			if exists && !overwrite {
				summary.Skipped = append(summary.Skipped, alias)
				continue
			}

			snap := item.Snapshot
			snap.Alias = alias
			if err := s.writeEncrypted(s.accountPath(alias), key, snap); err != nil {
				return fmt.Errorf("importing snapshot %q: %w", alias, err)
			}

			meta := item.Meta
			meta.Alias = alias
			if meta.CreatedAt.IsZero() {
				meta.CreatedAt = time.Now().UTC()
			}
			meta.UpdatedAt = time.Now().UTC()

			if exists {
				idx.Accounts[pos] = meta
				summary.Updated = append(summary.Updated, alias)
			} else {
				existingPos[alias] = len(idx.Accounts)
				idx.Accounts = append(idx.Accounts, meta)
				summary.Imported = append(summary.Imported, alias)
			}
		}

		sortAccounts(idx.Accounts)
		return s.saveIndex(idx)
	})
	if err != nil {
		return nil, err
	}
	return summary, nil
}

// SetActive marks alias as the active profile and updates LastUsedAt.
func (s *Store) SetActive(alias string) error {
	return s.withLock(true, func() error {
		idx, err := s.loadIndex()
		if err != nil {
			return err
		}
		found := false
		now := time.Now().UTC()
		for i := range idx.Accounts {
			if idx.Accounts[i].Alias == alias {
				idx.Accounts[i].LastUsedAt = now
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("%w: %q", ErrAccountNotFound, alias)
		}
		idx.ActiveAlias = alias
		return s.saveIndex(idx)
	})
}

// Remove deletes an account's encrypted snapshot and metadata entry.
func (s *Store) Remove(alias string) error {
	if err := ValidateAlias(alias); err != nil {
		return err
	}

	return s.withLock(true, func() error {
		idx, err := s.loadIndex()
		if err != nil {
			return err
		}

		remaining := make([]AccountMeta, 0, len(idx.Accounts))
		found := false
		for _, acc := range idx.Accounts {
			if acc.Alias == alias {
				found = true
				continue
			}
			remaining = append(remaining, acc)
		}
		if !found {
			return fmt.Errorf("%w: %q", ErrAccountNotFound, alias)
		}

		if err := os.Remove(s.accountPath(alias)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("removing snapshot file: %w", err)
		}

		idx.Accounts = remaining
		if idx.ActiveAlias == alias {
			idx.ActiveAlias = ""
		}
		if idx.PreviousAlias == alias {
			idx.PreviousAlias = ""
		}
		return s.saveIndex(idx)
	})
}

// Rename changes an account's alias in both the encrypted snapshot file and metadata index.
func (s *Store) Rename(oldAlias, newAlias string) error {
	if err := ValidateAlias(oldAlias); err != nil {
		return err
	}
	if err := ValidateAlias(newAlias); err != nil {
		return err
	}
	if oldAlias == newAlias {
		return nil
	}

	return s.withLock(true, func() error {
		idx, err := s.loadIndex()
		if err != nil {
			return err
		}

		targetIdx := -1
		for i, acc := range idx.Accounts {
			if acc.Alias == newAlias {
				return fmt.Errorf("%w: %q", ErrAccountExists, newAlias)
			}
			if acc.Alias == oldAlias {
				targetIdx = i
			}
		}
		if targetIdx < 0 {
			return fmt.Errorf("%w: %q", ErrAccountNotFound, oldAlias)
		}

		if err := os.Rename(s.accountPath(oldAlias), s.accountPath(newAlias)); err != nil {
			return fmt.Errorf("renaming snapshot file: %w", err)
		}

		idx.Accounts[targetIdx].Alias = newAlias
		idx.Accounts[targetIdx].UpdatedAt = time.Now().UTC()
		if idx.ActiveAlias == oldAlias {
			idx.ActiveAlias = newAlias
		}
		if idx.PreviousAlias == oldAlias {
			idx.PreviousAlias = newAlias
		}
		sortAccounts(idx.Accounts)
		if err := s.saveIndex(idx); err != nil {
			return errors.Join(err, os.Rename(s.accountPath(newAlias), s.accountPath(oldAlias)))
		}
		return nil
	})
}

// FindByFingerprint returns the alias matching a credential fingerprint, or empty string if none.
func (s *Store) FindByFingerprint(fingerprint string) (string, error) {
	if fingerprint == "" {
		return "", nil
	}
	var match string
	err := s.withLock(false, func() error {
		idx, err := s.loadIndex()
		if err != nil {
			return err
		}
		for _, acc := range idx.Accounts {
			if acc.Fingerprint == fingerprint {
				match = acc.Alias
				return nil
			}
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return match, nil
}

// FindByEmail returns all saved aliases matching email (case-insensitive).
func (s *Store) FindByEmail(email string) ([]string, error) {
	email = strings.TrimSpace(email)
	if email == "" {
		return nil, nil
	}
	var matches []string
	err := s.withLock(false, func() error {
		idx, err := s.loadIndex()
		if err != nil {
			return err
		}
		for _, acc := range idx.Accounts {
			if strings.EqualFold(strings.TrimSpace(acc.Email), email) {
				matches = append(matches, acc.Alias)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return matches, nil
}

// KeyStorageStatus inspects where the store's AES master key resides without creating or migrating anything.
func (s *Store) KeyStorageStatus(ctx context.Context) (*KeyStorageStatus, error) {
	var status *KeyStorageStatus
	err := s.withLock(false, func() error {
		if s.KeyProvider != nil {
			var err error
			status, err = s.KeyProvider.Status(ctx)
			return err
		}
		keyPath := s.keyPath()
		st := &KeyStorageStatus{
			Mode:         "uninitialized",
			KeyPath:      keyPath,
			HasEncrypted: hasEncryptedData(s.BaseDir),
		}
		if info, statErr := os.Stat(keyPath); statErr == nil {
			st.KeyFileExists = true
			st.KeyFileMode = info.Mode().Perm()
			st.Mode = "file"
		} else if !errors.Is(statErr, os.ErrNotExist) {
			return fmt.Errorf("cannot stat encryption key %s: %w", keyPath, statErr)
		}
		status = st
		return nil
	})
	return status, err
}

func (s *Store) withLock(createDir bool, fn func() error) error {
	if s.lockCtx == nil {
		s.mu.Lock()
		defer s.mu.Unlock()
	} else if err := s.lockCtx.Err(); err != nil {
		return err
	}

	if createDir {
		if err := os.MkdirAll(s.BaseDir, 0o700); err != nil {
			return fmt.Errorf("creating store dir %q: %w", s.BaseDir, err)
		}
	} else {
		if _, err := os.Stat(s.BaseDir); errors.Is(err, os.ErrNotExist) {
			return fn()
		}
	}
	lockPath := filepath.Join(s.BaseDir, lockFileName)
	if s.lockCtx == nil {
		return lockFileAndRun(lockPath, fn)
	}
	unlock, err := acquireLiveLock(s.lockCtx, lockPath)
	if err != nil {
		return err
	}
	defer unlock()
	if err := s.lockCtx.Err(); err != nil {
		return err
	}
	return fn()
}

func (s *Store) loadOrCreateKeyLocked() ([]byte, error) {
	if s.KeyProvider != nil {
		parent := s.lockCtx
		if parent == nil {
			parent = context.Background()
		}
		ctx, cancel := context.WithTimeout(parent, keyOpTimeout)
		defer cancel()
		return s.KeyProvider.LoadOrCreateKey(ctx)
	}
	return loadOrCreateFileKeySafe(s.BaseDir, s.keyPath())
}

func (s *Store) ensureDirs() error {
	for _, dir := range []string{
		s.BaseDir,
		filepath.Join(s.BaseDir, accountsDir),
		filepath.Join(s.BaseDir, backupsDir),
	} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("creating directory %q: %w", dir, err)
		}
	}
	return nil
}

func (s *Store) keyPath() string {
	return filepath.Join(s.BaseDir, keyFileName)
}

func (s *Store) indexPath() string {
	return filepath.Join(s.BaseDir, indexFileName)
}

func (s *Store) accountPath(alias string) string {
	return filepath.Join(s.BaseDir, accountsDir, alias+".enc")
}

func (s *Store) loadIndex() (*indexFile, error) {
	data, err := os.ReadFile(s.indexPath())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return &indexFile{Accounts: []AccountMeta{}}, nil
		}
		return nil, fmt.Errorf("reading index: %w", err)
	}

	var idx indexFile
	if err := json.Unmarshal(data, &idx); err != nil {
		return nil, fmt.Errorf("parsing index: %w", err)
	}
	if idx.Accounts == nil {
		idx.Accounts = []AccountMeta{}
	}
	return &idx, nil
}

func (s *Store) saveIndex(idx *indexFile) error {
	if err := s.ensureDirs(); err != nil {
		return err
	}
	if idx.Accounts == nil {
		idx.Accounts = []AccountMeta{}
	}
	data, err := json.MarshalIndent(idx, "", "  ")
	if err != nil {
		return fmt.Errorf("marshaling index: %w", err)
	}
	data = append(data, '\n')
	return writeFileAtomic(s.indexPath(), data, 0o600)
}

func (s *Store) writeEncrypted(path string, key []byte, snap AccountSnapshot) error {
	plaintext, err := json.Marshal(snap)
	if err != nil {
		return err
	}
	ciphertext, err := crypto.Encrypt(key, plaintext)
	if err != nil {
		return err
	}
	return writeFileAtomic(path, ciphertext, 0o600)
}

func sortAccounts(accounts []AccountMeta) {
	slices.SortFunc(accounts, func(a, b AccountMeta) int {
		if a.Disabled != b.Disabled {
			if !a.Disabled {
				return -1
			}
			return 1
		}
		if a.Priority != b.Priority {
			if a.Priority > b.Priority {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Alias, b.Alias)
	})
}

func sanitizeReason(reason string) string {
	var b strings.Builder
	for _, r := range reason {
		isLower := r >= 'a' && r <= 'z'
		isUpper := r >= 'A' && r <= 'Z'
		isDigit := r >= '0' && r <= '9'
		if isLower || isUpper || isDigit || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "live"
	}
	return out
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
