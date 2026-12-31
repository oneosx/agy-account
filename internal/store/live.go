package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// WithContext bounds index-lock and keyring waits in a longer operation without
// mutating the shared Store. Locks still coordinate through the same files.
func (s *Store) WithContext(ctx context.Context) *Store {
	return &Store{BaseDir: s.BaseDir, KeyProvider: s.KeyProvider, lockCtx: ctx}
}

// LockLive coordinates operations that read and replace agy's shared live credentials.
// This is separate from the index lock because an operation calls several store methods.
func (s *Store) LockLive(ctx context.Context) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(s.BaseDir, 0o700); err != nil {
		return nil, fmt.Errorf("creating store dir: %w", err)
	}
	return acquireLiveLock(ctx, filepath.Join(s.BaseDir, ".live.lock"))
}

// PreviousAlias returns the account replaced by the last switch, if identified.
func (s *Store) PreviousAlias() (string, error) {
	var alias string
	err := s.withLock(false, func() error {
		idx, err := s.loadIndex()
		if err != nil {
			return err
		}
		alias = idx.PreviousAlias
		return nil
	})
	return alias, err
}

// RecordSwitch commits the current and previous account together. A blank alias
// records that the current credentials do not match a known profile.
func (s *Store) RecordSwitch(alias, previous string) error {
	return s.withLock(true, func() error {
		idx, err := s.loadIndex()
		if err != nil {
			return err
		}
		found := alias == ""
		previousFound := false
		for i := range idx.Accounts {
			if idx.Accounts[i].Alias == alias {
				idx.Accounts[i].LastUsedAt = time.Now().UTC()
				found = true
			}
			if idx.Accounts[i].Alias == previous {
				previousFound = true
			}
		}
		if !found {
			return fmt.Errorf("%w: %q", ErrAccountNotFound, alias)
		}
		if !previousFound || previous == alias {
			previous = ""
		}
		idx.ActiveAlias, idx.PreviousAlias = alias, previous
		return s.saveIndex(idx)
	})
}

// ReconcileActive updates a stale index after an externally changed login.
// A history entry tied to a different current account is no longer trustworthy.
func (s *Store) ReconcileActive(alias string) error {
	return s.withLock(true, func() error {
		idx, err := s.loadIndex()
		if err != nil || idx.ActiveAlias == alias {
			return err
		}
		for _, account := range idx.Accounts {
			if account.Alias == alias {
				idx.ActiveAlias, idx.PreviousAlias = alias, ""
				return s.saveIndex(idx)
			}
		}
		return fmt.Errorf("%w: %q", ErrAccountNotFound, alias)
	})
}

// commitSnapshot must be called under the index lock with the prepared metadata.
// Keep the prior ciphertext (not plaintext) so a failed index write cannot
// leave that alias pointing to a different account.
func (s *Store) commitSnapshot(idx *indexFile, key []byte, snap AccountSnapshot) error {
	path := s.accountPath(snap.Alias)
	previous, err := os.ReadFile(path)
	hadPrevious := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("reading previous snapshot %q: %w", snap.Alias, err)
	}
	if err := s.writeEncrypted(path, key, snap); err != nil {
		return fmt.Errorf("writing snapshot %q: %w", snap.Alias, err)
	}
	if err := s.saveIndex(idx); err != nil {
		if hadPrevious {
			return errors.Join(err, writeFileAtomic(path, previous, 0o600))
		}
		return errors.Join(err, os.Remove(path))
	}
	return nil
}
