package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agy-account/internal/i18n"
	"agy-account/internal/keyring"
	"agy-account/internal/preferences"
	"agy-account/internal/service"
	"agy-account/internal/store"
)

type stubBackend struct {
	secret []byte
}

func (s *stubBackend) Name() string    { return "stub" }
func (s *stubBackend) Available() bool { return true }
func (s *stubBackend) Get(_ context.Context, _, _ string) ([]byte, error) {
	if len(s.secret) == 0 {
		return nil, keyring.ErrNotFound
	}
	return append([]byte(nil), s.secret...), nil
}
func (s *stubBackend) Set(_ context.Context, _, _ string, secret []byte) error {
	s.secret = append([]byte(nil), secret...)
	return nil
}
func (s *stubBackend) Delete(_ context.Context, _, _ string) error {
	s.secret = nil
	return nil
}

func TestMCPServeRoundTrip(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "store"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	backend := &stubBackend{
		secret: []byte(`{"email":"work@corp.test","token":"t-work"}`),
	}
	svc := &service.Service{
		Store: st,
		Keyring: &keyring.Manager{
			Backend:   backend,
			Service:   keyring.DefaultService,
			Account:   keyring.DefaultAccount,
			TokenFile: filepath.Join(dir, "token"),
		},
	}

	srv := NewServer(svc, "0.1.0-test")

	requests := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"account_save","arguments":{"alias":"work","note":"team"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"account_list","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"account_switch","arguments":{"alias":"work"}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"account_next","arguments":{"apply":false,"min_quota":10}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"account_edit","arguments":{"alias":"work","priority":5,"note":"updated"}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"account_stats","arguments":{"days":7}}}`,
		`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"account_doctor","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"account_backups","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"account_remove","arguments":{"alias":"work"}}}`,
	}, "\n") + "\n"

	var out bytes.Buffer
	if err := srv.Serve(context.Background(), strings.NewReader(requests), &out); err != nil {
		t.Fatalf("Serve: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 11 {
		t.Fatalf("got %d responses, want 11:\n%s", len(lines), out.String())
	}

	for i, line := range lines {
		var resp rpcResponse
		if err := json.Unmarshal([]byte(line), &resp); err != nil {
			t.Fatalf("line %d invalid JSON: %v", i, err)
		}
		if resp.Error != nil {
			t.Fatalf("line %d unexpected rpc error: %+v", i, resp.Error)
		}
	}

	if !strings.Contains(lines[3], `work@corp.test`) {
		t.Fatalf("expected account_list to include saved email, got: %s", lines[3])
	}
	for _, want := range []string{
		i18n.T("Actual live account", "实际生效账号"),
		i18n.T("Last-recorded active alias", "上次记录的活动别名"),
	} {
		if !strings.Contains(lines[3], want) {
			t.Fatalf("expected account_list summary to include %q, got: %s", want, lines[3])
		}
	}
	if !strings.Contains(lines[4], i18n.T("Credentials:", "凭据：")) {
		t.Fatalf("expected account_switch summary to report credential state, got: %s", lines[4])
	}
	if !strings.Contains(lines[5], i18n.T("Current account", "当前账号")) {
		t.Fatalf("expected account_next summary to include current account context, got: %s", lines[5])
	}

	optsDefault := buildMCPSwitchOptions(nil, false, false)
	if !optsDefault.DeferRestart || optsDefault.ForceRestart {
		t.Fatalf("expected nil restart_server to default to DeferRestart=true, got %+v", optsDefault)
	}
	f := false
	optsOff := buildMCPSwitchOptions(&f, false, true)
	if optsOff.DeferRestart || optsOff.RestartServer || !optsOff.Strict {
		t.Fatalf("expected restart_server=false with strict=true, got %+v", optsOff)
	}
	optsForce := buildMCPSwitchOptions(&f, true, false)
	if !optsForce.RestartServer || !optsForce.ForceRestart {
		t.Fatalf("expected force_restart=true to enable synchronous force restart, got %+v", optsForce)
	}
}

