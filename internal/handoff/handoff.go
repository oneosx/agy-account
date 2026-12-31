package handoff

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"agy-account/internal/i18n"
)

const (
	defaultMaxMessages = 10
	maxMessageChars    = 1200
	maxScannerLine     = 8 * 1024 * 1024
	gitTimeout         = 5 * time.Second
)

// Options controls what context is included in a generated handoff file.
type Options struct {
	BrainDir       string
	ConversationID string
	WorkDir        string
	TargetAlias    string
	OutputPath     string
	MaxMessages    int
}

// Message is a normalized user or assistant message extracted from transcript.jsonl.
type Message struct {
	Role      string `json:"role"`
	Timestamp string `json:"timestamp,omitempty"`
	Text      string `json:"text"`
}

// Result summarizes a generated handoff document.
type Result struct {
	OutputPath     string `json:"output_path"`
	ConversationID string `json:"conversation_id,omitempty"`
	TranscriptPath string `json:"transcript_path,omitempty"`
	WorkDir        string `json:"work_dir"`
	GitBranch      string `json:"git_branch,omitempty"`
	MessageCount   int    `json:"message_count"`
}

type transcriptEntry struct {
	Type      string `json:"type"`
	CreatedAt string `json:"created_at"`
	Content   string `json:"content"`
}

// DefaultBrainDir resolves ~/.gemini/antigravity-cli/brain (or AGY_BRAIN_DIR).
func DefaultBrainDir() (string, error) {
	if custom := strings.TrimSpace(os.Getenv("AGY_BRAIN_DIR")); custom != "" {
		return custom, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolving home directory: %w", err)
	}
	return filepath.Join(home, ".gemini", "antigravity-cli", "brain"), nil
}

// DefaultBrainDirs resolves all existing Antigravity brain directories across CLI,
// App, and IDE products (or AGY_BRAIN_DIR when explicitly set).
func DefaultBrainDirs() ([]string, error) {
	if custom := strings.TrimSpace(os.Getenv("AGY_BRAIN_DIR")); custom != "" {
		return []string{custom}, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("resolving home directory: %w", err)
	}
	candidates := []string{
		filepath.Join(home, ".gemini", "antigravity-cli", "brain"),
		filepath.Join(home, ".gemini", "antigravity", "brain"),
		filepath.Join(home, ".gemini", "antigravity-ide", "brain"),
	}
	existing := make([]string, 0, len(candidates))
	for _, dir := range candidates {
		if info, statErr := os.Stat(dir); statErr == nil && info.IsDir() {
			existing = append(existing, dir)
		}
	}
	if len(existing) == 0 {
		return []string{candidates[0]}, nil
	}
	return existing, nil
}

// Generate creates a compact markdown handoff summary from local git state and
// the latest (or specified) agy conversation transcript.
func Generate(ctx context.Context, opts Options) (*Result, error) {
	if strings.TrimSpace(opts.OutputPath) == "" {
		return nil, errors.New("handoff output path is required")
	}

	workDir := strings.TrimSpace(opts.WorkDir)
	if workDir == "" {
		var err error
		workDir, err = os.Getwd()
		if err != nil {
			return nil, fmt.Errorf("getting working directory: %w", err)
		}
	}

	var brainDirs []string
	if strings.TrimSpace(opts.BrainDir) != "" {
		brainDirs = []string{strings.TrimSpace(opts.BrainDir)}
	} else {
		var err error
		brainDirs, err = DefaultBrainDirs()
		if err != nil {
			return nil, err
		}
	}

	maxMessages := opts.MaxMessages
	if maxMessages <= 0 {
		maxMessages = defaultMaxMessages
	}

	convID, transcriptPath, err := resolveTranscriptDirs(brainDirs, opts.ConversationID)
	if err != nil {
		return nil, err
	}

	messages := []Message{}
	if transcriptPath != "" {
		parsed, parseErr := extractRecentMessages(transcriptPath, maxMessages)
		if parseErr != nil {
			return nil, parseErr
		}
		messages = parsed
	}

	gitBranch := runGit(ctx, workDir, "rev-parse", "--abbrev-ref", "HEAD")
	gitStatus := runGit(ctx, workDir, "status", "--short")
	gitDiffStat := runGit(ctx, workDir, "diff", "--stat")

	var b strings.Builder
	b.WriteString(i18n.T("# Account Switch Handoff Summary\n\n", "# 账号切换交接摘要\n\n"))
	fmt.Fprintf(&b, "- **%s**: %s\n", i18n.T("Generated At", "生成时间"), time.Now().UTC().Format(time.RFC3339))
	fmt.Fprintf(&b, "- **%s**: `%s`\n", i18n.T("Workspace", "工作区"), workDir)
	if opts.TargetAlias != "" {
		fmt.Fprintf(&b, "- **%s**: `%s`\n", i18n.T("Target Account Alias", "目标账号别名"), opts.TargetAlias)
	}
	if convID != "" {
		fmt.Fprintf(&b, "- **%s**: `%s`\n", i18n.T("Previous Conversation ID", "上一个会话 ID"), convID)
	}
	if transcriptPath != "" {
		fmt.Fprintf(&b, "- **%s**: `%s`\n", i18n.T("Transcript Path", "对话记录路径"), transcriptPath)
	}
	if gitBranch != "" {
		fmt.Fprintf(&b, "- **%s**: `%s`\n", i18n.T("Git Branch", "Git 分支"), gitBranch)
	}
	b.WriteString("\n")

	if gitStatus != "" || gitDiffStat != "" {
		b.WriteString(i18n.T("## Local Workspace Changes\n\n", "## 本地工作区改动\n\n"))
		if gitStatus != "" {
			b.WriteString("### `git status --short`\n```text\n")
			b.WriteString(gitStatus)
			b.WriteString("\n```\n\n")
		}
		if gitDiffStat != "" {
			b.WriteString("### `git diff --stat`\n```text\n")
			b.WriteString(gitDiffStat)
			b.WriteString("\n```\n\n")
		}
	}

	b.WriteString(i18n.T("## Recent Conversation Context\n\n", "## 最近对话上下文\n\n"))
	if len(messages) == 0 {
		b.WriteString(i18n.T("_No previous local transcript messages found._\n", "_未找到最近的本地对话记录。_\n"))
	} else {
		for _, msg := range messages {
			header := fmt.Sprintf("### %s", msg.Role)
			if msg.Timestamp != "" {
				header += " (" + msg.Timestamp + ")"
			}
			b.WriteString(header + "\n\n")
			b.WriteString(msg.Text + "\n\n")
		}
	}

	if err := os.MkdirAll(filepath.Dir(opts.OutputPath), 0o700); err != nil {
		return nil, fmt.Errorf("creating handoff dir: %w", err)
	}
	if err := os.WriteFile(opts.OutputPath, []byte(b.String()), 0o600); err != nil {
		return nil, fmt.Errorf("writing handoff file %q: %w", opts.OutputPath, err)
	}

	return &Result{
		OutputPath:     opts.OutputPath,
		ConversationID: convID,
		TranscriptPath: transcriptPath,
		WorkDir:        workDir,
		GitBranch:      gitBranch,
		MessageCount:   len(messages),
	}, nil
}

