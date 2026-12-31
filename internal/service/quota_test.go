package service

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agy-account/internal/i18n"
	"agy-account/internal/keyring"
	"agy-account/internal/store"
)

func withTestLang(t *testing.T, lang string) {
	t.Helper()
	t.Cleanup(func() { i18n.ResetForTest() })
	t.Setenv("AGY_ACCOUNT_LANG", lang)
	i18n.ResetForTest()
}

func newQuotaTestService(t *testing.T, aliases ...string) (*Service, *store.Store) {
	t.Helper()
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
	for _, alias := range aliases {
		tok := fmt.Sprintf(`{"email":"%s@test","token":"t%s"}`, alias, alias)
		if _, err := st.Save(alias, "", "", &keyring.LiveCredential{FileMirror: []byte(tok), FileFound: true}); err != nil {
			t.Fatalf("Save %s: %v", alias, err)
		}
	}
	if len(aliases) > 0 {
		_ = st.SetActive(aliases[0])
		tok := fmt.Sprintf(`{"email":"%s@test","token":"t%s"}`, aliases[0], aliases[0])
		if err := os.WriteFile(mgr.TokenFile, []byte(tok), 0o600); err != nil {
			t.Fatalf("write live token: %v", err)
		}
	}
	return svc, st
}

func updateTestQuota(t *testing.T, st *store.Store, alias string, snap *store.QuotaSnapshot) {
	t.Helper()
	if err := st.UpdateQuota(alias, snap); err != nil {
		t.Fatalf("UpdateQuota %s: %v", alias, err)
	}
}

func TestQuotaDisplayFreshGroupsWindowsAndAge(t *testing.T) {
	withTestLang(t, "en")
	now := time.Date(2026, 12, 21, 9, 25, 0, 0, time.UTC)
	snap := &store.QuotaSnapshot{
		CheckedAt: now.Add(-5 * time.Minute),
		Buckets: []store.QuotaBucket{
			{Group: "Gemini Models", ID: "gemini-5h", Window: "5h", RemainingFraction: 0.51, ResetTime: now.Add(3*time.Hour + 41*time.Minute)},
			{Group: "Gemini Models", ID: "gemini-weekly", Window: "weekly", RemainingFraction: 0.22, ResetTime: now.Add(42 * time.Hour)},
			{Group: "Claude and GPT models", ID: "3p-5h", Window: "5h", RemainingFraction: 0, ResetTime: now.Add(3*time.Hour + 47*time.Minute)},
			{Group: "Claude and GPT models", ID: "3p-weekly", Window: "weekly", RemainingFraction: 0.5, ResetTime: now.Add(7 * 24 * time.Hour)},
		},
	}

	display := QuotaDisplay(snap, now)
	for _, want := range []string{
		"Gemini Models: 5-hour: 51% remaining (resets in 3h41m); weekly: 22% remaining (resets in 1d18h)",
		"Claude and GPT models: 5-hour: 0% remaining (resets in 3h47m); weekly: 50% remaining (resets in 7d)",
		"measured 5m ago",
	} {
		if !strings.Contains(display, want) {
			t.Fatalf("QuotaDisplay = %q, missing %q", display, want)
		}
	}
	for _, unwanted := range []string{"G:", "3P:", "5h:"} {
		if strings.Contains(display, unwanted) {
			t.Fatalf("QuotaDisplay = %q, should not contain compact label %q", display, unwanted)
		}
	}

	custom := QuotaDisplay(&store.QuotaSnapshot{
		CheckedAt: now,
		Buckets:   []store.QuotaBucket{{Group: "Workspace Pool", ID: "pool-daily", Window: "daily", RemainingFraction: 0.75}},
	}, now)
	if !strings.Contains(custom, "Workspace Pool: daily: 75% remaining") || !strings.Contains(custom, "measured <1m ago") {
		t.Fatalf("custom group display = %q", custom)
	}
}