func TestResolveSwitchTargetBackMutualExclusion(t *testing.T) {
	t.Parallel()

	if alias, err := resolveSwitchTarget("  work  ", false); err != nil || alias != "work" {
		t.Fatalf("resolveSwitchTarget(alias) = %q, %v; want work, nil", alias, err)
	}
	if alias, err := resolveSwitchTarget("", true); err != nil || alias != "" {
		t.Fatalf("resolveSwitchTarget(back) = %q, %v; want empty alias, nil", alias, err)
	}
	if _, err := resolveSwitchTarget("work", true); err == nil {
		t.Fatal("expected alias+back to be rejected as mutually exclusive")
	}
	if _, err := resolveSwitchTarget("", false); err == nil {
		t.Fatal("expected empty alias without back to be rejected")
	}
}

func TestAccountSwitchBackValidationAndSchema(t *testing.T) {
	t.Parallel()

	srv := NewServer(&service.Service{}, "test")

	for name, raw := range map[string]string{
		"alias and back": `{"alias":"work","back":true}`,
		"missing target": `{}`,
	} {
		res := srv.dispatchTool(context.Background(), "account_switch", json.RawMessage(raw))
		if !res.IsError {
			t.Fatalf("%s: expected error result, got %+v", name, res)
		}
	}

	var switchDef *toolDefinition
	for _, def := range srv.toolDefinitions() {
		if def.Name == "account_switch" {
			d := def
			switchDef = &d
			break
		}
	}
	if switchDef == nil {
		t.Fatal("account_switch definition missing")
	}
	props, ok := switchDef.InputSchema["properties"].(map[string]any)
	if !ok {
		t.Fatalf("account_switch properties type = %T", switchDef.InputSchema["properties"])
	}
	if _, ok := props["back"]; !ok {
		t.Fatal("account_switch schema missing back option")
	}
	if _, ok := props["alias"]; !ok {
		t.Fatal("account_switch schema missing alias option")
	}
	if req, ok := switchDef.InputSchema["required"].([]string); ok {
		for _, field := range req {
			if field == "alias" {
				t.Fatal("account_switch schema must not require alias when back is supported")
			}
		}
	}
}

func TestBuildMCPSwitchOptionsRestartModes(t *testing.T) {
	t.Parallel()

	tr := true
	fa := false

	if opts := buildMCPSwitchOptionsForMode(nil, false, false, preferences.RestartAuto); !opts.DeferRestart || opts.RestartServer || opts.ForceRestart {
		t.Fatalf("auto mode should defer restart, got %+v", opts)
	}
	if opts := buildMCPSwitchOptionsForMode(nil, false, false, preferences.RestartWait); !opts.DeferRestart || opts.RestartServer || opts.ForceRestart {
		t.Fatalf("wait mode in MCP should defer restart, got %+v", opts)
	}
	if opts := buildMCPSwitchOptionsForMode(nil, false, false, preferences.RestartNever); opts.DeferRestart || opts.RestartServer || opts.ForceRestart {
		t.Fatalf("never mode should skip restart, got %+v", opts)
	}
	if opts := buildMCPSwitchOptionsForMode(&tr, false, false, preferences.RestartNever); !opts.DeferRestart || opts.RestartServer {
		t.Fatalf("explicit restart_server=true should override never mode via deferred restart, got %+v", opts)
	}
	if opts := buildMCPSwitchOptionsForMode(&fa, false, true, preferences.RestartAuto); opts.DeferRestart || opts.RestartServer || !opts.Strict {
		t.Fatalf("explicit restart_server=false should override auto mode, got %+v", opts)
	}
	if opts := buildMCPSwitchOptionsForMode(&fa, true, false, preferences.RestartNever); !opts.RestartServer || !opts.ForceRestart {
		t.Fatalf("force_restart should remain a synchronous forced restart, got %+v", opts)
	}
}

