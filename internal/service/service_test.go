package service

import (
	"bytes"
	"context"
	"errors"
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

type fakeServerController struct {
	running         bool
	restartCalls    int
	forceCalls      int
	waitCalls       int
	detachedPID     int
	detachedCalls   int
	usageOutputs    []string
	usageCallIndex  int
	restartErr      error
	serverStatusErr error
}

func (f *fakeServerController) Usage(_ context.Context, _ bool) (string, error) {
	if f.usageCallIndex >= len(f.usageOutputs) {
		return "", errors.New("unexpected usage call")
	}
	out := f.usageOutputs[f.usageCallIndex]
	f.usageCallIndex++
	return out, nil
}
func (f *fakeServerController) ServerStatus(_ context.Context) (*agy.ServerStatusResult, error) {
	if f.serverStatusErr != nil {
		return nil, f.serverStatusErr
	}
	return &agy.ServerStatusResult{Running: f.running, Output: "mock"}, nil
}
func (f *fakeServerController) ServerRestart(_ context.Context, force bool) (string, error) {
	f.restartCalls++
	if force {
		f.forceCalls++
	}
	return "restarted", f.restartErr
}
func (f *fakeServerController) ServerRestartWait(_ context.Context) (string, error) {
	f.waitCalls++
	return "restarted-after-wait", f.restartErr
}
func (f *fakeServerController) StartDetachedServerRestartWait() (int, error) {
	f.detachedCalls++
	if f.detachedPID == 0 {
		f.detachedPID = 43210
	}
	return f.detachedPID, nil
}

func TestSwitchAutoRestartModesAndStrictGuard(t *testing.T) {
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
		TokenFile: filepath.Join(tmp, "token"),
	}
	if _, err := st.Save("work", "", "", &keyring.LiveCredential{
		FileMirror: []byte(`{"email":"work@test","token":"t-work"}`),
		FileFound:  true,
	}); err != nil {
		t.Fatalf("Save work: %v", err)
	}

	ctx := context.Background()

	// 1. Strict mode aborts when active processes exist.
	ctl := &fakeServerController{running: true}
	svcStrict := &Service{
		Store:     st,
		Keyring:   mgr,
		serverCtl: ctl,
		processDetector: func(context.Context) ActiveProcessInfo {
			return ActiveProcessInfo{Count: 1, PIDs: []int{999}}
		},
	}
	if _, err := svcStrict.Switch(ctx, "work", SwitchOptions{Strict: true, RestartServer: true}); err == nil {
		t.Fatal("expected strict switch to fail when active processes exist")
	}

	// 2. DeferRestart schedules background --wait when shared server is running.
	svcDefer := &Service{Store: st, Keyring: mgr, serverCtl: ctl}
	resDefer, err := svcDefer.Switch(ctx, "work", SwitchOptions{DeferRestart: true})
	if err != nil {
		t.Fatalf("Switch DeferRestart: %v", err)
	}
	if !resDefer.ServerRunning || !resDefer.ServerRestartScheduled || resDefer.ServerRestartPID != 43210 || ctl.detachedCalls != 1 {
		t.Fatalf("unexpected deferred restart result: %+v ctl=%+v", resDefer, ctl)
	}

	// 3. When shared server is NOT running, RestartServer/DeferRestart safely skips without error.
	mgr = &keyring.Manager{TokenFile: filepath.Join(tmp, "stopped-token")}
	ctlStopped := &fakeServerController{running: false}
	svcStopped := &Service{Store: st, Keyring: mgr, serverCtl: ctlStopped}
	resStopped, err := svcStopped.Switch(ctx, "work", SwitchOptions{RestartServer: true})
	if err != nil {
		t.Fatalf("Switch when server stopped: %v", err)
	}
	if resStopped.ServerRunning || resStopped.ServerRestarted || resStopped.ServerRestartScheduled || ctlStopped.restartCalls != 0 {
		t.Fatalf("expected no restart calls when server inactive: %+v ctl=%+v", resStopped, ctlStopped)
	}

	// 4. Synchronous CLI restart when server is running.
	mgr = &keyring.Manager{TokenFile: filepath.Join(tmp, "sync-token")}
	ctlSync := &fakeServerController{running: true}
	svcSync := &Service{Store: st, Keyring: mgr, serverCtl: ctlSync}
	resSync, err := svcSync.Switch(ctx, "work", SwitchOptions{RestartServer: true})
	if err != nil {
		t.Fatalf("Switch sync restart: %v", err)
	}
	if !resSync.ServerRestarted || ctlSync.restartCalls != 1 {
		t.Fatalf("expected synchronous server restart, got %+v ctl=%+v", resSync, ctlSync)
	}
	resSame, err := svcSync.Switch(ctx, "work", SwitchOptions{RestartServer: true})
	if err != nil || resSame.State != "unchanged" || !resSame.Noop || resSame.BackupPath != "" || ctlSync.restartCalls != 1 {
		t.Fatalf("same account should skip restart and backup: result=%+v calls=%d err=%v", resSame, ctlSync.restartCalls, err)
	}
}

