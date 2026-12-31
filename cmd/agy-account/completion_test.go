package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func completionOutput(t *testing.T, args ...string) []string {
	t.Helper()
	var out bytes.Buffer
	if err := runComplete(args, &out); err != nil {
		t.Fatalf("runComplete(%q) error: %v", args, err)
	}
	text := strings.TrimRight(out.String(), "\n")
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

func requireCompletionCandidates(t *testing.T, got []string, want ...string) {
	t.Helper()
	set := make(map[string]bool, len(got))
	for _, candidate := range got {
		set[candidate] = true
	}
	for _, expected := range want {
		if !set[expected] {
			t.Fatalf("missing candidate %q in %v", expected, got)
		}
	}
}

func requireNoCompletionCandidate(t *testing.T, got []string, unwanted ...string) {
	t.Helper()
	for _, candidate := range got {
		for _, blocked := range unwanted {
			if candidate == blocked {
				t.Fatalf("unexpected candidate %q in %v", blocked, got)
			}
		}
	}
}

func requireExactCompletionCandidates(t *testing.T, got []string, want ...string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

type completionTestAccount struct {
	Alias    string `json:"alias"`
	Disabled bool   `json:"disabled,omitempty"`
	Priority int    `json:"priority,omitempty"`
}

func writeCompletionIndex(t *testing.T, dir string, accounts ...completionTestAccount) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir store: %v", err)
	}
	payload := struct {
		ActiveAlias string                  `json:"active_alias"`
		Accounts    []completionTestAccount `json:"accounts"`
	}{
		Accounts: accounts,
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		t.Fatalf("marshal index: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.json"), append(data, '\n'), 0o600); err != nil {
		t.Fatalf("write index: %v", err)
	}
}

func isolateMissingCompletionStore(t *testing.T) {
	t.Helper()
	t.Setenv("AGY_ACCOUNT_HOME", filepath.Join(t.TempDir(), "missing-store"))
}

func TestRunCompletionScripts(t *testing.T) {
	cases := []struct {
		shell     string
		contains  []string
		syntaxArg string
	}{
		{
			shell:     "bash",
			contains:  []string{"_agy_account_complete", "complete -F", "__complete"},
			syntaxArg: "-n",
		},
		{
			shell:     "zsh",
			contains:  []string{"#compdef agy-account", "_agy_account", "compadd", "__complete"},
			syntaxArg: "-n",
		},
		{
			shell:     "fish",
			contains:  []string{"complete -c agy-account", "__agy_account_complete", "__complete"},
			syntaxArg: "-n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.shell, func(t *testing.T) {
			var out bytes.Buffer
			if err := runCompletion([]string{tc.shell}, &out); err != nil {
				t.Fatalf("runCompletion(%s): %v", tc.shell, err)
			}
			script := out.String()
			if strings.TrimSpace(script) == "" {
				t.Fatalf("runCompletion(%s) returned empty script", tc.shell)
			}
			for _, needle := range tc.contains {
				if !strings.Contains(script, needle) {
					t.Fatalf("%s script missing %q", tc.shell, needle)
				}
			}

			bin, err := exec.LookPath(tc.shell)
			if err != nil {
				t.Logf("%s not available; skipping syntax check", tc.shell)
				return
			}
			scriptPath := filepath.Join(t.TempDir(), "completion."+tc.shell)
			if err := os.WriteFile(scriptPath, []byte(script), 0o600); err != nil {
				t.Fatalf("write %s script: %v", tc.shell, err)
			}
			cmd := exec.Command(bin, tc.syntaxArg, scriptPath)
			if output, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%s %s failed: %v\n%s", tc.shell, tc.syntaxArg, err, output)
			}
		})
	}
}

func TestRunCompletionRejectsInvalidShells(t *testing.T) {
	for _, args := range [][]string{nil, {}, {"bash", "extra"}, {"powershell"}} {
		var out bytes.Buffer
		if err := runCompletion(args, &out); err == nil {
			t.Fatalf("runCompletion(%q) expected error", args)
		}
	}
}