func TestBuildMCPNextOptionsPreferenceFallbackAndExplicitOverride(t *testing.T) {
	t.Parallel()

	prefs := preferences.Settings{Group: "gemini", MinQuota: 15}
	got := buildMCPNextOptions(nil, nil, true, prefs)
	if got.Group != "gemini" || got.MinQuota != 15 || !got.OnlyIfLow {
		t.Fatalf("expected preference defaults, got %+v", got)
	}

	emptyGroup := ""
	zeroMin := 0
	got = buildMCPNextOptions(&emptyGroup, &zeroMin, false, prefs)
	if got.Group != "" || got.MinQuota != 0 || got.OnlyIfLow {
		t.Fatalf("expected explicit empty group and zero min_quota to win, got %+v", got)
	}

	group := "3p"
	minQuota := 40
	got = buildMCPNextOptions(&group, &minQuota, false, prefs)
	if got.Group != "3p" || got.MinQuota != 40 {
		t.Fatalf("expected explicit values to win, got %+v", got)
	}
}

func TestSummarizeListResultActualVsRecordedAndQuota(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 21, 9, 25, 0, 0, time.UTC)
	q := &store.QuotaSnapshot{
		CheckedAt: now.Add(-2 * time.Hour),
		Summary:   "G:50%",
		Buckets: []store.QuotaBucket{{
			Group:             "Gemini Models",
			ID:                "gemini-5h",
			Window:            "5h",
			RemainingFraction: 0.5,
			RemainingPercent:  50,
			ResetTime:         now.Add(time.Hour),
		}},
	}
	res := &service.ListResult{
		ActiveAlias:     "work",
		LiveMatchAlias:  "personal",
		LiveFingerprint: "fp-personal",
		Accounts: []service.AccountItem{
			{AccountMeta: store.AccountMeta{Alias: "work", Email: "work@test"}},
			{AccountMeta: store.AccountMeta{Alias: "personal", Email: "personal@test", Quota: q}, LiveMatch: true},
		},
	}
	summary := summarizeListResult(res, now)
	for _, want := range []string{
		i18n.T("Actual live account", "实际生效账号"),
		i18n.T("Last-recorded active alias", "上次记录的活动别名"),
		"personal",
		"personal@test",
		"work",
	} {
		if !strings.Contains(summary, want) {
			t.Fatalf("summary missing %q:\n%s", want, summary)
		}
	}
	if display := service.QuotaDisplay(q, now); display != "" && !strings.Contains(summary, display) {
		t.Fatalf("summary missing quota display %q:\n%s", display, summary)
	}
}

func TestSummarizeStatusResultActualVsRecorded(t *testing.T) {
	t.Parallel()

	res := &service.StatusResult{
		ActiveAlias:     "work",
		LiveMatchAlias:  "personal",
		LiveEmail:       "personal@test",
		LiveFingerprint: "fp-personal",
		KeyringBackend:  "stub",
	}
	summary := summarizeStatusResult(res)
	for _, want := range []string{
		i18n.T("Actual live account", "实际生效账号"),
		i18n.T("Last-recorded active alias", "上次记录的活动别名"),
		"personal",
		"personal@test",
		"work",
	} {
		if !strings.Contains(summary, want) {
			t.Fatalf("summary missing %q:\n%s", want, summary)
		}
	}
}

func TestSummarizeSwitchResultStates(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		state     string
		noop      bool
		pid       int
		wantEn    string
		wantZh    string
		retryHint bool
	}{
		{"unchanged", "unchanged", true, 0, "Credentials: unchanged", "凭据：未变更", false},
		{"written", "credentials_written", false, 0, "Credentials: written", "凭据：已写入", false},
		{"pending", "restart_scheduled", false, 43210, "Server restart: pending", "后台服务重启：等待中", false},
		{"verified", "restarted", false, 0, "Server restart: verified", "后台服务重启：已确认", false},
		{"reopen", "reopen_required", false, 0, "Server restart: not pending", "后台服务重启：未排期", false},
		{"unconfirmed", "unconfirmed", false, 0, "Account activation is unconfirmed", "账号生效状态尚未确认", false},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			res := &service.SwitchResult{
				Alias:            "work",
				State:            tc.state,
				Noop:             tc.noop,
				ServerRestartPID: tc.pid,
			}
			summary := summarizeSwitchResult(res)
			want := i18n.T(tc.wantEn, tc.wantZh)
			if !strings.Contains(summary, want) {
				t.Fatalf("summary missing %q:\n%s", want, summary)
			}
			if tc.retryHint && !strings.Contains(summary, i18n.T("retry", "重试")) {
				t.Fatalf("unconfirmed summary should include retry suggestion:\n%s", summary)
			}
		})
	}
}