func TestQuotaDisplayNeverCheckedLegacyAndUnknownAge(t *testing.T) {
	withTestLang(t, "en")
	now := time.Date(2026, 12, 21, 9, 25, 0, 0, time.UTC)

	if got := QuotaDisplay(nil, now); got != "never checked" {
		t.Fatalf("QuotaDisplay(nil) = %q, want never checked", got)
	}
	if got := QuotaDisplay(&store.QuotaSnapshot{}, now); got != "never checked" {
		t.Fatalf("QuotaDisplay(empty) = %q, want never checked", got)
	}

	legacy := QuotaDisplay(&store.QuotaSnapshot{
		CheckedAt: now.Add(-5 * time.Minute),
		Summary:   "G:80%",
	}, now)
	if !strings.Contains(legacy, "cached summary: G:80%") || !strings.Contains(legacy, "measured 5m ago") {
		t.Fatalf("legacy display = %q", legacy)
	}

	noData := QuotaDisplay(&store.QuotaSnapshot{CheckedAt: now.Add(-2 * time.Minute)}, now)
	if !strings.Contains(noData, "no quota data") || !strings.Contains(noData, "measured 2m ago") {
		t.Fatalf("no-data display = %q", noData)
	}

	unknownAge := QuotaDisplay(&store.QuotaSnapshot{
		Buckets: []store.QuotaBucket{{Group: "Gemini Models", ID: "gemini-5h", Window: "5h", RemainingFraction: 0.9}},
	}, now)
	if !strings.Contains(unknownAge, "stale (measurement time unknown)") {
		t.Fatalf("unknown-age display = %q", unknownAge)
	}
}

func TestQuotaDisplayEstimatedResetAndStaleAreDistinct(t *testing.T) {
	withTestLang(t, "en")
	now := time.Date(2026, 12, 21, 9, 25, 0, 0, time.UTC)

	inferred := QuotaDisplay(&store.QuotaSnapshot{
		CheckedAt: now.Add(-2 * time.Minute),
		Buckets: []store.QuotaBucket{{
			Group: "Claude and GPT models", ID: "3p-5h", Window: "5h",
			RemainingFraction: 0, RemainingPercent: 0, ResetTime: now.Add(-10 * time.Minute),
		}},
	}, now)
	if !strings.Contains(inferred, "reset passed (was 0%); est. 100% unverified") {
		t.Fatalf("inferred reset display = %q", inferred)
	}
	if strings.Contains(inferred, "100% remaining") {
		t.Fatalf("inferred reset must not be shown as measured 100%%: %q", inferred)
	}
	if !strings.Contains(inferred, "measured 2m ago") {
		t.Fatalf("inferred reset display missing cache age: %q", inferred)
	}

	measuredFull := QuotaDisplay(&store.QuotaSnapshot{
		CheckedAt: now.Add(-2 * time.Minute),
		Buckets: []store.QuotaBucket{{
			Group: "Gemini Models", ID: "gemini-5h", Window: "5h",
			RemainingFraction: 1, RemainingPercent: 100, ResetTime: now.Add(-10 * time.Minute),
		}},
	}, now)
	if !strings.Contains(measuredFull, "5-hour: 100% remaining") || strings.Contains(measuredFull, "est.") {
		t.Fatalf("measured 100%% display = %q", measuredFull)
	}

	stale := QuotaDisplay(&store.QuotaSnapshot{
		CheckedAt: now.Add(-2 * time.Hour),
		Buckets: []store.QuotaBucket{{
			Group: "Gemini Models", ID: "gemini-5h", Window: "5h",
			RemainingFraction: 0.9, RemainingPercent: 90, ResetTime: now.Add(2 * time.Hour),
		}},
	}, now)
	if !strings.Contains(stale, "stale (measured 2h ago)") || !strings.Contains(stale, "90% remaining") {
		t.Fatalf("stale display = %q", stale)
	}
}