func resolveTranscriptDirs(brainDirs []string, requestedID string) (string, string, error) {
	if strings.TrimSpace(requestedID) != "" {
		id := filepath.Base(strings.TrimSpace(requestedID))
		for _, brainDir := range brainDirs {
			p := filepath.Join(brainDir, id, ".system_generated", "logs", "transcript.jsonl")
			if _, err := os.Stat(p); err == nil {
				return id, p, nil
			} else if !errors.Is(err, os.ErrNotExist) {
				return "", "", err
			}
		}
		return "", "", fmt.Errorf("transcript not found for conversation %q", id)
	}

	var latestID, latestPath string
	var latestMod time.Time

	for _, brainDir := range brainDirs {
		entries, err := os.ReadDir(brainDir)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return "", "", fmt.Errorf("reading brain dir %q: %w", brainDir, err)
		}

		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			p := filepath.Join(brainDir, entry.Name(), ".system_generated", "logs", "transcript.jsonl")
			info, statErr := os.Stat(p)
			if statErr != nil || info.IsDir() {
				continue
			}
			if latestPath == "" || info.ModTime().After(latestMod) {
				latestID = entry.Name()
				latestPath = p
				latestMod = info.ModTime()
			}
		}
	}

	return latestID, latestPath, nil
}

func extractRecentMessages(transcriptPath string, maxMessages int) ([]Message, error) {
	f, err := os.Open(transcriptPath)
	if err != nil {
		return nil, fmt.Errorf("opening transcript %q: %w", transcriptPath, err)
	}
	defer f.Close()

	messages := []Message{}
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), maxScannerLine)

	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}

		var entry transcriptEntry
		if err := json.Unmarshal(line, &entry); err != nil {
			continue
		}

		switch entry.Type {
		case "USER_INPUT":
			text := cleanUserContent(entry.Content)
			if text == "" {
				continue
			}
			messages = append(messages, Message{
				Role:      "User",
				Timestamp: entry.CreatedAt,
				Text:      truncateRunes(text, maxMessageChars),
			})
		case "PLANNER_RESPONSE":
			text := strings.TrimSpace(entry.Content)
			if text == "" {
				continue
			}
			messages = append(messages, Message{
				Role:      "Assistant",
				Timestamp: entry.CreatedAt,
				Text:      truncateRunes(text, maxMessageChars),
			})
		}
	}

	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("scanning transcript %q: %w", transcriptPath, err)
	}

	if len(messages) > maxMessages {
		messages = messages[len(messages)-maxMessages:]
	}
	return messages, nil
}

func cleanUserContent(raw string) string {
	const openTag = "<USER_REQUEST>"
	const closeTag = "</USER_REQUEST>"

	var parts []string
	rest := raw
	for {
		start := strings.Index(rest, openTag)
		if start < 0 {
			break
		}
		rest = rest[start+len(openTag):]
		end := strings.Index(rest, closeTag)
		if end < 0 {
			parts = append(parts, strings.TrimSpace(rest))
			break
		}
		if segment := strings.TrimSpace(rest[:end]); segment != "" {
			parts = append(parts, segment)
		}
		rest = rest[end+len(closeTag):]
	}

	if len(parts) > 0 {
		return strings.Join(parts, "\n")
	}
	return strings.TrimSpace(raw)
}

func truncateRunes(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + "\n...(truncated)"
}

func runGit(ctx context.Context, workDir string, args ...string) string {
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()

	cmdArgs := append([]string{"-C", workDir}, args...)
	out, err := exec.CommandContext(ctx, "git", cmdArgs...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
