package service

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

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

// EffectiveQuotaScore calculates the limiting remaining fraction for an account's cached quota.
// Buckets whose ResetTime has already passed are treated as refreshed (1.0).
func EffectiveQuotaScore(q *store.QuotaSnapshot, group string, now time.Time) (score float64, known bool, exhausted bool, nextReset time.Time) {
	if q == nil || len(q.Buckets) == 0 {
		return 0, false, false, time.Time{}
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}

	matched := 0
	minFrac := 1.0
	for _, b := range q.Buckets {
		if !bucketMatchesGroup(b, group) {
			continue
		}
		matched++
		frac := effectiveBucketFraction(b, now)
		if frac < minFrac {
			minFrac = frac
		}
		if frac <= 0.001 && !b.ResetTime.IsZero() && b.ResetTime.After(now) {
			if nextReset.IsZero() || b.ResetTime.After(nextReset) {
				nextReset = b.ResetTime
			}
		}
	}
	if matched == 0 {
		return 0, false, false, time.Time{}
	}
	return minFrac, true, minFrac <= 0.001, nextReset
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

func effectiveBucketFraction(b store.QuotaBucket, now time.Time) float64 {
	if !b.ResetTime.IsZero() && !b.ResetTime.After(now) {
		return 1.0
	}
	return clampFraction(b.RemainingFraction)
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
	switch strings.ToLower(w) {
	case "5h":
		return 0
	case "daily":
		return 1
	case "weekly":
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