func TestBashCompletionFunctionInvokesInternalComplete(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not available")
	}

	tempDir := t.TempDir()
	logPath := filepath.Join(tempDir, "args.log")
	fakeBin := filepath.Join(tempDir, "agy-account")
	fakeScript := "#!/bin/sh\nfor arg in \"$@\"; do printf '<%s>\\n' \"$arg\"; done > \"$FAKE_LOG\"\nprintf 'switch\\nconfig\\n'\n"
	if err := os.WriteFile(fakeBin, []byte(fakeScript), 0o755); err != nil {
		t.Fatalf("write fake agy-account: %v", err)
	}
	t.Setenv("PATH", tempDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_LOG", logPath)

	var script bytes.Buffer
	if err := runCompletion([]string{"bash"}, &script); err != nil {
		t.Fatalf("runCompletion(bash): %v", err)
	}
	scriptPath := filepath.Join(tempDir, "agy-account.bash")
	if err := os.WriteFile(scriptPath, script.Bytes(), 0o600); err != nil {
		t.Fatalf("write bash script: %v", err)
	}

	cmd := exec.Command(bash, "-c", `
set -e
source "$1"
COMP_WORDS=(agy-account switch "")
COMP_CWORD=2
_agy_account_complete
printf '%s\n' "${COMPREPLY[@]}"
`, "bash-test", scriptPath)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("bash completion function failed: %v\n%s", err, output)
	}
	got := strings.Fields(string(output))
	if len(got) != 2 {
		t.Fatalf("bash completion candidates = %v, want 2 candidates", got)
	}
	requireCompletionCandidates(t, got, "config", "switch")

	logged, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read fake agy-account log: %v", err)
	}
	if string(logged) != "<__complete>\n<switch>\n<>\n" {
		t.Fatalf("unexpected __complete args:\n%s", logged)
	}
}

func TestRunCompleteStaticSuggestions(t *testing.T) {
	isolateMissingCompletionStore(t)

	top := completionOutput(t, "")
	requireCompletionCandidates(t, top,
		"save", "login", "list", "ls", "status", "config",
		"switch", "use", "next", "continue", "resume", "handoff",
		"backup", "backups", "export", "import", "doctor", "stats",
		"edit", "disable", "enable", "remove", "rm", "delete",
		"rename", "mv", "usage", "mcp", "hook", "completion",
		"version", "help",
	)
	requireNoCompletionCandidate(t, top, "__complete")

	requireExactCompletionCandidates(t, completionOutput(t, "sw"), "switch")
	requireCompletionCandidates(t, completionOutput(t, "-"), "-h", "--help", "-v", "--version")

	requireCompletionCandidates(t, completionOutput(t, "switch", "--"),
		"--back", "--restart", "--no-restart", "--force-restart", "--wait-restart", "--strict", "--json",
	)
	requireNoCompletionCandidate(t, completionOutput(t, "switch", "--"), "--save-as", "--verbose")

	requireCompletionCandidates(t, completionOutput(t, "ls", "--"), "--json", "--verbose")
	requireCompletionCandidates(t, completionOutput(t, "use", "--"), "--back", "--strict", "--json")

	requireCompletionCandidates(t, completionOutput(t, "config", "--"),
		"--group", "--min-quota", "--restart", "--reset", "--json",
	)
	requireNoCompletionCandidate(t, completionOutput(t, "config", "--"), "--no-restart", "--wait-restart")
	requireExactCompletionCandidates(t, completionOutput(t, "config", "--group", ""), "gemini", "3p", "all")
	requireExactCompletionCandidates(t, completionOutput(t, "config", "--group", "g"), "gemini")
	requireExactCompletionCandidates(t, completionOutput(t, "config", "--group=3"), "--group=3p")
	requireExactCompletionCandidates(t, completionOutput(t, "config", "--restart", ""), "auto", "wait", "never")
	requireExactCompletionCandidates(t, completionOutput(t, "config", "--restart=w"), "--restart=wait")
	requireExactCompletionCandidates(t, completionOutput(t, "config", "--min-quota", ""))

	requireExactCompletionCandidates(t, completionOutput(t, "next", "--group", ""), "gemini", "3p", "all")
	requireExactCompletionCandidates(t, completionOutput(t, "continue", "--group", "3"), "3p")

	requireExactCompletionCandidates(t, completionOutput(t, "backup", ""), "list", "ls", "restore")
	requireExactCompletionCandidates(t, completionOutput(t, "backups", ""), "list", "ls", "restore")
	requireExactCompletionCandidates(t, completionOutput(t, "backup", "restore", ""), "latest")
	requireCompletionCandidates(t, completionOutput(t, "backup", "restore", "--"),
		"--save-as", "--restart", "--no-restart", "--force-restart", "--wait-restart", "--json",
	)
	requireNoCompletionCandidate(t, completionOutput(t, "backup", "restore", "--"), "--strict")
	requireExactCompletionCandidates(t, completionOutput(t, "backup", "list", "--"), "--json")

	requireExactCompletionCandidates(t, completionOutput(t, "completion", ""), "bash", "zsh", "fish")
	requireExactCompletionCandidates(t, completionOutput(t, "hook", ""), "session-start")

	requireCompletionCandidates(t, completionOutput(t, "continue", "-"),
		"-r", "--conversation", "--model", "--next", "--group", "--handoff", "--json",
	)
	requireCompletionCandidates(t, completionOutput(t, "save", ""), "--email", "--note", "--json")
	requireCompletionCandidates(t, completionOutput(t, "list", ""), "--json", "--verbose")
	requireExactCompletionCandidates(t, completionOutput(t, "disable", ""))
	requireExactCompletionCandidates(t, completionOutput(t, "unknown", ""))
}