func TestQuotaDisplayChinese(t *testing.T) {
	withTestLang(t, "zh")
	now := time.Date(2026, 12, 21, 9, 25, 0, 0, time.UTC)
	snap := &store.QuotaSnapshot{
		CheckedAt: now.Add(-5 * time.Minute),
		Buckets: []store.QuotaBucket{
			{Group: "Gemini Models", ID: "gemini-5h", Window: "5h", RemainingFraction: 0.51, ResetTime: now.Add(3*time.Hour + 41*time.Minute)},
			{Group: "Gemini Models", ID: "gemini-weekly", Window: "weekly", RemainingFraction: 0.22, ResetTime: now.Add(42 * time.Hour)},
			{Group: "Claude and GPT models", ID: "3p-5h", Window: "5h", RemainingFraction: 0, ResetTime: now.Add(-10 * time.Minute)},
		},
	}
	display := QuotaDisplay(snap, now)
	for _, want := range []string{
		"Gemini Models",
		"5 小时",
		"每周",
		"剩余 51%（3h41m 后重置）",
		"Claude and GPT models",
		"已过重置时间（原 0%），估算 100%（未验证）",
		"5m 前测量",
	} {
		if !strings.Contains(display, want) {
			t.Fatalf("QuotaDisplay(zh) = %q, missing %q", display, want)
		}
	}
	if strings.Contains(display, "100% remaining") {
		t.Fatalf("Chinese display should not show inferred 100%% as measured: %q", display)
	}
	if got := QuotaDisplay(nil, now); got != "尚未检查" {
		t.Fatalf("QuotaDisplay(nil, zh) = %q, want 尚未检查", got)
	}
	stale := QuotaDisplay(&store.QuotaSnapshot{
		CheckedAt: now.Add(-2 * time.Hour),
		Buckets:   []store.QuotaBucket{{Group: "Gemini Models", ID: "gemini-5h", Window: "5h", RemainingFraction: 0.9}},
	}, now)
	if !strings.Contains(stale, "已过期（2h 前测量）") {
		t.Fatalf("stale Chinese display = %q", stale)
	}
}

func TestFormatQuotaSummaryBackwardCompatibleShape(t *testing.T) {
	now := time.Date(2026, 12, 21, 9, 25, 0, 0, time.UTC)
	sampleJSON := `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","buckets":[{"id":"gemini-weekly","window":"weekly","remaining_fraction":0.22,"reset_time":"2026-12-22T03:59:58Z"},{"id":"gemini-5h","window":"5h","remaining_fraction":0.51,"reset_time":"2026-12-21T13:25:44Z"}]},{"name":"Claude and GPT models","buckets":[{"id":"3p-weekly","window":"weekly","remaining_fraction":0.5,"reset_time":"2026-12-28T08:12:11Z"},{"id":"3p-5h","window":"5h","remaining_fraction":0,"reset_time":"2026-12-21T13:12:11Z"}]}]}}}`
	q, err := ParseQuotaOutput(sampleJSON, now)
	if err != nil {
		t.Fatalf("ParseQuotaOutput: %v", err)
	}
	if q.Summary != "G:51%/22% 3P:0%(3h47m)/50%" {
		t.Fatalf("summary shape changed: %q", q.Summary)
	}
	if got := FormatQuotaSummary(q, now); got != q.Summary {
		t.Fatalf("FormatQuotaSummary = %q, want %q", got, q.Summary)
	}
}

