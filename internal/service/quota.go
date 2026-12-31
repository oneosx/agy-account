package service

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"agy-account/internal/i18n"
	"agy-account/internal/store"
)

type agyUsageResponse struct {
	Status   string `json:"status"`
	Response string `json:"response"`
	Command  struct {
		Name string `json:"name"`
		Data struct {
			Groups []struct {
				Name    string `json:"name"`
				Buckets []struct {
					ID                string  `json:"id"`
					Name              string  `json:"name"`
					Window            string  `json:"window"`
					RemainingFraction float64 `json:"remaining_fraction"`
					ResetTime         string  `json:"reset_time"`
				} `json:"buckets"`
			} `json:"groups"`
		} `json:"data"`
	} `json:"command"`
}

// ParseQuotaOutput parses quota buckets from either `agy usage --json` or tab-separated text output.
func ParseQuotaOutput(raw string, now time.Time) (*store.QuotaSnapshot, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, fmt.Errorf("empty usage output")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}

	if strings.HasPrefix(trimmed, "{") {
		if snap, err := parseQuotaJSON(trimmed, now); err == nil && len(snap.Buckets) > 0 {
			return snap, nil
		}
	}

	if snap := parseQuotaText(trimmed, now); len(snap.Buckets) > 0 {
		return snap, nil
	}

	return nil, fmt.Errorf("no quota buckets found in usage output")
}

func parseQuotaJSON(raw string, now time.Time) (*store.QuotaSnapshot, error) {
	var parsed agyUsageResponse
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return nil, err
	}

	buckets := make([]store.QuotaBucket, 0, 4)
	for _, g := range parsed.Command.Data.Groups {
		for _, b := range g.Buckets {
			var resetAt time.Time
			if strings.TrimSpace(b.ResetTime) != "" {
				if t, err := time.Parse(time.RFC3339, strings.TrimSpace(b.ResetTime)); err == nil {
					resetAt = t.UTC()
				}
			}
			frac := clampFraction(b.RemainingFraction)
			buckets = append(buckets, store.QuotaBucket{
				Group:             strings.TrimSpace(g.Name),
				ID:                strings.TrimSpace(b.ID),
				Window:            strings.TrimSpace(b.Window),
				RemainingFraction: frac,
				RemainingPercent:  int(math.Round(frac * 100)),
				ResetTime:         resetAt,
			})
		}
	}

	if len(buckets) == 0 && strings.TrimSpace(parsed.Response) != "" {
		return parseQuotaText(parsed.Response, now), nil
	}

	snap := &store.QuotaSnapshot{
		CheckedAt: now.UTC(),
		Buckets:   buckets,
	}
	snap.Summary = FormatQuotaSummary(snap, now)
	return snap, nil
}

func parseQuotaText(raw string, now time.Time) *store.QuotaSnapshot {
	buckets := []store.QuotaBucket{}
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) < 3 {
			continue
		}
		group := strings.TrimSpace(parts[0])
		windowName := strings.TrimSpace(parts[1])
		pctStr := strings.TrimSuffix(strings.TrimSpace(parts[2]), "%")
		pct, err := strconv.Atoi(pctStr)
		if err != nil {
			continue
		}
		window := normalizeWindow(windowName)
		var resetAt time.Time
		if len(parts) >= 4 {
			if t, err := time.Parse(time.RFC3339, strings.TrimSpace(parts[3])); err == nil {
				resetAt = t.UTC()
			}
		}
		frac := clampFraction(float64(pct) / 100.0)
		buckets = append(buckets, store.QuotaBucket{
			Group:             group,
			ID:                strings.ToLower(shortGroupLabel(group)) + "-" + window,
			Window:            window,
			RemainingFraction: frac,
			RemainingPercent:  pct,
			ResetTime:         resetAt,
		})
	}
	snap := &store.QuotaSnapshot{
		CheckedAt: now.UTC(),
		Buckets:   buckets,
	}
	snap.Summary = FormatQuotaSummary(snap, now)
	return snap
}

// quotaStaleAfter is the maximum cache age that can still be treated as a fresh quota measurement.
const quotaStaleAfter = time.Hour

// quotaEvaluation captures both the numeric quota score and how trustworthy its source is.
type quotaEvaluation struct {
	Score     float64
	Known     bool
	Exhausted bool
	NextReset time.Time
	Stale     bool
	Estimated bool
	Age       time.Duration
	HasAge    bool
}

