package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agy-account/internal/agy"
	"agy-account/internal/i18n"
	"agy-account/internal/keyring"
	"agy-account/internal/preferences"
	"agy-account/internal/service"
	"agy-account/internal/store"
)

type testKeyringBackend struct {
	secret []byte
}

func (b *testKeyringBackend) Name() string    { return "test" }
func (b *testKeyringBackend) Available() bool { return true }
func (b *testKeyringBackend) Get(_ context.Context, _, _ string) ([]byte, error) {
	if len(b.secret) == 0 {
		return nil, keyring.ErrNotFound
	}
	return append([]byte(nil), b.secret...), nil
}
func (b *testKeyringBackend) Set(_ context.Context, _, _ string, secret []byte) error {
	b.secret = append([]byte(nil), secret...)
	return nil
}
func (b *testKeyringBackend) Delete(_ context.Context, _, _ string) error {
	b.secret = nil
	return nil
}

func forceEnglish(t *testing.T) {
	t.Helper()
	t.Setenv("AGY_ACCOUNT_LANG", "en")
	i18n.ResetForTest()
	t.Cleanup(i18n.ResetForTest)
}

func newTestService(t *testing.T) *service.Service {
	t.Helper()
	tmp := t.TempDir()
	st, err := store.Open(filepath.Join(tmp, "store"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	mgr := &keyring.Manager{
		Backend:            &testKeyringBackend{},
		Service:            keyring.DefaultService,
		Account:            keyring.DefaultAccount,
		UnifiedAccount:     keyring.DefaultUnifiedAccount,
		TokenFile:          filepath.Join(tmp, "antigravity-oauth-token"),
		UnifiedTokenFile:   filepath.Join(tmp, "antigravity-oauth-token-unified"),
		UnifiedSessionFile: filepath.Join(tmp, "antigravity-unified-session"),
	}
	return &service.Service{Store: st, Keyring: mgr}
}

func saveTestAccount(t *testing.T, svc *service.Service, alias, token string) *store.AccountMeta {
	t.Helper()
	meta, err := svc.Store.Save(alias, "", "", &keyring.LiveCredential{
		FileMirror: []byte(token),
		FileFound:  true,
	})
	if err != nil {
		t.Fatalf("Save %s: %v", alias, err)
	}
	return meta
}

func writeLiveToken(t *testing.T, svc *service.Service, token string) {
	t.Helper()
	if err := os.WriteFile(svc.Keyring.TokenFile, []byte(token), 0o600); err != nil {
		t.Fatalf("write live token: %v", err)
	}
}

func sampleQuota(checkedAt time.Time) *store.QuotaSnapshot {
	return &store.QuotaSnapshot{
		CheckedAt: checkedAt,
		Buckets: []store.QuotaBucket{
			{
				Group:             "Gemini Models",
				ID:                "gemini-5h",
				Window:            "5h",
				RemainingFraction: 0.80,
				RemainingPercent:  80,
				ResetTime:         checkedAt.Add(3 * time.Hour),
			},
		},
	}
}

func TestRunListCompactVerboseAndJSON(t *testing.T) {
	forceEnglish(t)
	svc := newTestService(t)
	metaA := saveTestAccount(t, svc, "alpha", `{"email":"a@example.com","token":"ta"}`)
	saveTestAccount(t, svc, "beta", `{"email":"b@example.com","token":"tb"}`)
	if err := svc.Store.UpdateQuota("alpha", sampleQuota(time.Now().UTC().Add(-time.Hour))); err != nil {
		t.Fatalf("UpdateQuota: %v", err)
	}

	var out bytes.Buffer
	if err := runList(context.Background(), svc, nil, &out); err != nil {
		t.Fatalf("runList: %v", err)
	}
	text := out.String()
	if strings.Contains(text, metaA.Fingerprint) {
		t.Fatalf("default list output should not contain fingerprint: %s", text)
	}
	if !strings.Contains(text, "alpha") || !strings.Contains(text, "80% remaining") {
		t.Fatalf("compact list missing expected data: %s", text)
	}
	display := service.QuotaDisplay(sampleQuota(time.Now().UTC().Add(-time.Hour)), time.Now().UTC())
	if !strings.Contains(text, display) {
		t.Fatalf("list output should include QuotaDisplay %q: %s", display, text)
	}

	out.Reset()
	if err := runList(context.Background(), svc, []string{"--verbose"}, &out); err != nil {
		t.Fatalf("runList verbose: %v", err)
	}
	if !strings.Contains(out.String(), metaA.Fingerprint) {
		t.Fatalf("verbose list should contain fingerprint %q: %s", metaA.Fingerprint, out.String())
	}

	out.Reset()
	if err := runList(context.Background(), svc, []string{"--json"}, &out); err != nil {
		t.Fatalf("runList json: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatalf("list json invalid: %v\n%s", err, out.String())
	}
	for _, key := range []string{"active_alias", "accounts", "warnings"} {
		if _, ok := payload[key]; !ok {
			t.Fatalf("list JSON missing preserved key %q: %v", key, payload)
		}
	}
	accounts, _ := payload["accounts"].([]any)
	if len(accounts) != 2 {
		t.Fatalf("list JSON accounts = %d, want 2", len(accounts))
	}
	first, _ := accounts[0].(map[string]any)
	if first["fingerprint"] != metaA.Fingerprint {
		t.Fatalf("list JSON fingerprint = %v, want %s", first["fingerprint"], metaA.Fingerprint)
	}
}

func TestBuildPickerAccountsOrderingAndMarkers(t *testing.T) {
	forceEnglish(t)
	now := time.Now().UTC()
	quota := sampleQuota(now.Add(-time.Hour))
	res := &service.ListResult{
		ActiveAlias:    "beta",
		LiveMatchAlias: "gamma",
		Accounts: []service.AccountItem{
			{AccountMeta: store.AccountMeta{Alias: "alpha", Email: "a@example.com"}},
			{AccountMeta: store.AccountMeta{Alias: "beta", Email: "b@example.com"}, Active: true},
			{AccountMeta: store.AccountMeta{Alias: "gamma", Email: "g@example.com", Quota: quota}, LiveMatch: true},
		},
	}
	plan := &service.NextResult{Selected: &service.NextCandidate{Alias: "alpha"}}
	entries := buildPickerAccounts(res, plan)
	if len(entries) != 3 {
		t.Fatalf("entries len = %d, want 3", len(entries))
	}
	if entries[0].Alias != "gamma" || !entries[0].LiveMatch {
		t.Fatalf("first entry should be live match gamma, got %+v", entries[0])
	}
	if entries[1].Alias != "beta" || !entries[1].RecordedActive || entries[1].LiveMatch {
		t.Fatalf("second entry should be last recorded beta, got %+v", entries[1])
	}
	if entries[2].Alias != "alpha" || !entries[2].Recommended {
		t.Fatalf("third entry should be recommended alpha, got %+v", entries[2])
	}

	var out bytes.Buffer
	renderPicker(&out, entries, now)
	text := out.String()
	for _, want := range []string{"[live", "last recorded", "recommended", service.QuotaDisplay(quota, now)} {
		if !strings.Contains(text, want) {
			t.Fatalf("rendered picker missing %q:\n%s", want, text)
		}
	}

	noLive := &service.ListResult{
		ActiveAlias: "beta",
		Accounts: []service.AccountItem{
			{AccountMeta: store.AccountMeta{Alias: "beta"}, Active: true},
			{AccountMeta: store.AccountMeta{Alias: "gamma"}},
		},
	}
	entries = buildPickerAccounts(noLive, nil)
	if entries[0].Alias != "beta" || !entries[0].RecordedActive || entries[0].LiveMatch {
		t.Fatalf("without live match, recorded account should be first and not marked live: %+v", entries[0])
	}
	out.Reset()
	renderPicker(&out, entries, now)
	if strings.Contains(out.String(), "[live") {
		t.Fatalf("picker must not claim live match when none: %s", out.String())
	}
}

func TestResolvePickerChoice(t *testing.T) {
	forceEnglish(t)
	entries := []pickerAccount{
		{Alias: "work"},
		{Alias: "work2"},
		{Alias: "personal"},
	}
	cases := []struct {
		in   string
		want string
	}{
		{"1", "work"},
		{"2", "work2"},
		{"work2", "work2"},
		{"WORK", "work"},
		{"per", "personal"},
	}
	for _, tc := range cases {
		got, err := resolvePickerChoice(tc.in, entries)
		if err != nil || got != tc.want {
			t.Fatalf("resolvePickerChoice(%q) = %q, %v; want %q", tc.in, got, err, tc.want)
		}
	}
	if _, err := resolvePickerChoice("wor", entries); err == nil || !strings.Contains(err.Error(), "work") || !strings.Contains(err.Error(), "work2") {
		t.Fatalf("ambiguous prefix error = %v", err)
	}
	if _, err := resolvePickerChoice("9", entries); err == nil {
		t.Fatal("out-of-range numeric choice should error")
	}
	if _, err := resolvePickerChoice("missing", entries); err == nil {
		t.Fatal("unknown alias should error")
	}
	for _, cancel := range []string{"", "q", "quit", "cancel"} {
		if _, err := resolvePickerChoice(cancel, entries); !errors.Is(err, errSelectionCanceled) {
			t.Fatalf("resolvePickerChoice(%q) err = %v, want errSelectionCanceled", cancel, err)
		}
	}
}

func TestPromptPickerInteractiveRetryAndCancel(t *testing.T) {
	forceEnglish(t)
	entries := []pickerAccount{{Alias: "work"}, {Alias: "work2"}, {Alias: "personal"}}
	var stderr bytes.Buffer
	got, err := promptPickerSelection(context.Background(), strings.NewReader("bad\nwor\n2\n"), entries, &stderr, true)
	if err != nil {
		t.Fatalf("interactive retry: %v", err)
	}
	if got != "work2" {
		t.Fatalf("got %q, want work2", got)
	}
	if !strings.Contains(stderr.String(), "Invalid selection") || !strings.Contains(stderr.String(), "ambiguous prefix") {
		t.Fatalf("expected retry errors in prompt output: %s", stderr.String())
	}

	if _, err := promptPickerSelection(context.Background(), strings.NewReader("q\n"), entries, &stderr, true); !errors.Is(err, errSelectionCanceled) {
		t.Fatalf("q cancel err = %v, want errSelectionCanceled", err)
	}
	if _, err := promptPickerSelection(context.Background(), strings.NewReader(""), entries, &stderr, true); !errors.Is(err, errSelectionCanceled) {
		t.Fatalf("EOF cancel err = %v, want errSelectionCanceled", err)
	}
}

func TestPromptPickerNonInteractiveBehavior(t *testing.T) {
	forceEnglish(t)
	entries := []pickerAccount{{Alias: "work"}, {Alias: "personal"}}
	var stderr bytes.Buffer
	got, err := promptPickerSelection(context.Background(), strings.NewReader("2\n"), entries, &stderr, false)
	if err != nil || got != "personal" {
		t.Fatalf("non-interactive numeric = %q, %v; want personal", got, err)
	}
	if _, err := promptPickerSelection(context.Background(), strings.NewReader("bad\n"), entries, &stderr, false); err == nil {
		t.Fatal("non-interactive invalid choice should error without retry")
	}
	if _, err := promptPickerSelection(context.Background(), strings.NewReader(""), entries, &stderr, false); err == nil {
		t.Fatal("non-interactive EOF should return an explicit error")
	}
	if _, err := promptPickerSelection(context.Background(), strings.NewReader("q\n"), entries, &stderr, false); !errors.Is(err, errSelectionCanceled) {
		t.Fatalf("non-interactive q err = %v, want errSelectionCanceled", err)
	}
}

func TestSelectAccountInteractiveLiveVsRecorded(t *testing.T) {
	forceEnglish(t)
	svc := newTestService(t)
	saveTestAccount(t, svc, "work", `{"email":"work@example.com","token":"tok-work"}`)
	saveTestAccount(t, svc, "personal", `{"email":"personal@example.com","token":"tok-personal"}`)
	writeLiveToken(t, svc, `{"email":"work@example.com","token":"tok-work"}`)
	if err := svc.Store.SetActive("personal"); err != nil {
		t.Fatalf("SetActive: %v", err)
	}
	if err := svc.Store.UpdateQuota("personal", sampleQuota(time.Now().UTC().Add(-time.Hour))); err != nil {
		t.Fatalf("UpdateQuota: %v", err)
	}

	var stderr bytes.Buffer
	got, err := selectAccountInteractiveWithSettings(
		context.Background(),
		svc,
		preferences.DefaultSettings(),
		strings.NewReader("personal\n"),
		&stderr,
	)
	if err != nil {
		t.Fatalf("select: %v", err)
	}
	if got != "personal" {
		t.Fatalf("selected %q, want personal", got)
	}
	text := stderr.String()
	if !strings.Contains(text, `Live credentials match "work"; last recorded profile was "personal".`) {
		t.Fatalf("picker should distinguish live vs recorded: %s", text)
	}
	if !strings.Contains(text, "[live") || !strings.Contains(text, "last recorded") || !strings.Contains(text, "recommended") {
		t.Fatalf("picker markers missing: %s", text)
	}
	if !strings.Contains(text, "80% remaining") {
		t.Fatalf("picker should show quota: %s", text)
	}

	// Remove live credentials: no live match, recorded profile still first.
	if err := os.Remove(svc.Keyring.TokenFile); err != nil {
		t.Fatalf("remove live token: %v", err)
	}
	stderr.Reset()
	got, err = selectAccountInteractiveWithSettings(
		context.Background(),
		svc,
		preferences.DefaultSettings(),
		strings.NewReader("1\n"),
		&stderr,
	)
	if err != nil || got != "personal" {
		t.Fatalf("no-live select = %q, %v; want personal", got, err)
	}
	text = stderr.String()
	if !strings.Contains(text, "No live credential match; showing last recorded profile.") {
		t.Fatalf("picker should warn about no live match: %s", text)
	}
	if strings.Contains(text, "[live") {
		t.Fatalf("picker must not label recorded account as live: %s", text)
	}
}

func TestOnboardingSaveCurrentNoCredentialLeak(t *testing.T) {
	forceEnglish(t)
	svc := newTestService(t)
	secret := `{"email":"me@example.com","token":"super-secret-token-value"}`
	writeLiveToken(t, svc, secret)

	var stderr bytes.Buffer
	got, err := onboardingMenu(context.Background(), svc, strings.NewReader("1\nmyalias\n"), &stderr, true)
	if err != nil {
		t.Fatalf("onboarding save current: %v", err)
	}
	if got != "myalias" {
		t.Fatalf("onboarding alias = %q, want myalias", got)
	}
	if _, err := svc.Store.GetSnapshot("myalias"); err != nil {
		t.Fatalf("saved snapshot missing: %v", err)
	}
	text := stderr.String()
	if strings.Contains(text, "super-secret-token-value") || strings.Contains(text, "fingerprint") {
		t.Fatalf("onboarding output leaked credential detail: %s", text)
	}
	if !strings.Contains(text, `Saved account "myalias".`) {
		t.Fatalf("onboarding save confirmation missing: %s", text)
	}
}

func TestOnboardingAddAnotherPromptsBeforeLogout(t *testing.T) {
	forceEnglish(t)
	svc := newTestService(t)
	secret := `{"email":"me@example.com","token":"keep-my-session"}`
	writeLiveToken(t, svc, secret)

	var stderr bytes.Buffer
	_, err := onboardingMenu(context.Background(), svc, strings.NewReader("2\nnewalias\nn\n"), &stderr, true)
	if !errors.Is(err, errSelectionCanceled) {
		t.Fatalf("declined login err = %v, want errSelectionCanceled", err)
	}
	text := stderr.String()
	if !strings.Contains(text, "sign out") {
		t.Fatalf("expected sign-out warning prompt before logout: %s", text)
	}
	if strings.Contains(text, "keep-my-session") {
		t.Fatalf("onboarding output leaked credential token: %s", text)
	}
	got, err := os.ReadFile(svc.Keyring.TokenFile)
	if err != nil || string(got) != secret {
		t.Fatalf("declined onboarding must not sign out live credentials: %q err=%v", string(got), err)
	}
	if accounts, _, err := svc.Store.List(); err != nil || len(accounts) != 0 {
		t.Fatalf("declined onboarding must not save account: %+v err=%v", accounts, err)
	}
}

func TestPrintSwitchResultStates(t *testing.T) {
	forceEnglish(t)
	var out, errBuf bytes.Buffer
	printSwitchResult(&service.SwitchResult{
		Alias: "work",
		Email: "w@example.com",
		State: "unchanged",
		Noop:  true,
		Sync:  &keyring.SyncReport{},
	}, &out, &errBuf)
	text := out.String()
	if !strings.Contains(text, "No change: already using \"work\"") || !strings.Contains(text, "State: unchanged") {
		t.Fatalf("noop output unclear: %s", text)
	}
	if strings.Contains(text, "Switched active credentials") {
		t.Fatalf("noop output must not claim switch: %s", text)
	}

	out.Reset()
	printSwitchResult(&service.SwitchResult{
		Alias: "work",
		State: "restarted",
		Sync:  &keyring.SyncReport{},
	}, &out, &errBuf)
	text = out.String()
	if !strings.Contains(text, "Switched active credentials to \"work\"") || !strings.Contains(text, "State: restarted") || !strings.Contains(text, "Server: restarted") {
		t.Fatalf("restarted state output unclear: %s", text)
	}

	out.Reset()
	printSwitchResult(&service.SwitchResult{
		Alias: "work",
		State: "reopen_required",
		Sync:  &keyring.SyncReport{},
	}, &out, &errBuf)
	if !strings.Contains(out.String(), "reopen active agy sessions") {
		t.Fatalf("reopen_required output unclear: %s", out.String())
	}

	out.Reset()
	printSwitchResult(&service.SwitchResult{
		Alias: "work",
		State: "unconfirmed",
		Sync:  &keyring.SyncReport{},
	}, &out, &errBuf)
	if !strings.Contains(out.String(), "could not be confirmed") {
		t.Fatalf("unconfirmed output unclear: %s", out.String())
	}
}

func TestSwitchBackMutuallyExclusiveWithAlias(t *testing.T) {
	forceEnglish(t)
	if err := validateSwitchTarget("work", true); err == nil {
		t.Fatal("expected --back with alias to error")
	}
	if err := validateSwitchTarget("", true); err != nil {
		t.Fatalf("--back without alias should be valid: %v", err)
	}
	if err := validateSwitchTarget("work", false); err != nil {
		t.Fatalf("alias without --back should be valid: %v", err)
	}
	err := runSwitch(context.Background(), nil, []string{"--back", "work"}, strings.NewReader(""), &bytes.Buffer{}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "--back") {
		t.Fatalf("runSwitch --back alias err = %v", err)
	}
}

func TestRestartPrecedenceHelpers(t *testing.T) {
	forceEnglish(t)
	opts, err := buildSwitchOptions(restartFlagValues{}, false, preferences.RestartAuto)
	if err != nil || !opts.RestartServer || opts.WaitRestart || opts.ForceRestart {
		t.Fatalf("auto opts = %+v err=%v", opts, err)
	}
	opts, err = buildSwitchOptions(restartFlagValues{}, false, preferences.RestartWait)
	if err != nil || !opts.RestartServer || !opts.WaitRestart {
		t.Fatalf("wait opts = %+v err=%v", opts, err)
	}
	opts, err = buildSwitchOptions(restartFlagValues{}, false, preferences.RestartNever)
	if err != nil || opts.RestartServer {
		t.Fatalf("never opts = %+v err=%v", opts, err)
	}
	opts, err = buildSwitchOptions(restartFlagValues{restart: true}, false, preferences.RestartNever)
	if err != nil || !opts.RestartServer {
		t.Fatalf("flag --restart should override never: %+v err=%v", opts, err)
	}
	opts, err = buildSwitchOptions(restartFlagValues{noRestart: true}, false, preferences.RestartWait)
	if err != nil || opts.RestartServer || opts.WaitRestart {
		t.Fatalf("flag --no-restart should override wait: %+v err=%v", opts, err)
	}
	opts, err = buildSwitchOptions(restartFlagValues{forceRestart: true}, false, preferences.RestartWait)
	if err != nil || !opts.RestartServer || !opts.ForceRestart || opts.WaitRestart {
		t.Fatalf("flag --force-restart should override wait: %+v err=%v", opts, err)
	}
	if _, err := buildSwitchOptions(restartFlagValues{noRestart: true, waitRestart: true}, false, preferences.RestartAuto); err == nil {
		t.Fatal("expected --no-restart with --wait-restart error")
	}

	t.Setenv("AGY_ACCOUNT_AUTO_RESTART", "0")
	opts, err = buildSwitchOptions(restartFlagValues{}, false, preferences.Settings{Restart: preferences.RestartAuto}.RestartMode())
	if err != nil || opts.RestartServer {
		t.Fatalf("env override should disable restart: %+v err=%v", opts, err)
	}
	opts, err = buildSwitchOptions(restartFlagValues{restart: true}, false, preferences.Settings{Restart: preferences.RestartAuto}.RestartMode())
	if err != nil || !opts.RestartServer {
		t.Fatalf("flag should override env: %+v err=%v", opts, err)
	}

	mode, noRestart, forceRestart, waitRestart, err := buildContinueRestartOptions(restartFlagValues{}, preferences.RestartWait)
	if err != nil || mode != preferences.RestartWait || noRestart || forceRestart || !waitRestart {
		t.Fatalf("continue wait = mode=%q no=%t force=%t wait=%t err=%v", mode, noRestart, forceRestart, waitRestart, err)
	}
	mode, noRestart, forceRestart, waitRestart, err = buildContinueRestartOptions(restartFlagValues{forceRestart: true}, preferences.RestartNever)
	if err != nil || mode != preferences.RestartAuto || noRestart || !forceRestart || waitRestart {
		t.Fatalf("continue force = mode=%q no=%t force=%t wait=%t err=%v", mode, noRestart, forceRestart, waitRestart, err)
	}
}

func TestResolveNextOptionsPrecedence(t *testing.T) {
	settings := preferences.Settings{Group: preferences.GroupGemini, MinQuota: 25}
	opts := resolveNextOptions(settings, "", 0, false, false, false)
	if opts.Group != "gemini" || opts.MinQuota != 25 {
		t.Fatalf("defaults from settings = %+v", opts)
	}
	opts = resolveNextOptions(settings, "3p", 0, true, true, true)
	if opts.Group != "3p" || opts.MinQuota != 0 || !opts.OnlyIfLow {
		t.Fatalf("explicit flags should override defaults = %+v", opts)
	}
	opts = resolveNextOptions(preferences.Settings{Group: preferences.GroupAll, MinQuota: 0}, "", 0, false, false, false)
	if opts.Group != "" || opts.MinQuota != 0 {
		t.Fatalf("group all should map to empty filter = %+v", opts)
	}
}

func TestRunConfigSaveLoadReset(t *testing.T) {
	forceEnglish(t)
	base := t.TempDir()
	t.Setenv("AGY_ACCOUNT_HOME", base)
	t.Setenv("AGY_ACCOUNT_AUTO_RESTART", "")

	var out, errBuf bytes.Buffer
	if err := run(context.Background(), []string{"config", "--group", "gemini", "--min-quota", "30", "--restart", "wait", "--json"}, &out, &errBuf); err != nil {
		t.Fatalf("config save: %v (stderr=%s)", err, errBuf.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatalf("config json invalid: %v\n%s", err, out.String())
	}
	if payload["group"] != "gemini" || payload["min_quota"] != float64(30) || payload["restart"] != "wait" || payload["restart_effective"] != "wait" {
		t.Fatalf("unexpected config json: %v", payload)
	}
	loaded, err := preferences.Load(base)
	if err != nil || loaded != (preferences.Settings{Group: "gemini", MinQuota: 30, Restart: "wait"}) {
		t.Fatalf("preferences.Load = %+v err=%v", loaded, err)
	}
	info, err := os.Stat(filepath.Join(base, "preferences.json"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("preferences file mode/stat: info=%v err=%v", info, err)
	}

	// Environment override is reflected in effective restart without changing saved value.
	t.Setenv("AGY_ACCOUNT_AUTO_RESTART", "0")
	out.Reset()
	if err := run(context.Background(), []string{"config", "--json"}, &out, &errBuf); err != nil {
		t.Fatalf("config show: %v", err)
	}
	payload = nil
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatalf("config show json: %v", err)
	}
	if payload["restart"] != "wait" || payload["restart_effective"] != "never" {
		t.Fatalf("expected saved wait with env override never, got %v", payload)
	}

	// Reset removes saved settings and restores built-in defaults.
	out.Reset()
	if err := run(context.Background(), []string{"config", "--reset", "--json"}, &out, &errBuf); err != nil {
		t.Fatalf("config reset: %v", err)
	}
	payload = nil
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatalf("config reset json: %v", err)
	}
	if payload["group"] != "all" || payload["min_quota"] != float64(0) || payload["restart"] != "auto" {
		t.Fatalf("reset defaults = %v", payload)
	}
	if _, err := os.Stat(filepath.Join(base, "preferences.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("preferences file should be removed after reset, err=%v", err)
	}

	// Validation and incompatible flag combinations.
	for _, args := range [][]string{
		{"config", "--group", "bogus"},
		{"config", "--min-quota", "101"},
		{"config", "--min-quota", "-1"},
		{"config", "--restart", "sometimes"},
		{"config", "--reset", "--group", "gemini"},
	} {
		if err := run(context.Background(), args, &bytes.Buffer{}, &bytes.Buffer{}); err == nil {
			t.Fatalf("run %v expected error", args)
		}
	}
}

func TestRunConfigHumanOutput(t *testing.T) {
	forceEnglish(t)
	base := t.TempDir()
	t.Setenv("AGY_ACCOUNT_HOME", base)
	t.Setenv("AGY_ACCOUNT_AUTO_RESTART", "0")
	var out, errBuf bytes.Buffer
	if err := run(context.Background(), []string{"config", "--restart", "wait"}, &out, &errBuf); err != nil {
		t.Fatalf("config human: %v", err)
	}
	text := out.String()
	if !strings.Contains(text, "Group:") || !strings.Contains(text, "Min quota:") || !strings.Contains(text, "Restart:     wait") {
		t.Fatalf("human config output incomplete: %s", text)
	}
	if !strings.Contains(text, "Effective restart: never") {
		t.Fatalf("human config output should show env override: %s", text)
	}
}

func TestRunHookLiveAndNoLiveAndQuiet(t *testing.T) {
	forceEnglish(t)
	svc := newTestService(t)
	quota := sampleQuota(time.Now().UTC().Add(-time.Hour))
	saveTestAccount(t, svc, "work", `{"email":"work@example.com","token":"tok-work"}`)
	if err := svc.Store.UpdateQuota("work", quota); err != nil {
		t.Fatalf("UpdateQuota: %v", err)
	}

	// No live credentials, but recorded active alias exists: must not claim effective.
	if err := os.Remove(svc.Keyring.TokenFile); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("remove token: %v", err)
	}
	var out bytes.Buffer
	if err := runHook(context.Background(), svc, []string{"session-start"}, strings.NewReader(""), &out); err != nil {
		t.Fatalf("runHook no-live: %v", err)
	}
	msg := extractHookMessage(t, out.Bytes())
	if strings.Contains(msg, "active profile") || strings.Contains(msg, "当前生效") {
		t.Fatalf("hook must not claim effective profile without live match: %s", msg)
	}
	if !strings.Contains(msg, "no live credential match") || !strings.Contains(msg, "last recorded profile: work") {
		t.Fatalf("hook should distinguish historical alias: %s", msg)
	}
	if !strings.Contains(msg, "cached quota") || !strings.Contains(msg, "80% remaining") {
		t.Fatalf("hook should include cached quota detail: %s", msg)
	}

	// Live match present: may claim active profile.
	writeLiveToken(t, svc, `{"email":"work@example.com","token":"tok-work"}`)
	out.Reset()
	if err := runHook(context.Background(), svc, []string{"session-start"}, strings.NewReader(""), &out); err != nil {
		t.Fatalf("runHook live: %v", err)
	}
	msg = extractHookMessage(t, out.Bytes())
	if !strings.Contains(msg, "active profile: work") || !strings.Contains(msg, "cached quota") {
		t.Fatalf("hook live message = %s", msg)
	}

	// Quiet when there are no accounts.
	emptySvc := newTestService(t)
	out.Reset()
	if err := runHook(context.Background(), emptySvc, []string{"session-start"}, strings.NewReader(""), &out); err != nil {
		t.Fatalf("runHook empty: %v", err)
	}
	if strings.TrimSpace(out.String()) != "{}" {
		t.Fatalf("hook should be quiet with no accounts, got %q", out.String())
	}

	// Quiet when no live match and no recorded active alias.
	if msg := buildHookMessage(&service.ListResult{Accounts: []service.AccountItem{{AccountMeta: store.AccountMeta{Alias: "x"}}}}, time.Now().UTC()); msg != "" {
		t.Fatalf("buildHookMessage should be quiet without live/recorded alias: %q", msg)
	}
}

func extractHookMessage(t *testing.T, data []byte) string {
	t.Helper()
	var payload struct {
		InjectSteps []struct {
			SystemMessage struct {
				SystemMessage string `json:"systemMessage"`
			} `json:"systemMessage"`
		} `json:"injectSteps"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatalf("hook output invalid json: %v\n%s", err, data)
	}
	if len(payload.InjectSteps) != 1 {
		t.Fatalf("hook payload injectSteps = %d, want 1: %s", len(payload.InjectSteps), data)
	}
	return payload.InjectSteps[0].SystemMessage.SystemMessage
}

func TestContinueRetryAndFailureReporting(t *testing.T) {
	forceEnglish(t)
	svc := newTestService(t)
	saveTestAccount(t, svc, "work", `{"email":"work@example.com","token":"tok-work"}`)
	svc.Agy = agy.NewClient("false")

	var out, errBuf bytes.Buffer
	err := runContinue(context.Background(), svc, []string{"work", "--no-restart"}, strings.NewReader(""), &out, &errBuf)
	if err == nil {
		t.Fatal("expected launch failure from false binary")
	}
	text := out.String()
	if !strings.Contains(text, `Selected account: "work"`) {
		t.Fatalf("failure output missing selected account: %s", text)
	}
	if !strings.Contains(text, "Switched active credentials to \"work\"") {
		t.Fatalf("failure output missing switch result: %s", text)
	}
	if !strings.Contains(text, "Retry:") || !strings.Contains(text, "-c") {
		t.Fatalf("failure output missing retry command: %s", text)
	}
	if strings.Contains(text, "agy-account continue") {
		t.Fatalf("retry must not suggest re-running continue: %s", text)
	}

	if got := continueRetryCommand(&service.ContinueResult{LaunchArgs: []string{"--model", "m", "-r", "conv"}}); got != "agy --model m -r conv" {
		t.Fatalf("continueRetryCommand fallback = %q", got)
	}
	if got := continueRetryCommand(&service.ContinueResult{LaunchCmd: "agy -c", LaunchArgs: []string{"-r", "x"}}); got != "agy -c" {
		t.Fatalf("continueRetryCommand should prefer LaunchCmd, got %q", got)
	}
}

func TestRunContinueDryRunUsesRestartPrefs(t *testing.T) {
	forceEnglish(t)
	svc := newTestService(t)
	saveTestAccount(t, svc, "work", `{"email":"work@example.com","token":"tok-work"}`)
	if _, err := preferences.Save(svc.Store.BaseDir, preferences.Settings{Group: preferences.GroupGemini, MinQuota: 10, Restart: preferences.RestartWait}); err != nil {
		t.Fatalf("preferences.Save: %v", err)
	}
	t.Setenv("AGY_ACCOUNT_AUTO_RESTART", "")

	var out, errBuf bytes.Buffer
	if err := runContinue(context.Background(), svc, []string{"work", "--dry-run"}, strings.NewReader(""), &out, &errBuf); err != nil {
		t.Fatalf("continue dry-run: %v", err)
	}
	text := out.String()
	if !strings.Contains(text, "[dry-run] Restart server: true") || !strings.Contains(text, "[dry-run] Restart mode: wait") {
		t.Fatalf("dry-run should reflect saved restart wait: %s", text)
	}
	if !strings.Contains(text, "[dry-run] Launch command: agy") {
		t.Fatalf("dry-run launch command missing: %s", text)
	}

	// Per-call flag overrides saved preference.
	out.Reset()
	if err := runContinue(context.Background(), svc, []string{"work", "--dry-run", "--no-restart"}, strings.NewReader(""), &out, &errBuf); err != nil {
		t.Fatalf("continue dry-run no-restart: %v", err)
	}
	if !strings.Contains(out.String(), "[dry-run] Restart server: false") || !strings.Contains(out.String(), "[dry-run] Restart mode: never") {
		t.Fatalf("flag should override saved restart: %s", out.String())
	}
}

func TestRunSwitchCanceledGracefully(t *testing.T) {
	forceEnglish(t)
	svc := newTestService(t)
	saveTestAccount(t, svc, "work", `{"email":"work@example.com","token":"tok-work"}`)
	var out, errBuf bytes.Buffer
	if err := runSwitch(context.Background(), svc, []string{"--no-restart"}, strings.NewReader("q\n"), &out, &errBuf); err != nil {
		t.Fatalf("canceled switch should exit gracefully, got %v", err)
	}
	if out.Len() != 0 {
		t.Fatalf("canceled switch should not write stdout: %q", out.String())
	}
	if !strings.Contains(errBuf.String(), "Selection canceled.") {
		t.Fatalf("expected cancel message on stderr: %s", errBuf.String())
	}
}

func TestLoginErrorAddsBackupContext(t *testing.T) {
	forceEnglish(t)
	svc := newTestService(t)
	err := loginError(errors.New("creating login recovery backup: permission denied"), svc, "")
	if err == nil || !strings.Contains(err.Error(), "backup of existing credentials failed") || !strings.Contains(err.Error(), svc.Store.BaseDir) {
		t.Fatalf("backup error missing context: %v", err)
	}
	err = loginError(errors.New("running \"agy login\": exit status 1"), svc, "/tmp/backup.enc")
	if err == nil || !strings.Contains(err.Error(), "backed up to /tmp/backup.enc") || !strings.Contains(err.Error(), "backup restore backup.enc") {
		t.Fatalf("post-backup login error missing restore hint: %v", err)
	}
}

func TestRunSwitchJSONPreservesKeysAndStdoutCleanliness(t *testing.T) {
	forceEnglish(t)
	svc := newTestService(t)
	saveTestAccount(t, svc, "alpha", `{"email":"a@example.com","token":"tok-a"}`)
	saveTestAccount(t, svc, "beta", `{"email":"b@example.com","token":"tok-b"}`)
	writeLiveToken(t, svc, `{"email":"a@example.com","token":"tok-a"}`)

	var out, errBuf bytes.Buffer
	if err := runSwitch(context.Background(), svc, []string{"beta", "--no-restart", "--json"}, strings.NewReader(""), &out, &errBuf); err != nil {
		t.Fatalf("runSwitch json: %v (stderr=%s)", err, errBuf.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatalf("switch JSON invalid: %v\n%s", err, out.String())
	}
	for _, key := range []string{"alias", "sync", "next_action"} {
		if _, ok := payload[key]; !ok {
			t.Fatalf("switch JSON missing preserved key %q: %v", key, payload)
		}
	}
	if payload["alias"] != "beta" {
		t.Fatalf("switch JSON alias = %v, want beta", payload["alias"])
	}
}

func TestRunNextDryRunUsesConfigDefaultsAndFlagOverride(t *testing.T) {
	forceEnglish(t)
	svc := newTestService(t)
	saveTestAccount(t, svc, "alpha", `{"email":"a@example.com","token":"tok-a"}`)
	saveTestAccount(t, svc, "beta", `{"email":"b@example.com","token":"tok-b"}`)
	if _, err := preferences.Save(svc.Store.BaseDir, preferences.Settings{Group: preferences.GroupGemini, MinQuota: 25, Restart: preferences.RestartAuto}); err != nil {
		t.Fatalf("preferences.Save: %v", err)
	}
	t.Setenv("AGY_ACCOUNT_AUTO_RESTART", "")

	var out, errBuf bytes.Buffer
	if err := runNext(context.Background(), svc, []string{"--dry-run", "--json"}, &out, &errBuf); err != nil {
		t.Fatalf("runNext defaults: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatalf("next JSON invalid: %v\n%s", err, out.String())
	}
	if payload["group"] != "gemini" || payload["min_quota"] != float64(25) {
		t.Fatalf("next should use saved group/min defaults: %v", payload)
	}

	out.Reset()
	if err := runNext(context.Background(), svc, []string{"--dry-run", "--json", "--group", "3p", "--min-quota", "0"}, &out, &errBuf); err != nil {
		t.Fatalf("runNext overrides: %v", err)
	}
	payload = nil
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatalf("next override JSON invalid: %v\n%s", err, out.String())
	}
	if payload["group"] != "3p" {
		t.Fatalf("per-call --group should override config: %v", payload)
	}
	if v, ok := payload["min_quota"]; ok && v != float64(0) {
		t.Fatalf("per-call --min-quota 0 should override config, got %v", v)
	}
}

func TestSignalContextProtectsCredentialOperations(t *testing.T) {
	for _, cmd := range []string{"export", "import"} {
		if shouldInstallSignalContext([]string{cmd}) {
			t.Fatalf("shouldInstallSignalContext(%q) = true, want false for interactive child/stdin", cmd)
		}
	}
	for _, cmd := range []string{"login", "continue", "resume", "switch", "next", "usage", "config", "hook", "status"} {
		if !shouldInstallSignalContext([]string{cmd}) {
			t.Fatalf("shouldInstallSignalContext(%q) = false, want true", cmd)
		}
	}
	if !shouldInstallSignalContext(nil) {
		t.Fatal("shouldInstallSignalContext(nil) should be true")
	}
	if len(notifySignals()) == 0 {
		t.Fatal("notifySignals should include at least os.Interrupt")
	}
}

func TestBackupRestoreUsefulError(t *testing.T) {
	forceEnglish(t)
	svc := newTestService(t)
	t.Setenv("AGY_ACCOUNT_AUTO_RESTART", "")
	var out, errBuf bytes.Buffer
	err := runBackup(context.Background(), svc, []string{"restore", "latest"}, &out, &errBuf)
	if err == nil || !strings.Contains(err.Error(), "no encrypted backups found") || !strings.Contains(err.Error(), "backup list") {
		t.Fatalf("empty restore error not useful: %v", err)
	}

	backupPath, err := svc.Store.BackupLive("before-switch", &keyring.LiveCredential{
		FileMirror: []byte(`{"email":"x@example.com","token":"tok-x"}`),
		FileFound:  true,
	})
	if err != nil {
		t.Fatalf("BackupLive: %v", err)
	}
	backupName := filepath.Base(backupPath)
	err = runBackup(context.Background(), svc, []string{"restore", "missing-name"}, &out, &errBuf)
	if err == nil || !strings.Contains(err.Error(), "available backups") || !strings.Contains(err.Error(), backupName) {
		t.Fatalf("missing restore error should list available backups: %v", err)
	}
}