func TestEvaluateQuotaFreshnessStates(t *testing.T) {
	now := time.Date(2026, 12, 21, 9, 25, 0, 0, time.UTC)

	measured := evaluateQuota(&store.QuotaSnapshot{
		CheckedAt: now.Add(-5 * time.Minute),
		Buckets: []store.QuotaBucket{{
			Group: "Gemini Models", ID: "gemini-5h", Window: "5h",
			RemainingFraction: 0.4, ResetTime: now.Add(2 * time.Hour),
		}},
	}, "gemini", now)
	if !measured.Known || !measured.verified() || measured.Stale || measured.Estimated {
		t.Fatalf("fresh measured evaluation = %+v", measured)
	}
	if measured.Score != 0.4 || !measured.HasAge || measured.Age != 5*time.Minute {
		t.Fatalf("fresh measured score/age = %+v", measured)
	}

	estimated := evaluateQuota(&store.QuotaSnapshot{
		CheckedAt: now.Add(-2 * time.Minute),
		Buckets: []store.QuotaBucket{{
			Group: "Claude and GPT models", ID: "3p-5h", Window: "5h",
			RemainingFraction: 0, ResetTime: now.Add(-1 * time.Minute),
		}},
	}, "3p", now)
	if !estimated.Known || !estimated.Estimated || estimated.Stale || estimated.verified() {
		t.Fatalf("estimated evaluation = %+v", estimated)
	}
	if estimated.Score != 1.0 || estimated.Exhausted {
		t.Fatalf("estimated score = %+v", estimated)
	}
	score, known, exhausted, _ := EffectiveQuotaScore(&store.QuotaSnapshot{
		CheckedAt: now.Add(-2 * time.Minute),
		Buckets: []store.QuotaBucket{{
			Group: "Claude and GPT models", ID: "3p-5h", Window: "5h",
			RemainingFraction: 0, ResetTime: now.Add(-1 * time.Minute),
		}},
	}, "3p", now)
	if !known || exhausted || score != 1.0 {
		t.Fatalf("EffectiveQuotaScore reset behavior changed: score=%v known=%t exhausted=%t", score, known, exhausted)
	}

	stale := evaluateQuota(&store.QuotaSnapshot{
		CheckedAt: now.Add(-2 * time.Hour),
		Buckets: []store.QuotaBucket{{
			Group: "Gemini Models", ID: "gemini-5h", Window: "5h",
			RemainingFraction: 0.9, ResetTime: now.Add(2 * time.Hour),
		}},
	}, "gemini", now)
	if !stale.Known || !stale.Stale || stale.Estimated || stale.verified() {
		t.Fatalf("stale evaluation = %+v", stale)
	}
	if stale.Age != 2*time.Hour {
		t.Fatalf("stale age = %v, want 2h", stale.Age)
	}

	unknownAge := evaluateQuota(&store.QuotaSnapshot{
		Buckets: []store.QuotaBucket{{
			Group: "Gemini Models", ID: "gemini-5h", Window: "5h", RemainingFraction: 0.9,
		}},
	}, "gemini", now)
	if !unknownAge.Stale || unknownAge.HasAge || unknownAge.verified() {
		t.Fatalf("unknown-age evaluation = %+v", unknownAge)
	}
}

func TestSelectNextStaleCurrentDoesNotSkipSilently(t *testing.T) {
	withTestLang(t, "en")
	svc, st := newQuotaTestService(t, "a", "b")
	now := time.Now().UTC()
	future := now.Add(3 * time.Hour)

	updateTestQuota(t, st, "a", &store.QuotaSnapshot{
		CheckedAt: now.Add(-3 * time.Hour),
		Buckets: []store.QuotaBucket{{
			Group: "Gemini Models", ID: "gemini-5h", Window: "5h",
			RemainingFraction: 0.95, RemainingPercent: 95, ResetTime: future,
		}},
	})
	updateTestQuota(t, st, "b", &store.QuotaSnapshot{
		CheckedAt: now,
		Buckets: []store.QuotaBucket{{
			Group: "Gemini Models", ID: "gemini-5h", Window: "5h",
			RemainingFraction: 0.6, RemainingPercent: 60, ResetTime: future,
		}},
	})

	res, err := svc.SelectNext(context.Background(), NextOptions{Group: "gemini", MinQuota: 20, OnlyIfLow: true})
	if err != nil {
		t.Fatalf("SelectNext: %v", err)
	}
	if res.Skipped || res.Selected == nil || res.Selected.Alias != "b" {
		t.Fatalf("stale current must not trigger skip; got %+v", res)
	}
	for _, want := range []string{"stale", `current "a" unverified`, "Gemini Models", "60% remaining", "excluded"} {
		if !strings.Contains(res.Reason, want) {
			t.Fatalf("reason = %q, missing %q", res.Reason, want)
		}
	}
	var staleCand, freshCand *NextCandidate
	for i := range res.Candidates {
		switch res.Candidates[i].Alias {
		case "a":
			staleCand = &res.Candidates[i]
		case "b":
			freshCand = &res.Candidates[i]
		}
	}
	if staleCand == nil || staleCand.QuotaFreshness != quotaFreshnessStale || !staleCand.BelowThreshold {
		t.Fatalf("stale candidate = %+v", staleCand)
	}
	if !strings.Contains(staleCand.QuotaDisplay, "stale (measured 3h ago)") {
		t.Fatalf("stale candidate display = %q", staleCand.QuotaDisplay)
	}
	if freshCand == nil || freshCand.QuotaFreshness != quotaFreshnessMeasured || freshCand.BelowThreshold {
		t.Fatalf("fresh candidate = %+v", freshCand)
	}
}

