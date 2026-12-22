package keyring

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

type memoryBackend struct {
	available bool
	items     map[string][]byte
}

func (m *memoryBackend) Name() string    { return "memory-test" }
func (m *memoryBackend) Available() bool { return m.available }
func (m *memoryBackend) key(service, account string) string {
	return service + "/" + account
}
func (m *memoryBackend) Get(_ context.Context, service, account string) ([]byte, error) {
	v, ok := m.items[m.key(service, account)]
	if !ok {
		return nil, ErrNotFound
	}
	return append([]byte(nil), v...), nil
}
func (m *memoryBackend) Set(_ context.Context, service, account string, secret []byte) error {
	m.items[m.key(service, account)] = append([]byte(nil), secret...)
	return nil
}
func (m *memoryBackend) Delete(_ context.Context, service, account string) error {
	delete(m.items, m.key(service, account))
	return nil
}

func TestManagerReadWriteAndFallback(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	tokenFile := filepath.Join(t.TempDir(), "antigravity-oauth-token")
	backend := &memoryBackend{
		available: true,
		items:     map[string][]byte{},
	}

	mgr := &Manager{
		Backend:   backend,
		Service:   DefaultService,
		Account:   DefaultAccount,
		TokenFile: tokenFile,
	}

	if _, _, err := mgr.ReadLive(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("empty ReadLive err = %v, want ErrNotFound", err)
	}

	payload := []byte(`{"access_token":"tok-123","email":"user@example.com"}`)
	report, err := mgr.WriteLive(ctx, &LiveCredential{
		FileMirror: payload,
	})
	if err != nil {
		t.Fatalf("WriteLive: %v", err)
	}
	if !report.KeyringUpdated || !report.FileUpdated {
		t.Fatalf("expected both keyring and file updated, got %+v", report)
	}

	live, warnings, err := mgr.ReadLive(ctx)
	if err != nil {
		t.Fatalf("ReadLive: %v", err)
	}
	if len(warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", warnings)
	}
	if !bytes.Equal(live.KeyringSecret, payload) || !bytes.Equal(live.FileMirror, payload) {
		t.Fatal("ReadLive returned mismatched payloads")
	}

	if _, err := mgr.ClearLive(ctx); err != nil {
		t.Fatalf("ClearLive: %v", err)
	}
	if _, _, err := mgr.ReadLive(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ReadLive after ClearLive err = %v, want ErrNotFound", err)
	}
}

func TestInspectMetadata(t *testing.T) {
	t.Parallel()

	jwtPayload := base64.RawURLEncoding.EncodeToString([]byte(`{"email":"jwt-user@example.com"}`))
	raw := []byte(`{"id_token":"hdr.` + jwtPayload + `.sig"}`)

	meta := InspectMetadata(raw)
	if meta.Email != "jwt-user@example.com" {
		t.Fatalf("email = %q, want jwt-user@example.com", meta.Email)
	}
	if len(meta.Fingerprint) != 12 {
		t.Fatalf("fingerprint len = %d, want 12", len(meta.Fingerprint))
	}
}

func TestManagerUnifiedSessionAndNoShadowing(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	tmp := t.TempDir()
	unifiedFile := filepath.Join(tmp, "antigravity-unified-session")
	legacyFile := filepath.Join(tmp, "antigravity-oauth-token")

	mgr := &Manager{
		Backend:            &memoryBackend{available: false, items: map[string][]byte{}},
		Service:            DefaultService,
		Account:            DefaultAccount,
		TokenFile:          legacyFile,
		UnifiedSessionFile: unifiedFile,
	}

	unifiedPayload := []byte("unified-binary-or-json-session-one")
	report, err := mgr.WriteLive(ctx, &LiveCredential{
		UnifiedSession: unifiedPayload,
	})
	if err != nil {
		t.Fatalf("WriteLive unified: %v", err)
	}
	if !report.UnifiedUpdated || report.FileUpdated {
		t.Fatalf("expected only unified updated, got %+v", report)
	}

	live, _, err := mgr.ReadLive(ctx)
	if err != nil {
		t.Fatalf("ReadLive unified: %v", err)
	}
	if !live.UnifiedFound || !bytes.Equal(live.PrimaryPayload(), unifiedPayload) {
		t.Fatalf("unexpected unified live payload: %+v", live)
	}

	// Switching to a legacy-only snapshot must remove the stale unified session file
	// so it cannot shadow the restored legacy token.
	legacyPayload := []byte(`{"token":"legacy-ten"}`)
	if _, err := mgr.WriteLive(ctx, &LiveCredential{FileMirror: legacyPayload}); err != nil {
		t.Fatalf("WriteLive legacy: %v", err)
	}
	if _, err := os.Stat(unifiedFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected stale unified session file to be removed, stat err = %v", err)
	}

	// Switching back to unified-only must remove the stale legacy token mirror.
	if _, err := mgr.WriteLive(ctx, &LiveCredential{UnifiedSession: unifiedPayload}); err != nil {
		t.Fatalf("WriteLive unified again: %v", err)
	}
	if _, err := os.Stat(legacyFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected stale legacy token file to be removed, stat err = %v", err)
	}
}