func TestUsageAllBatchRefreshAndRestore(t *testing.T) {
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
		TokenFile: filepath.Join(tmp, "token"),
	}

	origPayload := []byte(`{"email":"a@test","token":"tok-a"}`)
	if _, err := st.Save("a", "", "", &keyring.LiveCredential{FileMirror: origPayload, FileFound: true}); err != nil {
		t.Fatalf("Save a: %v", err)
	}
	if _, err := st.Save("b", "", "", &keyring.LiveCredential{FileMirror: []byte(`{"email":"b@test","token":"tok-b"}`), FileFound: true}); err != nil {
		t.Fatalf("Save b: %v", err)
	}
	if _, err := st.Save("disabled-acct", "", "", &keyring.LiveCredential{FileMirror: []byte(`{"email":"d@test","token":"tok-d"}`), FileFound: true}); err != nil {
		t.Fatalf("Save d: %v", err)
	}
	_, _ = st.SetDisabled("disabled-acct", true)
	_ = st.SetActive("a")
	_ = os.WriteFile(mgr.TokenFile, origPayload, 0o600)

	ctl := &fakeServerController{
		usageOutputs: []string{
			`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","buckets":[{"id":"gemini-5h","window":"5h","remaining_fraction":0.8,"reset_time":"2026-12-31T12:00:00Z"}]}]}}}`,
			`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","buckets":[{"id":"gemini-5h","window":"5h","remaining_fraction":0.3,"reset_time":"2026-12-31T12:00:00Z"}]}]}}}`,
		},
	}
	svc := &Service{
		Store:     st,
		Keyring:   mgr,
		serverCtl: ctl,
		processDetector: func(context.Context) ActiveProcessInfo {
			return ActiveProcessInfo{Count: 0}
		},
	}

	ctx := context.Background()
	res, err := svc.UsageAll(ctx, false)
	if err != nil {
		t.Fatalf("UsageAll: %v", err)
	}
	if res.Total != 2 || res.Succeeded != 2 || res.Failed != 0 || res.RestoredAlias != "a" {
		t.Fatalf("unexpected UsageAllResult: %+v", res)
	}

	// Original credential and active alias must be restored.
	liveAfter, _, err := mgr.ReadLive(ctx)
	if err != nil || !bytes.Equal(liveAfter.PrimaryPayload(), origPayload) {
		t.Fatalf("original credential was not restored: err=%v payload=%q", err, liveAfter.PrimaryPayload())
	}
	accounts, active, err := st.List()
	if err != nil || active != "a" {
		t.Fatalf("active alias not restored: active=%q err=%v", active, err)
	}
	for _, acc := range accounts {
		if acc.Alias == "a" && (acc.Quota == nil || acc.Quota.Summary != "G:80%") {
			t.Fatalf("account a quota not cached: %+v", acc.Quota)
		}
		if acc.Alias == "b" && (acc.Quota == nil || acc.Quota.Summary != "G:30%") {
			t.Fatalf("account b quota not cached: %+v", acc.Quota)
		}
	}

	// Guard refuses when active agy processes exist without --force.
	svc.processDetector = func(context.Context) ActiveProcessInfo {
		return ActiveProcessInfo{Count: 1, PIDs: []int{555}}
	}
	if _, err := svc.UsageAll(ctx, false); err == nil {
		t.Fatal("expected UsageAll without --force to refuse when active agy processes exist")
	}
}

func TestCollectLocalStatsDirsDeduplicatesAcrossProducts(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	dirCLI := filepath.Join(t.TempDir(), "cli-brain")
	dirIDE := filepath.Join(t.TempDir(), "ide-brain")

	p1 := filepath.Join(dirCLI, "conv-shared", ".system_generated", "logs", "transcript.jsonl")
	p2 := filepath.Join(dirIDE, "conv-shared", ".system_generated", "logs", "transcript.jsonl")
	p3 := filepath.Join(dirIDE, "conv-ide-only", ".system_generated", "logs", "transcript.jsonl")
	for _, p := range []string{p1, p2, p3} {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
	}
	_ = os.WriteFile(p1, []byte(`{"type":"USER_INPUT","created_at":"2026-12-31T09:00:00Z","content":"old"}`+"\n"), 0o600)
	_ = os.WriteFile(p2, []byte(`{"type":"USER_INPUT","created_at":"2026-12-31T09:30:00Z","content":"newer"}`+"\n"), 0o600)
	_ = os.WriteFile(p3, []byte(`{"type":"USER_INPUT","created_at":"2026-12-31T09:45:00Z","content":"ide"}`+"\n"), 0o600)
	oldT := now.Add(-2 * time.Hour)
	_ = os.Chtimes(p1, oldT, oldT)

	rep, err := CollectLocalStatsDirs([]string{dirCLI, dirIDE}, 7, now)
	if err != nil {
		t.Fatalf("CollectLocalStatsDirs: %v", err)
	}
	if rep.TotalSessions != 2 || len(rep.BrainDirs) != 2 {
		t.Fatalf("expected 2 deduplicated sessions across 2 brain dirs, got %+v", rep)
	}
}