func TestSelectNextEstimatedResetCurrentDoesNotSkipSilently(t *testing.T) {
	withTestLang(t, "en")
	svc, st := newQuotaTestService(t, "a", "b")
	now := time.Now().UTC()
	future := now.Add(3 * time.Hour)

	updateTestQuota(t, st, "a", &store.QuotaSnapshot{
		CheckedAt: now.Add(-2 * time.Minute),
		Buckets: []store.QuotaBucket{{
			Group: "Claude and GPT models", ID: "3p-5h", Window: "5h",
			RemainingFraction: 0, RemainingPercent: 0, ResetTime: now.Add(-10 * time.Minute),
		}},
	})
	updateTestQuota(t, st, "b", &store.QuotaSnapshot{
		CheckedAt: now,
		Buckets: []store.QuotaBucket{{
			Group: "Claude and GPT models", ID: "3p-5h", Window: "5h",
			RemainingFraction: 0.6, RemainingPercent: 60, ResetTime: future,
		}},
	})

	res, err := svc.SelectNext(context.Background(), NextOptions{Group: "3p", MinQuota: 20, OnlyIfLow: true})
	if err != nil {
		t.Fatalf("SelectNext: %v", err)
	}
	if res.Skipped || res.Selected == nil || res.Selected.Alias != "b" {
		t.Fatalf("estimated reset current must not trigger skip; got %+v", res)
	}
	if !strings.Contains(res.Reason, "estimated reset") || !strings.Contains(res.Reason, "est. 100% unverified") {
		t.Fatalf("reason = %q, missing estimated-reset disclosure", res.Reason)
	}
	var estimatedCand *NextCandidate
	for i := range res.Candidates {
		if res.Candidates[i].Alias == "a" {
			estimatedCand = &res.Candidates[i]
		}
	}
	if estimatedCand == nil || estimatedCand.QuotaFreshness != quotaFreshnessEstimated || !estimatedCand.BelowThreshold {
		t.Fatalf("estimated candidate = %+v", estimatedCand)
	}
}

func TestSelectNextFreshMeasuredCurrentStillSkips(t *testing.T) {
	withTestLang(t, "en")
	svc, st := newQuotaTestService(t, "a", "b")
	now := time.Now().UTC()
	future := now.Add(3 * time.Hour)

	updateTestQuota(t, st, "a", &store.QuotaSnapshot{
		CheckedAt: now,
		Buckets: []store.QuotaBucket{{
			Group: "Gemini Models", ID: "gemini-5h", Window: "5h",
			RemainingFraction: 0.8, RemainingPercent: 80, ResetTime: future,
		}},
	})
	updateTestQuota(t, st, "b", &store.QuotaSnapshot{
		CheckedAt: now,
		Buckets: []store.QuotaBucket{{
			Group: "Gemini Models", ID: "gemini-5h", Window: "5h",
			RemainingFraction: 0.3, RemainingPercent: 30, ResetTime: future,
		}},
	})

	res, err := svc.SelectNext(context.Background(), NextOptions{Group: "gemini", MinQuota: 20, OnlyIfLow: true})
	if err != nil {
		t.Fatalf("SelectNext: %v", err)
	}
	if !res.Skipped || res.Selected == nil || res.Selected.Alias != "a" {
		t.Fatalf("fresh current meeting threshold should skip; got %+v", res)
	}
	if !strings.Contains(res.Reason, "switch skipped") || !strings.Contains(res.Reason, "measured") {
		t.Fatalf("skip reason = %q", res.Reason)
	}
}

