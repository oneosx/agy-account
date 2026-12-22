package store

import (
	"bytes"
	"errors"
	"os"
	"testing"

	"agy-account/internal/keyring"
)

func TestStoreLifecycle(t *testing.T) {
	t.Parallel()

	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	if err := ValidateAlias("../escape"); err == nil {
		t.Fatal("expected path traversal alias to be rejected")
	}

	livePersonal := &keyring.LiveCredential{
		KeyringSecret: []byte(`{"email":"me@personal.test","token":"p1"}`),
		FileMirror:    []byte(`{"email":"me@personal.test","token":"p1"}`),
		KeyringFound:  true,
		FileFound:     true,
	}
	meta, err := st.Save("personal", "", "home account", livePersonal)
	if err != nil {
		t.Fatalf("Save personal: %v", err)
	}
	if meta.Email != "me@personal.test" {
		t.Fatalf("auto-detected email = %q, want me@personal.test", meta.Email)
	}

	snap, err := st.GetSnapshot("personal")
	if err != nil {
		t.Fatalf("GetSnapshot: %v", err)
	}
	if !bytes.Equal(snap.KeyringSecret, livePersonal.KeyringSecret) {
		t.Fatal("snapshot secret mismatch")
	}

	backupPath, err := st.BackupLive("before-switch", livePersonal)
	if err != nil {
		t.Fatalf("BackupLive: %v", err)
	}
	if _, err := os.Stat(backupPath); err != nil {
		t.Fatalf("backup file missing: %v", err)
	}

	if err := st.Rename("personal", "home"); err != nil {
		t.Fatalf("Rename: %v", err)
	}
	accounts, active, err := st.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if active != "home" || len(accounts) != 1 || accounts[0].Alias != "home" {
		t.Fatalf("unexpected list state after rename: active=%q accounts=%+v", active, accounts)
	}

	matched, err := st.FindByFingerprint(meta.Fingerprint)
	if err != nil {
		t.Fatalf("FindByFingerprint: %v", err)
	}
	if matched != "home" {
		t.Fatalf("FindByFingerprint = %q, want home", matched)
	}

	if err := st.Remove("home"); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if _, err := st.GetSnapshot("home"); !errors.Is(err, ErrAccountNotFound) {
		t.Fatalf("GetSnapshot after remove err = %v, want ErrAccountNotFound", err)
	}
}

func TestStoreUnifiedTokenSnapshot(t *testing.T) {
	t.Parallel()

	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	liveUnified := &keyring.LiveCredential{
		UnifiedSessionMarker: true,
		UnifiedToken:         []byte(`{"email":"unified@example.com","token":"u1"}`),
		UnifiedTokenFound:    true,
	}
	meta, err := st.Save("unified", "", "", liveUnified)
	if err != nil {
		t.Fatalf("Save unified: %v", err)
	}
	if meta.Email != "unified@example.com" {
		t.Fatalf("email = %q, want unified@example.com", meta.Email)
	}

	snap, err := st.GetSnapshot("unified")
	if err != nil {
		t.Fatalf("GetSnapshot unified: %v", err)
	}
	if !snap.UnifiedSessionMarker || !bytes.Equal(snap.UnifiedToken, liveUnified.UnifiedToken) {
		t.Fatalf("unexpected unified snapshot: %+v", snap)
	}
}