func (e quotaEvaluation) verified() bool {
	return e.Known && !e.Stale && !e.Estimated
}

// EffectiveQuotaScore calculates the limiting remaining fraction for an account's cached quota.
// Buckets whose ResetTime has already passed are treated as refreshed (1.0).
func EffectiveQuotaScore(q *store.QuotaSnapshot, group string, now time.Time) (score float64, known bool, exhausted bool, nextReset time.Time) {
	eval := evaluateQuota(q, group, now)
	return eval.Score, eval.Known, eval.Exhausted, eval.NextReset
}

func evaluateQuota(q *store.QuotaSnapshot, group string, now time.Time) quotaEvaluation {
	if q == nil || len(q.Buckets) == 0 {
		return quotaEvaluation{}
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}

	eval := quotaEvaluation{}
	if !q.CheckedAt.IsZero() {
		eval.HasAge = true
		eval.Age = now.Sub(q.CheckedAt)
		if eval.Age < 0 {
			eval.Age = 0
		}
	}
	eval.Stale = !eval.HasAge || eval.Age > quotaStaleAfter

	matched := 0
	minFrac := 1.0
	minEstimated := false
	minMeasured := false
	for _, b := range q.Buckets {
		if !bucketMatchesGroup(b, group) {
			continue
		}
		matched++
		frac, inferred := effectiveBucketFractionState(b, now)
		switch {
		case frac < minFrac-1e-9:
			minFrac = frac
			minEstimated = inferred
			minMeasured = !inferred
		case math.Abs(frac-minFrac) <= 1e-9:
			if !inferred {
				minEstimated = false
				minMeasured = true
			} else if !minMeasured {
				minEstimated = true
			}
		}
		if frac <= 0.001 && !b.ResetTime.IsZero() && b.ResetTime.After(now) {
			// All matched windows must have capacity: the last exhausted
			// window to reset determines when the account can be used again.
			if eval.NextReset.IsZero() || b.ResetTime.After(eval.NextReset) {
				eval.NextReset = b.ResetTime
			}
		}
	}
	if matched == 0 {
		return quotaEvaluation{}
	}
	eval.Score = minFrac
	eval.Known = true
	eval.Exhausted = minFrac <= 0.001
	eval.Estimated = minEstimated
	return eval
}

// FormatQuotaSummary produces a compact table-friendly quota summary (e.g. "G:51%/22% 3P:0%/50%").
func FormatQuotaSummary(q *store.QuotaSnapshot, now time.Time) string {
	if q == nil || len(q.Buckets) == 0 {
		return ""
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}

	type groupEntry struct {
		label   string
		buckets []store.QuotaBucket
	}
	order := []string{}
	byLabel := map[string]*groupEntry{}
	for _, b := range q.Buckets {
		lbl := shortGroupLabel(b.Group)
		entry, ok := byLabel[lbl]
		if !ok {
			entry = &groupEntry{label: lbl}
			byLabel[lbl] = entry
			order = append(order, lbl)
		}
		entry.buckets = append(entry.buckets, b)
	}

	parts := make([]string, 0, len(order))
	for _, lbl := range order {
		entry := byLabel[lbl]
		slices.SortFunc(entry.buckets, func(a, b store.QuotaBucket) int {
			return windowRank(a.Window) - windowRank(b.Window)
		})
		vals := make([]string, 0, len(entry.buckets))
		for _, b := range entry.buckets {
			frac := effectiveBucketFraction(b, now)
			pct := int(math.Round(frac * 100))
			if pct == 0 && !b.ResetTime.IsZero() && b.ResetTime.After(now) {
				vals = append(vals, fmt.Sprintf("0%%(%s)", formatShortDuration(b.ResetTime.Sub(now))))
			} else {
				vals = append(vals, fmt.Sprintf("%d%%", pct))
			}
		}
		parts = append(parts, lbl+":"+strings.Join(vals, "/"))
	}
	return strings.Join(parts, " ")
}