func TestSelectNextPrefersFreshMeasurementAndExcludesUnverified(t *testing.T) {
	withTestLang(t, "en")
	svc, st := newQuotaTestService(t, "a", "b", "c", "d")
	now := time.Now().UTC()
	future := now.Add(3 * time.Hour)

	updateTestQuota(t, st, "a", &store.QuotaSnapshot{
		CheckedAt: now,
		Buckets: []store.QuotaBucket{{
			Group: "Gemini Models", ID: "gemini-5h", Window: "5h",
			RemainingFraction: 0.8, RemainingPercent: 80, ResetTime: future,
		}},
	})
	updateTestQuota(t, st, "b", &store.QuotaSnapshot{
		CheckedAt: now.Add(-3 * time.Hour),
		Buckets: []store.QuotaBucket{{
			Group: "Gemini Models", ID: "gemini-5h", Window: "5h",
			RemainingFraction: 0.95, RemainingPercent: 95, ResetTime: future,
		}},
	})
	updateTestQuota(t, st, "c", &store.QuotaSnapshot{
		CheckedAt: now,
		Buckets: []store.QuotaBucket{{
			Group: "Gemini Models", ID: "gemini-5h", Window: "5h",
			RemainingFraction: 0.6, RemainingPercent: 60, ResetTime: future,
		}},
	})
	updateTestQuota(t, st, "d", &store.QuotaSnapshot{
		CheckedAt: now,
		Buckets: []store.QuotaBucket{{
			Group: "Gemini Models", ID: "gemini-5h", Window: "5h",
			RemainingFraction: 0.99, RemainingPercent: 99, ResetTime: future,
		}},
	})
	_, _ = svc.SetDisabled("d", true)

	// With no threshold, freshness still outranks an older higher cached score.
	res, err := svc.SelectNext(context.Background(), NextOptions{Group: "gemini"})
	if err != nil {
		t.Fatalf("SelectNext: %v", err)
	}
	if res.Selected == nil || res.Selected.Alias != "c" {
		t.Fatalf("SelectNext should prefer fresh measured c over stale b; got %+v", res.Selected)
	}
	for _, want := range []string{"60% remaining", "measured", "1 disabled", "1 unverified/stale"} {
		if !strings.Contains(res.Reason, want) {
			t.Fatalf("reason = %q, missing %q", res.Reason, want)
		}
	}

	// With a threshold, stale 95% must not pass; fresh 40% is below threshold but verified and wins.
	updateTestQuota(t, st, "c", &store.QuotaSnapshot{
		CheckedAt: now,
		Buckets: []store.QuotaBucket{{
			Group: "Gemini Models", ID: "gemini-5h", Window: "5h",
			RemainingFraction: 0.4, RemainingPercent: 40, ResetTime: future,
		}},
	})
	res, err = svc.SelectNext(context.Background(), NextOptions{Group: "gemini", MinQuota: 50})
	if err != nil {
		t.Fatalf("SelectNext threshold: %v", err)
	}
	if res.Selected == nil || res.Selected.Alias != "c" {
		t.Fatalf("threshold selection should prefer verified c over stale b; got %+v", res.Selected)
	}
	for _, want := range []string{"50% threshold", "40%", "unverified/stale", "1 disabled"} {
		if !strings.Contains(res.Reason, want) {
			t.Fatalf("threshold reason = %q, missing %q", res.Reason, want)
		}
	}
}

func TestSelectNextUncheckedCurrentIsDisclosed(t *testing.T) {
	withTestLang(t, "en")
	svc, st := newQuotaTestService(t, "a", "b")
	now := time.Now().UTC()
	updateTestQuota(t, st, "b", &store.QuotaSnapshot{
		CheckedAt: now,
		Buckets: []store.QuotaBucket{{
			Group: "Gemini Models", ID: "gemini-5h", Window: "5h",
			RemainingFraction: 0.6, RemainingPercent: 60, ResetTime: now.Add(2 * time.Hour),
		}},
	})

	res, err := svc.SelectNext(context.Background(), NextOptions{Group: "gemini", MinQuota: 20, OnlyIfLow: true})
	if err != nil {
		t.Fatalf("SelectNext: %v", err)
	}
	if res.Skipped || res.Selected == nil || res.Selected.Alias != "b" {
		t.Fatalf("unchecked current must not trigger skip; got %+v", res)
	}
	if !strings.Contains(res.Reason, `current "a" unverified (unchecked)`) {
		t.Fatalf("reason = %q, missing unchecked current disclosure", res.Reason)
	}
}
