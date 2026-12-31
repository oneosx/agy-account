package service

import (
	"math"
	"strings"

	"agy-account/internal/i18n"
)

const (
	quotaFreshnessMeasured       = "measured"
	quotaFreshnessEstimated      = "estimated"
	quotaFreshnessStale          = "stale"
	quotaFreshnessStaleEstimated = "stale_estimated"
	quotaFreshnessUnchecked      = "unchecked"
)

type selectionExclusions struct {
	Disabled       int
	Exhausted      int
	Unverified     int
	BelowThreshold int
	CurrentAlias   string
	CurrentNote    string
	CurrentDisplay string
}

func quotaFreshnessFromEval(eval quotaEvaluation) string {
	switch {
	case !eval.Known:
		return quotaFreshnessUnchecked
	case eval.Stale && eval.Estimated:
		return quotaFreshnessStaleEstimated
	case eval.Stale:
		return quotaFreshnessStale
	case eval.Estimated:
		return quotaFreshnessEstimated
	default:
		return quotaFreshnessMeasured
	}
}

func candidateFreshness(c NextCandidate) string {
	if c.QuotaFreshness != "" {
		return c.QuotaFreshness
	}
	if !c.QuotaKnown {
		return quotaFreshnessUnchecked
	}
	return quotaFreshnessMeasured
}

func quotaFreshnessRank(freshness string) int {
	switch freshness {
	case quotaFreshnessMeasured, "":
		return 0
	case quotaFreshnessUnchecked:
		return 1
	case quotaFreshnessEstimated:
		return 2
	case quotaFreshnessStale:
		return 3
	case quotaFreshnessStaleEstimated:
		return 4
	default:
		return 3
	}
}

func freshnessLabel(freshness string) string {
	switch freshness {
	case quotaFreshnessMeasured:
		return i18n.T("measured", "已测量")
	case quotaFreshnessEstimated:
		return i18n.T("estimated reset", "估算重置")
	case quotaFreshnessStale:
		return i18n.T("stale", "已过期")
	case quotaFreshnessStaleEstimated:
		return i18n.T("stale, estimated reset", "已过期且为估算重置")
	default:
		return i18n.T("unchecked", "未检查")
	}
}

func buildSelectionReason(c NextCandidate, enabledAccounts, minQuota int, ex selectionExclusions) string {
	freshness := candidateFreshness(c)
	pct := int(math.Round(c.Score * 100))

	var reason string
	switch {
	case enabledAccounts == 1:
		reason = i18n.T("only enabled saved account", "唯一已启用的保存账号")
	case c.Exhausted:
		if !c.NextReset.IsZero() {
			reason = i18n.Tf(
				"all alternate accounts exhausted; soonest reset at %s",
				"其余账号均已触达限额；最早重置时间 %s",
				c.NextReset.Local().Format("2006-01-02 15:04"),
			)
		} else {
			reason = i18n.T("all alternate accounts exhausted; selected by rotation", "其余账号均已触达限额，按轮换顺序选择")
		}
	case c.BelowThreshold && minQuota > 0:
		if freshness == quotaFreshnessMeasured {
			reason = i18n.Tf(
				"all alternate accounts below %d%% threshold; best remaining (%d%%)",
				"其余账号均低于 %d%% 阈值，已选余量最高者（%d%%）",
				minQuota,
				pct,
			)
		} else {
			reason = i18n.Tf(
				"no verified account met %d%% threshold; selected unverified account (%s, cached %d%%)",
				"没有已验证账号达到 %d%% 阈值，已选未验证账号（%s，缓存 %d%%）",
				minQuota,
				freshnessLabel(freshness),
				pct,
			)
		}
	case c.Priority > 0:
		if c.QuotaKnown {
			if freshness == quotaFreshnessMeasured {
				reason = i18n.Tf(
					"priority %d, %d%% remaining",
					"高优先级 %d，剩余额度 %d%%",
					c.Priority,
					pct,
				)
			} else {
				reason = i18n.Tf(
					"priority %d, %s cached quota %d%%",
					"高优先级 %d，%s 缓存额度 %d%%",
					c.Priority,
					freshnessLabel(freshness),
					pct,
				)
			}
		} else {
			reason = i18n.Tf("priority %d, quota unchecked", "高优先级 %d，额度尚未缓存", c.Priority)
		}
	case c.QuotaKnown:
		if freshness == quotaFreshnessMeasured {
			reason = i18n.Tf(
				"highest available quota (%d%% remaining)",
				"可用额度最高（剩余 %d%%）",
				pct,
			)
		} else {
			reason = i18n.Tf(
				"highest cached quota (%s, %d%%)",
				"缓存额度最高（%s，%d%%）",
				freshnessLabel(freshness),
				pct,
			)
		}
	default:
		reason = i18n.T("quota unchecked; next in round-robin rotation", "额度尚未缓存，按轮换顺序优先选择")
	}

	display := strings.TrimSpace(c.QuotaDisplay)
	if display == "" {
		display = strings.TrimSpace(c.QuotaSummary)
	}
	if display != "" {
		reason += i18n.T("; quota: ", "；额度：") + display
	}
	if note := formatSelectionExclusions(ex, minQuota); note != "" {
		reason += note
	}
	return reason
}

func formatSelectionExclusions(ex selectionExclusions, minQuota int) string {
	parts := make([]string, 0, 5)
	if ex.Disabled > 0 {
		parts = append(parts, i18n.Tf("%d disabled", "%d 个已禁用", ex.Disabled))
	}
	if ex.Exhausted > 0 {
		parts = append(parts, i18n.Tf("%d exhausted", "%d 个已耗尽", ex.Exhausted))
	}
	if ex.Unverified > 0 {
		parts = append(parts, i18n.Tf("%d unverified/stale", "%d 个未验证/过期", ex.Unverified))
	}
	if ex.BelowThreshold > 0 && minQuota > 0 {
		parts = append(parts, i18n.Tf("%d below %d%% threshold", "%d 个低于 %d%% 阈值", ex.BelowThreshold, minQuota))
	}
	if ex.CurrentAlias != "" && ex.CurrentNote != "" {
		if ex.CurrentNote == "below_threshold" {
			parts = append(parts, i18n.Tf(
				"current %q below %d%% threshold",
				"当前账号 %q 低于 %d%% 阈值",
				ex.CurrentAlias,
				minQuota,
			))
		} else {
			note := i18n.Tf(
				"current %q unverified (%s)",
				"当前账号 %q 未验证（%s）",
				ex.CurrentAlias,
				freshnessLabel(ex.CurrentNote),
			)
			if display := strings.TrimSpace(ex.CurrentDisplay); display != "" {
				note += ": " + display
			}
			parts = append(parts, note)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return i18n.T("; excluded: ", "；已排除：") + strings.Join(parts, i18n.T(", ", "、"))
}
