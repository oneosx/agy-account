package preferences

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadMissingReturnsDefaults(t *testing.T) {
	got, err := Load(t.TempDir())
	if err != nil {
		t.Fatalf("Load missing: %v", err)
	}
	want := DefaultSettings()
	if got != want {
		t.Fatalf("Load missing = %+v, want %+v", got, want)
	}
}

func TestSaveLoadRoundTripPrivateAtomic(t *testing.T) {
	base := filepath.Join(t.TempDir(), "store")
	saved, err := Save(base, Settings{Group: "3p", MinQuota: 25, Restart: "wait"})
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	if saved.Group != Group3P || saved.MinQuota != 25 || saved.Restart != RestartWait {
		t.Fatalf("unexpected normalized settings: %+v", saved)
	}

	loaded, err := Load(base)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if loaded != saved {
		t.Fatalf("Load = %+v, want %+v", loaded, saved)
	}

	info, err := os.Stat(filepath.Join(base, preferencesFileName))
	if err != nil {
		t.Fatalf("stat preferences: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("preferences mode = %o, want 600", info.Mode().Perm())
	}
	dirInfo, err := os.Stat(base)
	if err != nil {
		t.Fatalf("stat base dir: %v", err)
	}
	if dirInfo.Mode().Perm() != 0o700 {
		t.Fatalf("base dir mode = %o, want 700", dirInfo.Mode().Perm())
	}

	entries, err := os.ReadDir(base)
	if err != nil {
		t.Fatalf("read base dir: %v", err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".preferences-") {
			t.Fatalf("leftover temp file: %s", entry.Name())
		}
	}
}

func TestSaveValidation(t *testing.T) {
	base := t.TempDir()
	cases := []Settings{
		{Group: "invalid", Restart: RestartAuto},
		{Group: GroupAll, MinQuota: -1, Restart: RestartAuto},
		{Group: GroupAll, MinQuota: 101, Restart: RestartAuto},
		{Group: GroupAll, Restart: "sometimes"},
	}
	for _, tc := range cases {
		if _, err := Save(base, tc); err == nil {
			t.Fatalf("Save(%+v) expected validation error", tc)
		}
	}
}

func TestLoadInvalidFileErrors(t *testing.T) {
	base := t.TempDir()
	if err := os.WriteFile(filepath.Join(base, preferencesFileName), []byte("{not json"), 0o600); err != nil {
		t.Fatalf("write invalid json: %v", err)
	}
	if _, err := Load(base); err == nil {
		t.Fatal("Load malformed json expected error")
	}

	if err := os.WriteFile(filepath.Join(base, preferencesFileName), []byte(`{"group":"bogus","min_quota":0,"restart":"auto"}`), 0o600); err != nil {
		t.Fatalf("write invalid values: %v", err)
	}
	if _, err := Load(base); err == nil {
		t.Fatal("Load invalid values expected error")
	}
}

func TestResetRemovesFile(t *testing.T) {
	base := t.TempDir()
	if _, err := Save(base, Settings{Group: GroupGemini, MinQuota: 10, Restart: RestartNever}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if err := Reset(base); err != nil {
		t.Fatalf("Reset: %v", err)
	}
	got, err := Load(base)
	if err != nil {
		t.Fatalf("Load after reset: %v", err)
	}
	if got != DefaultSettings() {
		t.Fatalf("Load after reset = %+v, want defaults", got)
	}
	if err := Reset(base); err != nil {
		t.Fatalf("second Reset should be idempotent: %v", err)
	}
}

func TestRestartModePrecedence(t *testing.T) {
	t.Setenv("AGY_ACCOUNT_AUTO_RESTART", "")
	if got := (Settings{Restart: RestartWait}).RestartMode(); got != RestartWait {
		t.Fatalf("saved wait without env = %q, want wait", got)
	}
	if got := (Settings{Restart: RestartNever}).RestartMode(); got != RestartNever {
		t.Fatalf("saved never without env = %q, want never", got)
	}
	if got := (Settings{}).RestartMode(); got != RestartAuto {
		t.Fatalf("zero settings without env = %q, want auto", got)
	}

	t.Setenv("AGY_ACCOUNT_AUTO_RESTART", "0")
	if got := (Settings{Restart: RestartWait}).RestartMode(); got != RestartNever {
		t.Fatalf("env=0 should override saved wait, got %q", got)
	}

	t.Setenv("AGY_ACCOUNT_AUTO_RESTART", "true")
	if got := (Settings{Restart: RestartNever}).RestartMode(); got != RestartAuto {
		t.Fatalf("env=true should override saved never, got %q", got)
	}
}
