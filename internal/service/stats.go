package service

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"agy-account/internal/handoff"
)

const maxStatsScannerLine = 8 * 1024 * 1024

// DailyLocalStats aggregates local conversation activity for a single calendar day.
type DailyLocalStats struct {
	Date           string `json:"date"`
	Sessions       int    `json:"sessions"`
	UserTurns      int    `json:"user_turns"`
	AssistantTurns int    `json:"assistant_turns"`
	ToolCalls      int    `json:"tool_calls"`
	ApproxTokens   int    `json:"approx_tokens"`
}

// LocalStatsReport summarizes purely offline local agy CLI session usage from brain transcripts.
type LocalStatsReport struct {
	BrainDir            string            `json:"brain_dir"`
	Days                int               `json:"days"`
	TotalSessions       int               `json:"total_sessions"`
	TotalUserTurns      int               `json:"total_user_turns"`
	TotalAssistantTurns int               `json:"total_assistant_turns"`
	TotalToolCalls      int               `json:"total_tool_calls"`
	TotalApproxTokens   int               `json:"total_approx_tokens"`
	Daily               []DailyLocalStats `json:"daily"`
}

type statsTranscriptLine struct {
	Type      string `json:"type"`
	CreatedAt string `json:"created_at"`
	Content   string `json:"content"`
}

// LocalStats scans ~/.gemini/antigravity-cli/brain offline (zero network calls) to summarize
// recent conversation sessions, turns, tool calls, and approximate token volume.
func (s *Service) LocalStats(days int) (*LocalStatsReport, error) {
	brainDir, err := handoff.DefaultBrainDir()
	if err != nil {
		return nil, err
	}
	return CollectLocalStats(brainDir, days, time.Now().UTC())
}

// CollectLocalStats performs offline transcript aggregation for brainDir over the past `days`
// (days <= 0 includes all local sessions).
func CollectLocalStats(brainDir string, days int, now time.Time) (*LocalStatsReport, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	report := &LocalStatsReport{
		BrainDir: brainDir,
		Days:     days,
		Daily:    []DailyLocalStats{},
	}

	entries, err := os.ReadDir(brainDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return report, nil
		}
		return nil, fmt.Errorf("reading brain dir %q: %w", brainDir, err)
	}

	var cutoff time.Time
	if days > 0 {
		cutoff = now.AddDate(0, 0, -days)
	}

	byDay := map[string]*DailyLocalStats{}
	ensureDay := func(date string) *DailyLocalStats {
		d, ok := byDay[date]
		if !ok {
			d = &DailyLocalStats{Date: date}
			byDay[date] = d
		}
		return d
	}

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		transcriptPath := filepath.Join(brainDir, entry.Name(), ".system_generated", "logs", "transcript.jsonl")
		info, err := os.Stat(transcriptPath)
		if err != nil || info.IsDir() {
			continue
		}
		modTime := info.ModTime().UTC()
		if !cutoff.IsZero() && modTime.Before(cutoff) {
			continue
		}

		userTurns, assistantTurns, toolCalls, approxTokens, sessionDate, err := scanTranscriptStats(transcriptPath, modTime)
		if err != nil {
			continue
		}
		if userTurns == 0 && assistantTurns == 0 && toolCalls == 0 {
			continue
		}

		day := ensureDay(sessionDate)
		day.Sessions++
		day.UserTurns += userTurns
		day.AssistantTurns += assistantTurns
		day.ToolCalls += toolCalls
		day.ApproxTokens += approxTokens

		report.TotalSessions++
		report.TotalUserTurns += userTurns
		report.TotalAssistantTurns += assistantTurns
		report.TotalToolCalls += toolCalls
		report.TotalApproxTokens += approxTokens
	}

	daily := make([]DailyLocalStats, 0, len(byDay))
	for _, d := range byDay {
		daily = append(daily, *d)
	}
	slices.SortFunc(daily, func(a, b DailyLocalStats) int {
		return strings.Compare(b.Date, a.Date)
	})
	report.Daily = daily
	return report, nil
}

func scanTranscriptStats(path string, fallbackTime time.Time) (userTurns, assistantTurns, toolCalls, approxTokens int, date string, err error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0, 0, 0, "", err
	}
	defer f.Close()

	date = fallbackTime.Local().Format("2006-01-02")
	var totalRunes int

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), maxStatsScannerLine)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var item statsTranscriptLine
		if err := json.Unmarshal([]byte(line), &item); err != nil {
			continue
		}
		if item.CreatedAt != "" {
			if t, parseErr := time.Parse(time.RFC3339Nano, item.CreatedAt); parseErr == nil {
				date = t.Local().Format("2006-01-02")
			}
		}

		switch strings.ToUpper(strings.TrimSpace(item.Type)) {
		case "USER_INPUT":
			userTurns++
			totalRunes += utf8.RuneCountInString(item.Content)
		case "PLANNER_RESPONSE", "ASSISTANT_RESPONSE", "MODEL_RESPONSE":
			assistantTurns++
			totalRunes += utf8.RuneCountInString(item.Content)
		default:
			if strings.Contains(strings.ToUpper(item.Type), "TOOL") || strings.Contains(strings.ToUpper(item.Type), "CALL") {
				toolCalls++
			}
			totalRunes += utf8.RuneCountInString(item.Content)
		}
	}
	if err := scanner.Err(); err != nil {
		return 0, 0, 0, 0, "", err
	}

	// Conservative rough estimate (~3 runes per token across mixed CJK/code/English text).
	if totalRunes > 0 {
		approxTokens = (totalRunes + 2) / 3
	}
	return userTurns, assistantTurns, toolCalls, approxTokens, date, nil
}
