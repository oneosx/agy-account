package handoff

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestGeneratePicksLatestTranscriptAndCleansTags(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	brainDir := filepath.Join(tmp, "brain")

	oldLog := filepath.Join(brainDir, "conv-old", ".system_generated", "logs", "transcript.jsonl")
	newLog := filepath.Join(brainDir, "conv-new", ".system_generated", "logs", "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(oldLog), 0o700); err != nil {
		t.Fatalf("mkdir old: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(newLog), 0o700); err != nil {
		t.Fatalf("mkdir new: %v", err)
	}

	if err := os.WriteFile(oldLog, []byte(`{"type":"USER_INPUT","content":"old prompt"}`+"\n"), 0o600); err != nil {
		t.Fatalf("write old: %v", err)
	}
	oldTime := time.Now().Add(-1 * time.Hour)
	_ = os.Chtimes(oldLog, oldTime, oldTime)

	transcript := strings.Join([]string{
		`{"type":"USER_INPUT","created_at":"2026-12-21T02:00:00Z","content":"<USER_REQUEST>\nImplement payment retry\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nignored\n</ADDITIONAL_METADATA>"}`,
		`{"type":"PLANNER_RESPONSE","created_at":"2026-12-21T02:00:05Z","tool_calls":[{"name":"read_file"}]}`,
		`{"type":"PLANNER_RESPONSE","created_at":"2026-12-21T02:00:10Z","content":"Added retry logic in internal/pay/retry.go and tests pass."}`,
	}, "\n") + "\n"
	if err := os.WriteFile(newLog, []byte(transcript), 0o600); err != nil {
		t.Fatalf("write new: %v", err)
	}

	outPath := filepath.Join(tmp, "handoffs", "summary.md")
	res, err := Generate(context.Background(), Options{
		BrainDir:    brainDir,
		WorkDir:     tmp,
		TargetAlias: "work",
		OutputPath:  outPath,
	})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}

	if res.ConversationID != "conv-new" {
		t.Fatalf("ConversationID = %q, want conv-new", res.ConversationID)
	}
	if res.MessageCount != 2 {
		t.Fatalf("MessageCount = %d, want 2", res.MessageCount)
	}

	data, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read output: %v", err)
	}
	content := string(data)
	if !strings.Contains(content, "Implement payment retry") {
		t.Fatalf("expected cleaned user request in handoff:\n%s", content)
	}
	if strings.Contains(content, "ADDITIONAL_METADATA") {
		t.Fatalf("expected metadata tags stripped from handoff:\n%s", content)
	}
	if !strings.Contains(content, "Added retry logic in internal/pay/retry.go") {
		t.Fatalf("expected assistant reply in handoff:\n%s", content)
	}
}

func TestDefaultBrainDirsRespectsOverride(t *testing.T) {
	custom := filepath.Join(t.TempDir(), "custom-brain")
	t.Setenv("AGY_BRAIN_DIR", custom)

	dirs, err := DefaultBrainDirs()
	if err != nil {
		t.Fatalf("DefaultBrainDirs: %v", err)
	}
	if len(dirs) != 1 || dirs[0] != custom {
		t.Fatalf("DefaultBrainDirs = %v, want [%s]", dirs, custom)
	}
}