func TestManagerUnifiedTokenFileAndMarker(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	tmp := t.TempDir()
	unifiedSessionFile := filepath.Join(tmp, "antigravity-unified-session")
	unifiedTokenFile := filepath.Join(tmp, "antigravity-oauth-token-unified")
	legacyFile := filepath.Join(tmp, "antigravity-oauth-token")
	backend := &memoryBackend{
		available: true,
		items:     map[string][]byte{},
	}

	mgr := &Manager{
		Backend:            backend,
		Service:            DefaultService,
		Account:            DefaultAccount,
		UnifiedAccount:     DefaultUnifiedAccount,
		TokenFile:          legacyFile,
		UnifiedTokenFile:   unifiedTokenFile,
		UnifiedSessionFile: unifiedSessionFile,
	}

	// Simulate modern agy fallback: 0-byte antigravity-unified-session marker +
	// non-empty antigravity-oauth-token-unified file.
	if err := os.WriteFile(unifiedSessionFile, nil, 0o600); err != nil {
		t.Fatalf("write empty marker: %v", err)
	}
	unifiedPayload := []byte(`{"access_token":"unified-tok-1","email":"one@example.com"}`)
	if err := os.WriteFile(unifiedTokenFile, unifiedPayload, 0o600); err != nil {
		t.Fatalf("write unified token file: %v", err)
	}

	live, warnings, err := mgr.ReadLive(ctx)
	if err != nil {
		t.Fatalf("ReadLive unified token: %v", err)
	}
	if len(warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", warnings)
	}
	if !live.UnifiedSessionMarker || live.UnifiedFound || !live.UnifiedTokenFound {
		t.Fatalf("unexpected live flags: %+v", live)
	}
	if !bytes.Equal(live.PrimaryPayload(), unifiedPayload) {
		t.Fatalf("PrimaryPayload mismatch: got %q", live.PrimaryPayload())
	}

	// Switching to a legacy-only account must remove both the unified token file,
	// the empty unified session marker, and the unified keyring entry.
	legacyPayload := []byte(`{"access_token":"legacy-tok-2","email":"ten@example.com"}`)
	report, err := mgr.WriteLive(ctx, &LiveCredential{FileMirror: legacyPayload})
	if err != nil {
		t.Fatalf("WriteLive legacy: %v", err)
	}
	if !report.FileUpdated || !report.KeyringUpdated || report.UnifiedTokenUpdated {
		t.Fatalf("unexpected legacy sync report: %+v", report)
	}
	if _, err := os.Stat(unifiedTokenFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected stale unified token file removed, stat err = %v", err)
	}
	if _, err := os.Stat(unifiedSessionFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected stale unified session marker removed, stat err = %v", err)
	}

	// Switching back to the unified-token snapshot must restore the unified token file,
	// unified keyring entry, and 0-byte unified session marker while clearing legacy files/keyring.
	report, err = mgr.WriteLive(ctx, live)
	if err != nil {
		t.Fatalf("WriteLive unified token: %v", err)
	}
	if !report.UnifiedTokenUpdated || !report.UnifiedKeyringUpdated || report.FileUpdated {
		t.Fatalf("unexpected unified sync report: %+v", report)
	}
	if info, err := os.Stat(unifiedSessionFile); err != nil || info.Size() != 0 {
		t.Fatalf("expected 0-byte unified session marker restored, err=%v info=%v", err, info)
	}
	if _, err := os.Stat(legacyFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected stale legacy file removed, stat err = %v", err)
	}
	if _, err := backend.Get(ctx, DefaultService, DefaultAccount); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected stale legacy keyring deleted, err = %v", err)
	}
	gotUnifiedKR, err := backend.Get(ctx, DefaultService, DefaultUnifiedAccount)
	if err != nil || !bytes.Equal(gotUnifiedKR, unifiedPayload) {
		t.Fatalf("expected unified keyring written, got=%q err=%v", gotUnifiedKR, err)
	}

	// ClearLive must remove unified token, marker, and unified keyring entry.
	if _, err := mgr.ClearLive(ctx); err != nil {
		t.Fatalf("ClearLive: %v", err)
	}
	if _, _, err := mgr.ReadLive(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ReadLive after ClearLive = %v, want ErrNotFound", err)
	}
}

type probeBackend struct {
	memoryBackend
	probeErr error
}

func (p *probeBackend) Probe(_ context.Context) error {
	return p.probeErr
}

func TestIsKeyringLockedAndProbeBackend(t *testing.T) {
	t.Parallel()

	if !IsKeyringLocked(ErrKeyringLocked) {
		t.Fatal("expected ErrKeyringLocked to match")
	}
	if !IsKeyringLocked(errors.New("secret keyring is locked")) {
		t.Fatal("expected 'secret keyring is locked' to match")
	}
	if !IsKeyringLocked(errors.New("security: User interaction is not allowed.")) {
		t.Fatal("expected macOS interaction error to match")
	}
	if !IsKeyringLocked(context.DeadlineExceeded) {
		t.Fatal("expected context.DeadlineExceeded to match")
	}
	if IsKeyringLocked(ErrNotFound) {
		t.Fatal("ErrNotFound must not be treated as locked")
	}

	mgr := &Manager{
		Backend: &probeBackend{
			memoryBackend: memoryBackend{available: true, items: map[string][]byte{}},
			probeErr:      ErrKeyringLocked,
		},
	}
	if err := mgr.ProbeBackend(context.Background()); !errors.Is(err, ErrKeyringLocked) {
		t.Fatalf("ProbeBackend = %v, want ErrKeyringLocked", err)
	}
}