func TestRunCompleteAliasSuggestions(t *testing.T) {
	storeDir := filepath.Join(t.TempDir(), "store")
	writeCompletionIndex(t, storeDir,
		completionTestAccount{Alias: "work", Priority: 10},
		completionTestAccount{Alias: "personal"},
		completionTestAccount{Alias: "disabled-one", Disabled: true},
	)
	t.Setenv("AGY_ACCOUNT_HOME", storeDir)

	allAliases := []string{"disabled-one", "personal", "work"}
	requireExactCompletionCandidates(t, completionOutput(t, "switch", ""), allAliases...)
	requireExactCompletionCandidates(t, completionOutput(t, "switch", "wo"), "work")
	requireExactCompletionCandidates(t, completionOutput(t, "use", "p"), "personal")
	requireExactCompletionCandidates(t, completionOutput(t, "continue", ""), allAliases...)
	requireExactCompletionCandidates(t, completionOutput(t, "resume", "pe"), "personal")
	requireExactCompletionCandidates(t, completionOutput(t, "edit", ""), allAliases...)
	requireExactCompletionCandidates(t, completionOutput(t, "disable", ""), allAliases...)
	requireExactCompletionCandidates(t, completionOutput(t, "disable", "w"), "work")
	requireExactCompletionCandidates(t, completionOutput(t, "enable", ""), allAliases...)
	requireExactCompletionCandidates(t, completionOutput(t, "remove", ""), allAliases...)
	requireExactCompletionCandidates(t, completionOutput(t, "rm", ""), allAliases...)
	requireExactCompletionCandidates(t, completionOutput(t, "delete", ""), allAliases...)
	requireExactCompletionCandidates(t, completionOutput(t, "rename", ""), allAliases...)
	requireExactCompletionCandidates(t, completionOutput(t, "mv", "p"), "personal")
	requireExactCompletionCandidates(t, completionOutput(t, "rename", "work", ""))

	requireExactCompletionCandidates(t, completionOutput(t, "handoff", "--target", ""), allAliases...)
	requireExactCompletionCandidates(t, completionOutput(t, "handoff", "--target=wo"), "--target=work")
	requireExactCompletionCandidates(t, completionOutput(t, "export", "--aliases", ""), allAliases...)
	requireExactCompletionCandidates(t, completionOutput(t, "export", "--aliases", "wo"), "work")
	requireExactCompletionCandidates(t, completionOutput(t, "export", "--aliases", "work,p"), "work,personal")
	requireExactCompletionCandidates(t, completionOutput(t, "export", "--aliases=work,p"), "--aliases=work,personal")

	// Flags that already supply an alias target suppress positional alias suggestions.
	requireNoCompletionCandidate(t, completionOutput(t, "switch", "--back", ""), allAliases...)
	requireNoCompletionCandidate(t, completionOutput(t, "continue", "--next", ""), allAliases...)
	requireNoCompletionCandidate(t, completionOutput(t, "save", ""), allAliases...)
	requireNoCompletionCandidate(t, completionOutput(t, "login", ""), allAliases...)
	requireNoCompletionCandidate(t, completionOutput(t, "backup", "restore", ""), allAliases...)

	// Value-taking flags without alias vocabulary do not leak alias suggestions.
	requireExactCompletionCandidates(t, completionOutput(t, "edit", "--note", ""))

	// Positional alias is already present: fall back to flags, not more aliases.
	requireNoCompletionCandidate(t, completionOutput(t, "switch", "work", ""), allAliases...)
	requireCompletionCandidates(t, completionOutput(t, "switch", "work", ""), "--back", "--json")
	requireNoCompletionCandidate(t, completionOutput(t, "edit", "work", ""), allAliases...)
	requireCompletionCandidates(t, completionOutput(t, "edit", "work", ""), "--json", "--priority")
}

