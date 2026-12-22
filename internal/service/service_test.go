package service

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agy-account/internal/agy"
	"agy-account/internal/keyring"
	"agy-account/internal/store"
)

type fakeBackend struct {
	secret   []byte
	probeErr error
}

func (f *fakeBackend) Name() string    { return "fake" }
func (f *fakeBackend) Available() bool { return true }
func (f *fakeBackend) Probe(_ context.Context) error {
	return f.probeErr
}
func (f *fakeBackend) Get(_ context.Context, _, _ string) ([]byte, error) {
	if len(f.secret) == 0 {
		return nil, keyring.ErrNotFound
	}
	return append([]byte(nil), f.secret...), nil
}
func (f *fakeBackend) Set(_ context.Context, _, _ string, secret []byte) error {
	f.secret = append([]byte(nil), secret...)
	return nil
}
func (f *fakeBackend) Delete(_ context.Context, _, _ string) error {
	f.secret = nil
	return nil
}

func TestContinueDryRunAndHandoff(t *testing.T) {
	tmp := t.TempDir()
	brainDir := filepath.Join(tmp, "brain")
	logPath := filepath.Join(brainDir, "conv-123", ".system_generated", "logs", "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		t.Fatalf("mkdir brain: %v", err)
	}
	if err := os.WriteFile(logPath, []byte(`{"type":"USER_INPUT","content":"<USER_REQUEST>\nFix bug\n</USER_REQUEST>"}`+"\n"), 0o600); err != nil {
		t.Fatalf("write transcript: %v", err)
	}
	t.Setenv("AGY_BRAIN_DIR", brainDir)

	st, err := store.Open(filepath.Join(tmp, "store"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	backend := &fakeBackend{
		secret: []byte(`{"email":"b@example.com","token":"tok-b"}`),
	}
	svc := &Service{
		Store: st,
		Keyring: &keyring.Manager{
			Backend:   backend,
			Service:   keyring.DefaultService,
			Account:   keyring.DefaultAccount,
			TokenFile: filepath.Join(tmp, "token"),
		},
		Agy: agy.NewClient("agy"),
	}

	ctx := context.Background()
	if _, _, err := svc.SaveCurrent(ctx, "b", "", ""); err != nil {
		t.Fatalf("SaveCurrent: %v", err)
	}

	dryRes, err := svc.Continue(ctx, "b", ContinueOptions{
		Model:  "hydrogen",
		DryRun: true,
	})
	if err != nil {
		t.Fatalf("Continue dry-run: %v", err)
	}
	if dryRes.LaunchCmd != "agy --model hydrogen -c" {
		t.Fatalf("LaunchCmd = %q, want %q", dryRes.LaunchCmd, "agy --model hydrogen -c")
	}

	// Test handoff generation + switch without invoking external agy binary.
	svc.Agy = nil
	handoffOut := filepath.Join(tmp, "handoff.md")
	res, err := svc.Continue(ctx, "b", ContinueOptions{
		UseHandoff: true,
		HandoffOut: handoffOut,
		NoRestart:  true,
	})
	if err != nil {
		t.Fatalf("Continue handoff: %v", err)
	}
	if res.Handoff == nil || res.Handoff.OutputPath != handoffOut {
		t.Fatalf("unexpected handoff result: %+v", res.Handoff)
	}
	if !strings.Contains(res.LaunchCmd, "-i ") || !strings.Contains(res.LaunchCmd, handoffOut) {
		t.Fatalf("expected -i handoff launch command, got: %q", res.LaunchCmd)
	}
}

func TestExtractEmailFromStatus(t *testing.T) {
	t.Parallel()

	got := extractEmailFromStatus("Signed in as alice@example.com (Google OAuth)")
	if got != "alice@example.com" {
		t.Fatalf("extractEmailFromStatus = %q, want alice@example.com", got)
	}
}

func TestSwitchAutoBackfillAndRestoreBackup(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	st, err := store.Open(filepath.Join(tmp, "store"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}

	unifiedTokenFile := filepath.Join(tmp, "antigravity-oauth-token-unified")
	unifiedSessionFile := filepath.Join(tmp, "antigravity-unified-session")
	mgr := &keyring.Manager{
		Backend:            &fakeBackend{},
		Service:            keyring.DefaultService,
		Account:            keyring.DefaultAccount,
		UnifiedAccount:     keyring.DefaultUnifiedAccount,
		TokenFile:          filepath.Join(tmp, "antigravity-oauth-token"),
		UnifiedTokenFile:   unifiedTokenFile,
		UnifiedSessionFile: unifiedSessionFile,
	}
	svc := &Service{Store: st, Keyring: mgr}

	ctx := context.Background()
	// Save acct-a and acct-b.
	if err := os.WriteFile(unifiedSessionFile, nil, 0o600); err != nil {
		t.Fatalf("write marker: %v", err)
	}
	if err := os.WriteFile(unifiedTokenFile, []byte(`{"email":"a@example.com","token":"a-v1"}`), 0o600); err != nil {
		t.Fatalf("write a-v1: %v", err)
	}
	if _, _, err := svc.SaveCurrent(ctx, "acct-a", "", ""); err != nil {
		t.Fatalf("SaveCurrent acct-a: %v", err)
	}

	if err := os.WriteFile(unifiedTokenFile, []byte(`{"email":"b@example.com","token":"b-v1"}`), 0o600); err != nil {
		t.Fatalf("write b-v1: %v", err)
	}
	if _, _, err := svc.SaveCurrent(ctx, "acct-b", "", ""); err != nil {
		t.Fatalf("SaveCurrent acct-b: %v", err)
	}

	// Simulate agy refreshing acct-b's OAuth token on disk before user switches back to acct-a.
	refreshedB := []byte(`{"email":"b@example.com","token":"b-v2-refreshed"}`)
	if err := os.WriteFile(unifiedTokenFile, refreshedB, 0o600); err != nil {
		t.Fatalf("write b-v2: %v", err)
	}

	swRes, err := svc.Switch(ctx, "acct-a", SwitchOptions{})
	if err != nil {
		t.Fatalf("Switch to acct-a: %v", err)
	}
	if swRes.BackfilledAlias != "acct-b" {
		t.Fatalf("BackfilledAlias = %q, want acct-b", swRes.BackfilledAlias)
	}

	snapB, err := st.GetSnapshot("acct-b")
	if err != nil {
		t.Fatalf("GetSnapshot acct-b: %v", err)
	}
	if !bytes.Equal(snapB.UnifiedToken, refreshedB) {
		t.Fatalf("acct-b snapshot was not backfilled with refreshed token")
	}

	// Restore latest backup (which holds b-v2-refreshed) and save as recovered.
	restoreRes, err := svc.RestoreBackup(ctx, "latest", "recovered", SwitchOptions{})
	if err != nil {
		t.Fatalf("RestoreBackup: %v", err)
	}
	if restoreRes.SavedAlias != "recovered" {
		t.Fatalf("SavedAlias = %q, want recovered", restoreRes.SavedAlias)
	}
	liveAfterRestore, _, err := mgr.ReadLive(ctx)
	if err != nil || !bytes.Equal(liveAfterRestore.PrimaryPayload(), refreshedB) {
		t.Fatalf("live credentials after restore mismatch: err=%v", err)
	}
}

func TestQuotaParsingAndSmartNextSelection(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 21, 9, 25, 0, 0, time.UTC)
	sampleJSON := `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","buckets":[{"id":"gemini-weekly","window":"weekly","remaining_fraction":0.22,"reset_time":"2026-12-22T03:59:58Z"},{"id":"gemini-5h","window":"5h","remaining_fraction":0.51,"reset_time":"2026-12-21T13:25:44Z"}]},{"name":"Claude and GPT models","buckets":[{"id":"3p-weekly","window":"weekly","remaining_fraction":0.5,"reset_time":"2026-12-28T08:12:11Z"},{"id":"3p-5h","window":"5h","remaining_fraction":0,"reset_time":"2026-12-21T13:12:11Z"}]}]}}}`

	q, err := ParseQuotaOutput(sampleJSON, now)
	if err != nil {
		t.Fatalf("ParseQuotaOutput: %v", err)
	}
	if len(q.Buckets) != 4 {
		t.Fatalf("buckets len = %d, want 4", len(q.Buckets))
	}
	if !strings.Contains(q.Summary, "G:51%/22%") || !strings.Contains(q.Summary, "3P:0%") {
		t.Fatalf("unexpected quota summary: %q", q.Summary)
	}

	// Check 3p group is exhausted before reset, and refreshed after reset.
	_, known, exhausted, _ := EffectiveQuotaScore(q, "3p", now)
	if !known || !exhausted {
		t.Fatalf("expected 3p to be known+exhausted, got known=%t exhausted=%t", known, exhausted)
	}
	later := time.Date(2026, 12, 21, 14, 0, 0, 0, time.UTC)
	scoreLater, _, exhaustedLater, _ := EffectiveQuotaScore(q, "3p", later)
	if exhaustedLater || scoreLater < 0.49 {
		t.Fatalf("expected 3p 5h bucket to refresh after reset_time, got score=%v exhausted=%t", scoreLater, exhaustedLater)
	}

	// Test SelectNext ranking across 3 accounts.
	tmp := t.TempDir()
	st, err := store.Open(filepath.Join(tmp, "store"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	mgr := &keyring.Manager{
		Backend:   &fakeBackend{},
		Service:   keyring.DefaultService,
		Account:   keyring.DefaultAccount,
		TokenFile: filepath.Join(tmp, "tok"),
	}
	svc := &Service{Store: st, Keyring: mgr}

	for alias, tok := range map[string]string{
		"a": `{"email":"a@test","token":"ta"}`,
		"b": `{"email":"b@test","token":"tb"}`,
		"c": `{"email":"c@test","token":"tc"}`,
	} {
		if _, err := st.Save(alias, "", "", &keyring.LiveCredential{FileMirror: []byte(tok), FileFound: true}); err != nil {
			t.Fatalf("Save %s: %v", alias, err)
		}
	}
	// Make "a" active & live.
	_ = st.SetActive("a")
	_ = os.WriteFile(mgr.TokenFile, []byte(`{"email":"a@test","token":"ta"}`), 0o600)

	// Mark "b" exhausted for 3p, "c" healthy at 85%.
	future := time.Now().UTC().Add(3 * time.Hour)
	_ = st.UpdateQuota("b", &store.QuotaSnapshot{
		CheckedAt: time.Now().UTC(),
		Buckets: []store.QuotaBucket{
			{Group: "Claude and GPT models", ID: "3p-5h", Window: "5h", RemainingFraction: 0, RemainingPercent: 0, ResetTime: future},
		},
	})
	_ = st.UpdateQuota("c", &store.QuotaSnapshot{
		CheckedAt: time.Now().UTC(),
		Buckets: []store.QuotaBucket{
			{Group: "Claude and GPT models", ID: "3p-5h", Window: "5h", RemainingFraction: 0.85, RemainingPercent: 85, ResetTime: future},
		},
	})

	plan, err := svc.SelectNext(context.Background(), NextOptions{Group: "3p"})
	if err != nil {
		t.Fatalf("SelectNext: %v", err)
	}
	if plan.Selected == nil || plan.Selected.Alias != "c" {
		t.Fatalf("SelectNext picked %+v, want alias c", plan.Selected)
	}
}

func TestDoctorDetectsShadowing(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	st, err := store.Open(filepath.Join(tmp, "store"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	unifiedFile := filepath.Join(tmp, "antigravity-oauth-token-unified")
	legacyFile := filepath.Join(tmp, "antigravity-oauth-token")
	_ = os.WriteFile(unifiedFile, []byte(`{"token":"u"}`), 0o600)
	_ = os.WriteFile(legacyFile, []byte(`{"token":"l"}`), 0o600)

	svc := &Service{
		Store: st,
		Keyring: &keyring.Manager{
			Backend:          &fakeBackend{},
			Service:          keyring.DefaultService,
			Account:          keyring.DefaultAccount,
			UnifiedAccount:   keyring.DefaultUnifiedAccount,
			TokenFile:        legacyFile,
			UnifiedTokenFile: unifiedFile,
		},
	}

	report, err := svc.Doctor(context.Background())
	if err != nil {
		t.Fatalf("Doctor: %v", err)
	}
	foundShadowWarn := false
	for _, c := range report.Checks {
		if c.Name == "credential_shadowing" && c.Status == "warn" {
			foundShadowWarn = true
		}
	}
	if !foundShadowWarn {
		t.Fatalf("expected credential_shadowing warning in doctor report, got %+v", report.Checks)
	}
}

func TestSmartNextPriorityDisabledAndMinQuotaThreshold(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	st, err := store.Open(filepath.Join(tmp, "store"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	mgr := &keyring.Manager{
		Backend:   &fakeBackend{},
		Service:   keyring.DefaultService,
		Account:   keyring.DefaultAccount,
		TokenFile: filepath.Join(tmp, "tok"),
	}
	svc := &Service{Store: st, Keyring: mgr}

	for alias, tok := range map[string]string{
		"a": `{"email":"a@test","token":"ta"}`,
		"b": `{"email":"b@test","token":"tb"}`,
		"c": `{"email":"c@test","token":"tc"}`,
		"d": `{"email":"d@test","token":"td"}`,
	} {
		if _, err := st.Save(alias, "", "", &keyring.LiveCredential{FileMirror: []byte(tok), FileFound: true}); err != nil {
			t.Fatalf("Save %s: %v", alias, err)
		}
	}
	_ = st.SetActive("a")
	_ = os.WriteFile(mgr.TokenFile, []byte(`{"email":"a@test","token":"ta"}`), 0o600)

	future := time.Now().UTC().Add(2 * time.Hour)
	// a (current): 40% remaining
	_ = st.UpdateQuota("a", &store.QuotaSnapshot{
		CheckedAt: time.Now().UTC(),
		Buckets:   []store.QuotaBucket{{Group: "Gemini Models", ID: "gemini-5h", Window: "5h", RemainingFraction: 0.40, RemainingPercent: 40, ResetTime: future}},
	})
	// b: 95% remaining, but DISABLED -> must be skipped.
	_ = st.UpdateQuota("b", &store.QuotaSnapshot{
		CheckedAt: time.Now().UTC(),
		Buckets:   []store.QuotaBucket{{Group: "Gemini Models", ID: "gemini-5h", Window: "5h", RemainingFraction: 0.95, RemainingPercent: 95, ResetTime: future}},
	})
	_, _ = svc.SetDisabled("b", true)
	// c: 10% remaining (below 20% threshold).
	_ = st.UpdateQuota("c", &store.QuotaSnapshot{
		CheckedAt: time.Now().UTC(),
		Buckets:   []store.QuotaBucket{{Group: "Gemini Models", ID: "gemini-5h", Window: "5h", RemainingFraction: 0.10, RemainingPercent: 10, ResetTime: future}},
	})
	// d: 60% remaining with priority 5 -> should win.
	_ = st.UpdateQuota("d", &store.QuotaSnapshot{
		CheckedAt: time.Now().UTC(),
		Buckets:   []store.QuotaBucket{{Group: "Gemini Models", ID: "gemini-5h", Window: "5h", RemainingFraction: 0.60, RemainingPercent: 60, ResetTime: future}},
	})
	pri := 5
	_, _ = svc.EditAccount("d", store.MetaPatch{Priority: &pri})

	// 1. OnlyIfLow with minQuota=20: current account "a" has 40% >= 20% -> skip switching.
	skipRes, err := svc.SelectNext(context.Background(), NextOptions{Group: "gemini", MinQuota: 20, OnlyIfLow: true})
	if err != nil {
		t.Fatalf("SelectNext only-if-low: %v", err)
	}
	if !skipRes.Skipped || skipRes.Selected == nil || skipRes.Selected.Alias != "a" {
		t.Fatalf("expected switch skipped staying on a, got %+v", skipRes)
	}

	// 2. OnlyIfLow with minQuota=50: current "a" (40%) < 50% -> must switch to "d" (skipping disabled "b" and low "c").
	pickRes, err := svc.SelectNext(context.Background(), NextOptions{Group: "gemini", MinQuota: 50, OnlyIfLow: true})
	if err != nil {
		t.Fatalf("SelectNext minQuota=50: %v", err)
	}
	if pickRes.Skipped || pickRes.Selected == nil || pickRes.Selected.Alias != "d" {
		t.Fatalf("expected alias d, got %+v", pickRes)
	}
}

func TestCollectLocalStatsAndProcessFilter(t *testing.T) {
	t.Parallel()

	brainDir := t.TempDir()
	now := time.Date(2026, 12, 21, 9, 30, 0, 0, time.UTC)

	logPath := filepath.Join(brainDir, "conv-1", ".system_generated", "logs", "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	lines := strings.Join([]string{
		`{"type":"USER_INPUT","created_at":"2026-12-21T09:00:00Z","content":"hello world 123456"}`,
		`{"type":"TOOL_CALL","created_at":"2026-12-21T09:00:01Z","content":"run_command"}`,
		`{"type":"PLANNER_RESPONSE","created_at":"2026-12-21T09:00:02Z","content":"done answering"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(logPath, []byte(lines), 0o600); err != nil {
		t.Fatalf("write transcript: %v", err)
	}

	report, err := CollectLocalStats(brainDir, 7, now)
	if err != nil {
		t.Fatalf("CollectLocalStats: %v", err)
	}
	if report.TotalSessions != 1 || report.TotalUserTurns != 1 || report.TotalAssistantTurns != 1 || report.TotalToolCalls != 1 {
		t.Fatalf("unexpected stats report: %+v", report)
	}
	if report.TotalApproxTokens <= 0 || len(report.Daily) != 1 {
		t.Fatalf("expected positive tokens and 1 daily bucket, got %+v", report)
	}

	if !isActiveAgyCommand([]string{"/usr/local/bin/agy"}) {
		t.Fatal("expected bare agy binary to be treated as active")
	}
	if isActiveAgyCommand([]string{"/usr/local/bin/agy-account", "switch"}) {
		t.Fatal("agy-account must not be treated as active agy session")
	}
	if isActiveAgyCommand([]string{"agy", "usage", "--json"}) {
		t.Fatal("agy usage must not be treated as active interactive session")
	}
	if !hasCustomProfileDirFlag([]string{"agy", "--gemini-dir", "/tmp/p1"}) {
		t.Fatal("expected --gemini-dir to be detected")
	}
	if !hasCustomProfileDirFlag([]string{"agy", "--app-data-dir=/tmp/p2"}) {
		t.Fatal("expected --app-data-dir= to be detected")
	}
	if hasCustomProfileDirFlag([]string{"agy", "-c"}) {
		t.Fatal("normal agy -c must not trigger custom profile dir detection")
	}
	if !isHeadlessEnv("linux", func(k string) string {
		if k == "SSH_CONNECTION" {
			return "1.2.3.4 1234 5.6.7.8 22"
		}
		return ""
	}) {
		t.Fatal("expected linux SSH env to be detected as headless")
	}
	if isHeadlessEnv("linux", func(k string) string {
		if k == "DISPLAY" {
			return ":0"
		}
		return ""
	}) {
		t.Fatal("expected linux desktop with DISPLAY to not be headless")
	}
}

func TestDoctorDetectsLockedKeyringAndCustomDirCollision(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	st, err := store.Open(filepath.Join(tmp, "store"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	tokenFile := filepath.Join(tmp, "antigravity-oauth-token")
	_ = os.WriteFile(tokenFile, []byte(`{"token":"t"}`), 0o600)

	svc := &Service{
		Store: st,
		Keyring: &keyring.Manager{
			Backend:   &fakeBackend{probeErr: keyring.ErrKeyringLocked},
			Service:   keyring.DefaultService,
			Account:   keyring.DefaultAccount,
			TokenFile: tokenFile,
		},
		processDetector: func(context.Context) ActiveProcessInfo {
			return ActiveProcessInfo{
				Count:         2,
				PIDs:          []int{101, 202},
				CustomDirPIDs: []int{202},
			}
		},
	}

	report, err := svc.Doctor(context.Background())
	if err != nil {
		t.Fatalf("Doctor: %v", err)
	}

	var foundLocked, foundIsolation bool
	for _, c := range report.Checks {
		if c.Name == "keyring_backend" && c.Status == "warn" && c.Hint != "" {
			foundLocked = true
		}
		if c.Name == "profile_slot_isolation" && c.Status == "warn" && strings.Contains(c.Message, "202") {
			foundIsolation = true
		}
	}
	if !foundLocked {
		t.Fatalf("expected locked keyring warning with hint, got %+v", report.Checks)
	}
	if !foundIsolation {
		t.Fatalf("expected profile_slot_isolation warning for PID 202, got %+v", report.Checks)
	}
}
