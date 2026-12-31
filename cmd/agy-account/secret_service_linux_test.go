package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agy-account/internal/keyring"
	"agy-account/internal/store"
)

func TestContinueWithMissingOrLockedSecretService(t *testing.T) {
	for _, tc := range []struct {
		name, failure string
		wantLaunch    bool
	}{
		{name: "missing", failure: "The name is not activatable", wantLaunch: true},
		{name: "locked", failure: "collection is locked"},
		{name: "unknown", failure: "D-Bus call failed unexpectedly"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			forceEnglish(t)
			dir := t.TempDir()
			live := filepath.Join(dir, "unified-token")
			log := filepath.Join(dir, "launch-log")
			t.Setenv("HOME", dir)
			t.Setenv("PATH", dir)
			t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path="+filepath.Join(dir, "unused-bus"))
			t.Setenv("AGY_ACCOUNT_HOME", filepath.Join(dir, "store"))
			t.Setenv("AGY_ACCOUNT_KEY_BACKEND", "")
			t.Setenv("AGY_ACCOUNT_AUTO_RESTART", "")
			t.Setenv("AGY_TOKEN_FILE", filepath.Join(dir, "legacy-token"))
			t.Setenv("AGY_UNIFIED_SESSION_FILE", filepath.Join(dir, "unified-marker"))
			t.Setenv("AGY_UNIFIED_TOKEN_FILE", live)
			t.Setenv("FIXTURE_SECRET_ERROR", tc.failure)
			t.Setenv("FIXTURE_AGY_LOG", log)
			write := func(name, content string, mode os.FileMode) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(dir, name), []byte(content), mode); err != nil {
					t.Fatal(err)
				}
			}
			write("secret-tool", "#!/bin/sh\nprintf 'secret-tool: %s\\n' \"$FIXTURE_SECRET_ERROR\" >&2\nexit 1\n", 0o700)
			write("agy", `#!/bin/sh
case "$*" in
    'server status') echo 'Status: running';;
    'server restart'|'-c') printf '%s\n' "$*" >> "$FIXTURE_AGY_LOG";;
    *) exit 11;;
esac
`, 0o700)
			write("unified-token", `{"email":"old@example.invalid","token":"old-fixture"}`, 0o600)
			st, err := store.Open("")
			if err != nil {
				t.Fatal(err)
			}
			target := []byte(`{"email":"new@example.invalid","token":"new-fixture"}`)
			if _, err := st.Save("target", "", "", &keyring.LiveCredential{UnifiedToken: target}); err != nil {
				t.Fatal(err)
			}
			var out, diagnostics bytes.Buffer
			err = run(context.Background(), []string{"continue", "target"}, &out, &diagnostics)
			moves, readErr := os.ReadFile(log)
			if readErr != nil {
				t.Fatal(readErr)
			}
			output := out.String() + diagnostics.String()
			if tc.wantLaunch {
				if err != nil || string(moves) != "server restart\n-c\n" {
					t.Fatalf("continue did not reach agy: err=%v actions=%q output=%s", err, moves, output)
				}
				if !strings.Contains(output, "using local credential files") || strings.Contains(output, "unconfirmed") {
					t.Fatalf("expected file fallback without warning about account activation: %s", output)
				}
			} else if err == nil || string(moves) != "server restart\n" {
				t.Fatalf("unverified credentials must block launch: err=%v actions=%q output=%s", err, moves, output)
			}
			got, err := os.ReadFile(live)
			if err != nil || !bytes.Equal(got, target) {
				t.Fatalf("target credential file was not written: %v", err)
			}
		})
	}
}
