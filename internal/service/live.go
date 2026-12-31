package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"agy-account/internal/i18n"
	"agy-account/internal/keyring"
	"agy-account/internal/store"
)

func (s *Service) withStoreContext(ctx context.Context) *Service {
	scoped := *s
	scoped.Store = s.Store.WithContext(ctx)
	return &scoped
}
func snapshotCredential(snap *store.AccountSnapshot) *keyring.LiveCredential {
	return &keyring.LiveCredential{
		UnifiedSession: snap.UnifiedSession, UnifiedSessionMarker: snap.UnifiedSessionMarker,
		UnifiedKeyring: snap.UnifiedKeyring, UnifiedToken: snap.UnifiedToken,
		KeyringSecret: snap.KeyringSecret, FileMirror: snap.FileMirror,
	}
}

// Some installations have only one of the mirrors. A missing secondary mirror
// does not prove a mismatch, but an observed conflicting mirror does.
func matchesCredentials(live, expected *keyring.LiveCredential) bool {
	if live == nil || expected == nil || !bytes.Equal(live.PrimaryPayload(), expected.PrimaryPayload()) {
		return false
	}
	pairs := [][2][]byte{
		{live.UnifiedSession, expected.UnifiedSession},
		{live.UnifiedKeyring, expected.UnifiedKeyring},
		{live.UnifiedToken, expected.UnifiedToken},
		{live.KeyringSecret, expected.KeyringSecret},
		{live.FileMirror, expected.FileMirror},
	}
	for _, pair := range pairs {
		if len(pair[0]) > 0 && len(pair[1]) > 0 && !bytes.Equal(pair[0], pair[1]) {
			return false
		}
	}
	return true
}

func (s *Service) readBeforeChange(ctx context.Context) (*keyring.LiveCredential, []string, error) {
	live, warnings, err := s.Keyring.ReadLive(ctx)
	if ctx.Err() != nil {
		return nil, warnings, ctx.Err()
	}
	if errors.Is(err, keyring.ErrNotFound) {
		if len(warnings) == 0 {
			return nil, warnings, nil
		}
		return nil, warnings, fmt.Errorf("%s: %s", i18n.T(
			"cannot verify the previous login; run `agy-account doctor` before changing credentials",
			"无法确认原登录态，请先运行 `agy-account doctor` 再修改凭据",
		), strings.Join(warnings, "; "))
	}
	return live, warnings, err
}

func (s *Service) clearLive(ctx context.Context) error {
	report, err := s.Keyring.ClearLive(ctx)
	if err != nil {
		return err
	}
	if len(report.Warnings) > 0 {
		return errors.New(strings.Join(report.Warnings, "; "))
	}
	return ctx.Err()
}

func (s *Service) restoreLive(previous *keyring.LiveCredential) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if previous == nil {
		return s.clearLive(ctx)
	}
	report, err := s.Keyring.WriteLive(ctx, previous)
	if err != nil {
		return err
	}
	actual, warnings, err := s.Keyring.ReadLive(ctx)
	if err != nil {
		return fmt.Errorf("reading restored credentials: %w", err)
	}
	if warnings := append(report.Warnings, warnings...); len(warnings) > 0 {
		return fmt.Errorf("could not fully verify restored credentials: %s", strings.Join(warnings, "; "))
	}
	if !matchesCredentials(actual, previous) {
		return errors.New("restored credentials do not match the original login")
	}
	return nil
}

func (s *Service) rollbackError(cause error, previous *keyring.LiveCredential, backup string) error {
	if err := s.restoreLive(previous); err != nil {
		return errors.Join(cause, restoreError(err, backup))
	}
	return fmt.Errorf("%w (%s)", cause, i18n.T("previous local login restored", "已恢复原本地登录态"))
}

func restoreError(err error, backup string) error {
	if backup == "" {
		return fmt.Errorf("%s: %w", i18n.T("could not restore previous login", "无法恢复原登录态"), err)
	}
	return fmt.Errorf("%s: %w; %s `agy-account backup restore %s`", i18n.T(
		"could not restore previous login", "无法恢复原登录态",
	), err, i18n.T("try", "请尝试"), filepath.Base(backup))
}

func (s *Service) liveAlias(live *keyring.LiveCredential) string {
	if live == nil {
		return ""
	}
	meta := keyring.InspectMetadata(live.PrimaryPayload())
	alias, _ := s.Store.FindByFingerprint(meta.Fingerprint)
	return alias
}

func switchState(outcome restartServerOutcome, procInfo ActiveProcessInfo) string {
	switch {
	case outcome.Scheduled:
		return "restart_scheduled"
	case outcome.Restarted:
		return "restarted"
	case outcome.Failed:
		return "unconfirmed"
	case outcome.Running || procInfo.Count > 0:
		return "reopen_required"
	default:
		return "credentials_written"
	}
}