func TestSummarizeQuotaUsageUsesQuotaDisplay(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 21, 9, 25, 0, 0, time.UTC)
	q := &store.QuotaSnapshot{
		CheckedAt: now.Add(-30 * time.Minute),
		Summary:   "G:80%",
		Buckets: []store.QuotaBucket{{
			Group:             "Gemini Models",
			ID:                "gemini-5h",
			Window:            "5h",
			RemainingFraction: 0.8,
			RemainingPercent:  80,
			ResetTime:         now.Add(2 * time.Hour),
		}},
	}
	summary := summarizeQuotaUsage("work", q, now)
	if !strings.Contains(summary, "work") {
		t.Fatalf("usage summary missing owner: %s", summary)
	}
	if display := service.QuotaDisplay(q, now); display != "" && !strings.Contains(summary, display) {
		t.Fatalf("usage summary missing quota display %q:\n%s", display, summary)
	}
}

func TestSummarizeNextResultIncludesQuotaAndSwitchState(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 21, 9, 25, 0, 0, time.UTC)
	q := &store.QuotaSnapshot{
		CheckedAt: now.Add(-time.Hour),
		Summary:   "G:50%",
		Buckets: []store.QuotaBucket{{
			Group:             "Gemini Models",
			ID:                "gemini-5h",
			Window:            "5h",
			RemainingFraction: 0.5,
			RemainingPercent:  50,
			ResetTime:         now.Add(time.Hour),
		}},
	}
	res := &service.NextResult{
		CurrentAlias: "work",
		Selected:     &service.NextCandidate{Alias: "personal", QuotaSummary: "G:50%"},
		Reason:       "highest available quota",
		Candidates: []service.NextCandidate{
			{Alias: "work", CurrentlyActive: true, QuotaSummary: "G:10%"},
			{Alias: "personal", QuotaSummary: "G:50%"},
		},
		Switch: &service.SwitchResult{
			Alias:                  "personal",
			State:                  "restart_scheduled",
			ServerRestartScheduled: true,
			ServerRestartPID:       12345,
		},
	}
	summary := summarizeNextResult(res, map[string]*store.QuotaSnapshot{"personal": q}, now)
	for _, want := range []string{
		"personal",
		"highest available quota",
		i18n.T("Server restart: pending", "后台服务重启：等待中"),
		i18n.T("Credentials: written", "凭据：已写入"),
	} {
		if !strings.Contains(summary, want) {
			t.Fatalf("next summary missing %q:\n%s", want, summary)
		}
	}
	if display := service.QuotaDisplay(q, now); display != "" && !strings.Contains(summary, display) {
		t.Fatalf("next summary missing quota display %q:\n%s", display, summary)
	}
}

func TestJSONResultWithSummaryPreservesStructuredResult(t *testing.T) {
	t.Parallel()

	res := jsonResultWithSummary(map[string]any{"active_alias": "work"}, "human summary")
	if len(res.Content) != 2 {
		t.Fatalf("content blocks = %d, want 2", len(res.Content))
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(res.Content[0].Text), &decoded); err != nil {
		t.Fatalf("first content block is not JSON: %v", err)
	}
	if decoded["active_alias"] != "work" {
		t.Fatalf("structured result changed: %+v", decoded)
	}
	if res.Content[1].Text != "human summary" {
		t.Fatalf("summary block = %q", res.Content[1].Text)
	}
}
