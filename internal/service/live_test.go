//go:build linux || darwin

package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"agy-account/internal/agy"
	"agy-account/internal/keyring"
	"agy-account/internal/store"
)

func liveFixture(t *testing.T) *Service {
	t.Helper()
	tmp := t.TempDir()
	st, err := store.Open(filepath.Join(tmp, "store"))
	if err != nil {
		t.Fatal(err)
	}
	return &Service{
		Store: st, Keyring: &keyring.Manager{TokenFile: filepath.Join(tmp, "token")},
		processDetector: func(context.Context) ActiveProcessInfo { return ActiveProcessInfo{} },
	}
}

func fixtureCredential(alias string) []byte {
	return []byte(fmt.Sprintf(`{"email":%q,"token":%q}`, alias+"@example.invalid", "fixture-"+alias))
}

func saveFixture(t *testing.T, svc *Service, alias string) {
	t.Helper()
	if _, err := svc.Store.Save(alias, "", "", &keyring.LiveCredential{FileMirror: fixtureCredential(alias)}); err != nil {
		t.Fatal(err)
	}
}

func writeFixture(t *testing.T, svc *Service, alias string) {
	t.Helper()
	if err := os.WriteFile(svc.Keyring.TokenFile, fixtureCredential(alias), 0o600); err != nil {
		t.Fatal(err)
	}
}

func requireFixture(t *testing.T, svc *Service, alias string) {
	t.Helper()
	actual, err := os.ReadFile(svc.Keyring.TokenFile)
	if err != nil || string(actual) != string(fixtureCredential(alias)) {
		t.Fatalf("live credentials do not match fixture %q: %v", alias, err)
	}
}

func TestSwitchBackTracksLiveAccountNotIndex(t *testing.T) {
	svc := liveFixture(t)
	ctx := context.Background()
	saveFixture(t, svc, "personal")
	saveFixture(t, svc, "stale-index")
	saveFixture(t, svc, "work")
	if err := svc.Store.SetActive("stale-index"); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, svc, "personal")
	res, err := svc.Switch(ctx, "work", SwitchOptions{})
	if err != nil || res.PreviousAlias != "personal" {
		t.Fatalf("switch result=%+v, err=%v", res, err)
	}
	requireFixture(t, svc, "work")
	if err := svc.Store.Rename("personal", "home"); err != nil {
		t.Fatal(err)
	}
	back, err := svc.Switch(ctx, "", SwitchOptions{Back: true})
	if err != nil || back.Alias != "home" || back.PreviousAlias != "work" {
		t.Fatalf("back result=%+v, err=%v", back, err)
	}
	requireFixture(t, svc, "personal")
	if err := svc.Store.Remove("work"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Switch(ctx, "", SwitchOptions{Back: true}); err == nil {
		t.Fatal("removed previous account remained available for back")
	}
}

func TestRestoreInvalidAliasDoesNotTouchLive(t *testing.T) {
	svc := liveFixture(t)
	writeFixture(t, svc, "work")
	_, err := svc.Store.BackupLive("test", &keyring.LiveCredential{FileMirror: fixtureCredential("personal")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RestoreBackup(context.Background(), "latest", "bad alias", SwitchOptions{}); err == nil {
		t.Fatal("invalid alias should fail")
	}
	requireFixture(t, svc, "work")
	backups, err := svc.ListBackups()
	if err != nil || len(backups) != 1 {
		t.Fatalf("invalid alias created an unwanted backup; count=%d err=%v", len(backups), err)
	}
}

func TestLoginFailureRestoresPreviousCredentials(t *testing.T) {
	svc := liveFixture(t)
	writeFixture(t, svc, "work")
	bin := filepath.Join(t.TempDir(), "fake-agy")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n[ \"$1\" = login ] && exit 42\nexit 2\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	svc.Agy = agy.NewClient(bin)
	if _, backup, err := svc.LoginAndSave(context.Background(), "personal", "", "", true); err == nil || backup == "" {
		t.Fatalf("expected login failure and recovery backup; backup=%q err=%v", backup, err)
	}
	requireFixture(t, svc, "work")
}

type usageCallback struct {
	fakeServerController
	call func(context.Context) (string, error)
}

func (u *usageCallback) Usage(ctx context.Context, _ bool) (string, error) { return u.call(ctx) }

func TestUsageAllCancellationRestoresBeforeUnlock(t *testing.T) {
	svc := liveFixture(t)
	saveFixture(t, svc, "temporary")
	writeFixture(t, svc, "original")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svc.serverCtl = &usageCallback{call: func(ctx context.Context) (string, error) {
		requireFixture(t, svc, "temporary")
		wait, stop := context.WithTimeout(ctx, 60*time.Millisecond)
		defer stop()
		another, err := store.Open(svc.Store.BaseDir)
		if err != nil {
			t.Fatal(err)
		}
		if release, err := another.LockLive(wait); err == nil {
			release()
			t.Fatal("a second store acquired the live lock during the batch")
		} else if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
		cancel()
		return "", ctx.Err()
	}}
	res, err := svc.UsageAll(ctx, false)
	if !errors.Is(err, context.Canceled) || res == nil || !res.Restored || res.RestoredAlias != "" {
		t.Fatalf("unexpected cancellation result=%+v err=%v", res, err)
	}
	requireFixture(t, svc, "original")
}