// QuotaDisplay renders a bilingual, human-readable quota snapshot with full model labels,
// named time windows, reset hints, and the actual cache age. Reset-inferred 100% values are
// explicitly marked as estimated/unverified instead of being shown as measured readings.
func QuotaDisplay(q *store.QuotaSnapshot, now time.Time) string {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if q == nil {
		return i18n.T("never checked", "尚未检查")
	}
	if len(q.Buckets) == 0 {
		if summary := strings.TrimSpace(q.Summary); summary != "" {
			return i18n.Tf("cached summary: %s", "缓存摘要: %s", summary) + " · " + quotaAgeStatus(q, now)
		}
		if q.CheckedAt.IsZero() {
			return i18n.T("never checked", "尚未检查")
		}
		return i18n.T("no quota data", "暂无额度数据") + " · " + quotaAgeStatus(q, now)
	}

	type groupEntry struct {
		label   string
		buckets []store.QuotaBucket
	}
	order := []string{}
	byLabel := map[string]*groupEntry{}
	for _, b := range q.Buckets {
		lbl := fullGroupLabel(b.Group)
		entry, ok := byLabel[lbl]
		if !ok {
			entry = &groupEntry{label: lbl}
			byLabel[lbl] = entry
			order = append(order, lbl)
		}
		entry.buckets = append(entry.buckets, b)
	}

	groupParts := make([]string, 0, len(order))
	for _, lbl := range order {
		entry := byLabel[lbl]
		slices.SortStableFunc(entry.buckets, func(a, b store.QuotaBucket) int {
			if d := windowRank(a.Window) - windowRank(b.Window); d != 0 {
				return d
			}
			if d := strings.Compare(a.Window, b.Window); d != 0 {
				return d
			}
			return strings.Compare(a.ID, b.ID)
		})
		bucketParts := make([]string, 0, len(entry.buckets))
		for _, b := range entry.buckets {
			bucketParts = append(bucketParts, formatQuotaBucketDisplay(b, now))
		}
		groupParts = append(groupParts, lbl+": "+strings.Join(bucketParts, "; "))
	}
	return strings.Join(groupParts, " | ") + " · " + quotaAgeStatus(q, now)
}

func formatQuotaBucketDisplay(b store.QuotaBucket, now time.Time) string {
	window := windowDisplayName(b.Window)
	frac, inferred := effectiveBucketFractionState(b, now)
	pct := int(math.Round(frac * 100))
	if inferred {
		measuredPct := int(math.Round(clampFraction(b.RemainingFraction) * 100))
		return fmt.Sprintf("%s: %s", window, i18n.Tf(
			"reset passed (was %d%%); est. %d%% unverified",
			"已过重置时间（原 %d%%），估算 %d%%（未验证）",
			measuredPct, pct,
		))
	}
	if !b.ResetTime.IsZero() && b.ResetTime.After(now) {
		return fmt.Sprintf("%s: %s", window, i18n.Tf(
			"%d%% remaining (resets in %s)",
			"剩余 %d%%（%s 后重置）",
			pct, formatDisplayDuration(b.ResetTime.Sub(now)),
		))
	}
	return fmt.Sprintf("%s: %s", window, i18n.Tf("%d%% remaining", "剩余 %d%%", pct))
}

func quotaAgeStatus(q *store.QuotaSnapshot, now time.Time) string {
	if q == nil || q.CheckedAt.IsZero() {
		return i18n.T("stale (measurement time unknown)", "已过期（测量时间未知）")
	}
	age := now.Sub(q.CheckedAt)
	if age < 0 {
		age = 0
	}
	ageText := formatCacheAge(age)
	if age > quotaStaleAfter {
		return i18n.Tf("stale (measured %s ago)", "已过期（%s 前测量）", ageText)
	}
	return i18n.Tf("measured %s ago", "%s 前测量", ageText)
}

func formatCacheAge(age time.Duration) string {
	if age < time.Minute {
		return "<1m"
	}
	return formatDisplayDuration(age)
}

func formatDisplayDuration(d time.Duration) string {
	if d <= 0 {
		return "0m"
	}
	hours := int(d / time.Hour)
	mins := int((d % time.Hour) / time.Minute)
	if hours >= 24 {
		days := hours / 24
		remH := hours % 24
		if remH == 0 {
			return fmt.Sprintf("%dd", days)
		}
		return fmt.Sprintf("%dd%dh", days, remH)
	}
	if hours > 0 {
		if mins == 0 {
			return fmt.Sprintf("%dh", hours)
		}
		return fmt.Sprintf("%dh%dm", hours, mins)
	}
	if mins == 0 {
		return "<1m"
	}
	return fmt.Sprintf("%dm", mins)
}