func TestRunCompleteReadsOnlySavedAliases(t *testing.T) {
	storeDir := filepath.Join(t.TempDir(), "store")
	writeCompletionIndex(t, storeDir,
		completionTestAccount{Alias: "work"},
		completionTestAccount{Alias: "personal"},
	)
	lockPath := filepath.Join(storeDir, ".lock")
	if err := os.WriteFile(lockPath, nil, 0o600); err != nil {
		t.Fatalf("create lock: %v", err)
	}

	beforeEntries, err := os.ReadDir(storeDir)
	if err != nil {
		t.Fatalf("read store dir before: %v", err)
	}
	beforeIndex, err := os.ReadFile(filepath.Join(storeDir, "index.json"))
	if err != nil {
		t.Fatalf("read index before: %v", err)
	}

	// Fake external helpers so any keyring or agy invocation leaves a marker.
	binDir := filepath.Join(t.TempDir(), "bin")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatalf("mkdir fake bin: %v", err)
	}
	markerDir := filepath.Join(t.TempDir(), "markers")
	if err := os.MkdirAll(markerDir, 0o700); err != nil {
		t.Fatalf("mkdir markers: %v", err)
	}
	for _, name := range []string{"agy", "secret-tool", "security"} {
		script := "#!/bin/sh\ntouch \"$MARKER_DIR/" + name + "\"\nexit 1\n"
		if err := os.WriteFile(filepath.Join(binDir, name), []byte(script), 0o755); err != nil {
			t.Fatalf("write fake %s: %v", name, err)
		}
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("MARKER_DIR", markerDir)
	t.Setenv("AGY_ACCOUNT_HOME", storeDir)

	got := completionOutput(t, "switch", "")
	requireExactCompletionCandidates(t, got, "personal", "work")

	afterEntries, err := os.ReadDir(storeDir)
	if err != nil {
		t.Fatalf("read store dir after: %v", err)
	}
	if len(beforeEntries) != len(afterEntries) {
		t.Fatalf("store directory changed: before=%d entries, after=%d entries", len(beforeEntries), len(afterEntries))
	}
	for i := range beforeEntries {
		if beforeEntries[i].Name() != afterEntries[i].Name() {
			t.Fatalf("store entry changed: before=%q after=%q", beforeEntries[i].Name(), afterEntries[i].Name())
		}
	}
	afterIndex, err := os.ReadFile(filepath.Join(storeDir, "index.json"))
	if err != nil {
		t.Fatalf("read index after: %v", err)
	}
	if !bytes.Equal(beforeIndex, afterIndex) {
		t.Fatalf("index.json was modified by completion")
	}
	for _, path := range []string{
		filepath.Join(storeDir, "encryption.key"),
		filepath.Join(storeDir, "accounts"),
		filepath.Join(storeDir, "backups"),
	} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("completion unexpectedly created %s", path)
		}
	}
	markers, err := os.ReadDir(markerDir)
	if err != nil {
		t.Fatalf("read markers: %v", err)
	}
	if len(markers) != 0 {
		t.Fatalf("completion invoked external helpers: %v", markers)
	}
}

func TestRunCompleteMissingOrMalformedStoreIsSafe(t *testing.T) {
	missingDir := filepath.Join(t.TempDir(), "missing-store")
	t.Setenv("AGY_ACCOUNT_HOME", missingDir)
	requireCompletionCandidates(t, completionOutput(t, "switch", ""), "--back", "--json")
	if _, err := os.Stat(missingDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("completion created missing store dir: %v", err)
	}
	requireExactCompletionCandidates(t, completionOutput(t, "config", "--group", ""), "gemini", "3p", "all")

	malformedDir := filepath.Join(t.TempDir(), "malformed-store")
	if err := os.MkdirAll(malformedDir, 0o700); err != nil {
		t.Fatalf("mkdir malformed store: %v", err)
	}
	if err := os.WriteFile(filepath.Join(malformedDir, "index.json"), []byte("{not-json"), 0o600); err != nil {
		t.Fatalf("write malformed index: %v", err)
	}
	t.Setenv("AGY_ACCOUNT_HOME", malformedDir)
	requireCompletionCandidates(t, completionOutput(t, "switch", ""), "--back", "--json")
	requireExactCompletionCandidates(t, completionOutput(t, "config", "--restart", ""), "auto", "wait", "never")
}

type errorWriter struct{}

func (errorWriter) Write([]byte) (int, error) {
	return 0, errors.New("write failed")
}

func TestCompletionWriteErrors(t *testing.T) {
	isolateMissingCompletionStore(t)
	if err := runComplete([]string{""}, errorWriter{}); err == nil {
		t.Fatal("runComplete expected write error")
	}
	if err := runCompletion([]string{"bash"}, errorWriter{}); err == nil {
		t.Fatal("runCompletion expected write error")
	}
}