func TestStoreBackfillQuotaRotationAndExportImport(t *testing.T) {
	t.Setenv("AGY_ACCOUNT_MAX_BACKUPS", "2")

	srcStore, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open srcStore: %v", err)
	}

	orig := &keyring.LiveCredential{
		UnifiedSessionMarker: true,
		UnifiedToken:         []byte(`{"email":"a@example.com","token":"old-token"}`),
		UnifiedTokenFound:    true,
	}
	metaA, err := srcStore.Save("acct-a", "", "primary note", orig)
	if err != nil {
		t.Fatalf("Save acct-a: %v", err)
	}
	if err := srcStore.UpdateQuota("acct-a", &QuotaSnapshot{Summary: "G:80%/90%"}); err != nil {
		t.Fatalf("UpdateQuota: %v", err)
	}

	// Save a second account so active_alias becomes acct-b.
	if _, err := srcStore.Save("acct-b", "b@example.com", "backup", &keyring.LiveCredential{
		UnifiedToken:      []byte(`{"email":"b@example.com","token":"b-token"}`),
		UnifiedTokenFound: true,
	}); err != nil {
		t.Fatalf("Save acct-b: %v", err)
	}

	// Backfill acct-a with refreshed token: must preserve Note, Quota, and ActiveAlias="acct-b".
	refreshed := &keyring.LiveCredential{
		UnifiedSessionMarker: true,
		UnifiedToken:         []byte(`{"email":"a@example.com","token":"refreshed-token"}`),
		UnifiedTokenFound:    true,
	}
	updatedA, err := srcStore.Backfill("acct-a", "", refreshed)
	if err != nil {
		t.Fatalf("Backfill acct-a: %v", err)
	}
	if updatedA.Fingerprint == metaA.Fingerprint {
		t.Fatal("expected fingerprint to change after token backfill")
	}
	if updatedA.Note != "primary note" || updatedA.Quota == nil || updatedA.Quota.Summary != "G:80%/90%" {
		t.Fatalf("Backfill unexpectedly dropped metadata: %+v", updatedA)
	}
	_, active, err := srcStore.List()
	if err != nil || active != "acct-b" {
		t.Fatalf("ActiveAlias after Backfill = %q (err=%v), want acct-b", active, err)
	}

	// Backup rotation: creating 3 backups with max=2 must prune oldest.
	for _, reason := range []string{"r1", "r2", "r3"} {
		if _, err := srcStore.BackupLive(reason, refreshed); err != nil {
			t.Fatalf("BackupLive %s: %v", reason, err)
		}
	}
	backups, err := srcStore.ListBackups()
	if err != nil {
		t.Fatalf("ListBackups: %v", err)
	}
	if len(backups) != 2 {
		t.Fatalf("backup count after rotation = %d, want 2", len(backups))
	}
	restoredSnap, _, err := srcStore.GetBackupSnapshot("latest")
	if err != nil || !bytes.Equal(restoredSnap.UnifiedToken, refreshed.UnifiedToken) {
		t.Fatalf("GetBackupSnapshot(latest) failed: err=%v snap=%+v", err, restoredSnap)
	}

	// Export & Import into a fresh store with its own local key.
	bundle, expSum, err := srcStore.Export(nil, "s3cr3t-pass")
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	if expSum.Count != 2 {
		t.Fatalf("export count = %d, want 2", expSum.Count)
	}

	dstStore, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open dstStore: %v", err)
	}
	imp1, err := dstStore.Import(bundle, "s3cr3t-pass", false)
	if err != nil {
		t.Fatalf("Import 1: %v", err)
	}
	if len(imp1.Imported) != 2 || len(imp1.Skipped) != 0 {
		t.Fatalf("unexpected import 1 summary: %+v", imp1)
	}

	// Re-import without overwrite skips existing; with overwrite updates them.
	imp2, err := dstStore.Import(bundle, "s3cr3t-pass", false)
	if err != nil {
		t.Fatalf("Import 2: %v", err)
	}
	if len(imp2.Skipped) != 2 {
		t.Fatalf("expected 2 skipped without overwrite, got %+v", imp2)
	}
	imp3, err := dstStore.Import(bundle, "s3cr3t-pass", true)
	if err != nil {
		t.Fatalf("Import 3: %v", err)
	}
	if len(imp3.Updated) != 2 {
		t.Fatalf("expected 2 updated with overwrite, got %+v", imp3)
	}

	dstSnapA, err := dstStore.GetSnapshot("acct-a")
	if err != nil || !bytes.Equal(dstSnapA.UnifiedToken, refreshed.UnifiedToken) {
		t.Fatalf("imported snapshot mismatch: err=%v", err)
	}
}

func TestStoreEditPriorityAndDisableSorting(t *testing.T) {
	t.Parallel()

	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	for _, alias := range []string{"alpha", "beta", "gamma"} {
		if _, err := st.Save(alias, "", "", &keyring.LiveCredential{
			FileMirror: []byte(`{"token":"` + alias + `"}`),
			FileFound:  true,
		}); err != nil {
			t.Fatalf("Save %s: %v", alias, err)
		}
	}

	pri := 10
	note := "primary"
	if _, err := st.UpdateMeta("gamma", MetaPatch{Priority: &pri, Note: &note}); err != nil {
		t.Fatalf("UpdateMeta gamma: %v", err)
	}
	if _, err := st.SetDisabled("alpha", true); err != nil {
		t.Fatalf("SetDisabled alpha: %v", err)
	}

	accounts, _, err := st.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	// Expected order: gamma (enabled, pri=10), beta (enabled, pri=0), alpha (disabled).
	if len(accounts) != 3 || accounts[0].Alias != "gamma" || accounts[1].Alias != "beta" || accounts[2].Alias != "alpha" {
		t.Fatalf("unexpected account sort order: %+v", accounts)
	}
	if !accounts[2].Disabled || accounts[0].Priority != 10 || accounts[0].Note != "primary" {
		t.Fatalf("unexpected metadata fields: %+v", accounts)
	}
}