func fullGroupLabel(group string) string {
	lower := strings.ToLower(strings.TrimSpace(group))
	switch {
	case strings.Contains(lower, "gemini"):
		return "Gemini Models"
	case strings.Contains(lower, "claude") || strings.Contains(lower, "gpt") || strings.Contains(lower, "3p") || strings.Contains(lower, "openai"):
		return "Claude and GPT models"
	case strings.TrimSpace(group) == "":
		return i18n.T("Quota", "额度")
	default:
		return strings.TrimSpace(group)
	}
}

func windowDisplayName(window string) string {
	lower := strings.ToLower(strings.TrimSpace(window))
	switch {
	case normalizeWindow(window) == "5h" || strings.Contains(lower, "5-hour") || strings.Contains(lower, "5 hour"):
		return i18n.T("5-hour", "5 小时")
	case normalizeWindow(window) == "weekly":
		return i18n.T("weekly", "每周")
	case normalizeWindow(window) == "daily":
		return i18n.T("daily", "每日")
	default:
		if strings.TrimSpace(window) == "" {
			return i18n.T("window", "时间窗口")
		}
		return strings.TrimSpace(window)
	}
}

func effectiveBucketFraction(b store.QuotaBucket, now time.Time) float64 {
	frac, _ := effectiveBucketFractionState(b, now)
	return frac
}

func effectiveBucketFractionState(b store.QuotaBucket, now time.Time) (frac float64, inferred bool) {
	if !b.ResetTime.IsZero() && !b.ResetTime.After(now) {
		if clampFraction(b.RemainingFraction) < 1 {
			return 1.0, true
		}
		return 1.0, false
	}
	return clampFraction(b.RemainingFraction), false
}

func bucketMatchesGroup(b store.QuotaBucket, filter string) bool {
	f := strings.ToLower(strings.TrimSpace(filter))
	if f == "" || f == "all" {
		return true
	}
	group := strings.ToLower(b.Group)
	id := strings.ToLower(b.ID)
	switch f {
	case "gemini", "g":
		return strings.Contains(group, "gemini") || strings.HasPrefix(id, "gemini")
	case "3p", "claude", "gpt", "openai", "third-party":
		return strings.Contains(group, "claude") || strings.Contains(group, "gpt") || strings.HasPrefix(id, "3p")
	default:
		return strings.Contains(group, f) || strings.Contains(id, f)
	}
}

func shortGroupLabel(group string) string {
	lower := strings.ToLower(strings.TrimSpace(group))
	switch {
	case strings.Contains(lower, "gemini"):
		return "G"
	case strings.Contains(lower, "claude") || strings.Contains(lower, "gpt") || strings.Contains(lower, "3p"):
		return "3P"
	case group == "":
		return "Q"
	default:
		fields := strings.Fields(group)
		return fields[0]
	}
}

func normalizeWindow(name string) string {
	lower := strings.ToLower(name)
	switch {
	case strings.Contains(lower, "5h") || strings.Contains(lower, "five"):
		return "5h"
	case strings.Contains(lower, "week"):
		return "weekly"
	case strings.Contains(lower, "day") || strings.Contains(lower, "24h"):
		return "daily"
	default:
		return strings.TrimSpace(lower)
	}
}

func windowRank(w string) int {
	switch strings.ToLower(strings.TrimSpace(w)) {
	case "5h", "5-hour", "5 hour", "five-hour":
		return 0
	case "daily", "24h", "day":
		return 1
	case "weekly", "week":
		return 2
	default:
		return 3
	}
}

func clampFraction(v float64) float64 {
	if math.IsNaN(v) || v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func formatShortDuration(d time.Duration) string {
	if d <= 0 {
		return "0m"
	}
	hours := int(d / time.Hour)
	mins := int((d % time.Hour) / time.Minute)
	if hours >= 24 {
		days := hours / 24
		remH := hours % 24
		return fmt.Sprintf("%dd%dh", days, remH)
	}
	if hours > 0 {
		return fmt.Sprintf("%dh%dm", hours, mins)
	}
	if mins == 0 {
		return "<1m"
	}
	return fmt.Sprintf("%dm", mins)
}
