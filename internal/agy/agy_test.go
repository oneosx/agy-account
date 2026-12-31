//go:build linux || darwin

package agy

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestServerStatusDistinguishesInactiveFromFailure(t *testing.T) {
	for _, tc := range []struct {
		name, script string
		running      bool
		fail         bool
	}{
		{name: "inactive", script: "echo 'Status: inactive'"},
		{name: "active", script: "echo 'Status: running'; echo 'PID: 12'", running: true},
		{name: "unknown", script: "echo 'unrecognized output'", fail: true},
		{name: "failure", script: "echo 'cannot read server config' >&2; exit 1", fail: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bin := filepath.Join(t.TempDir(), "agy")
			if err := os.WriteFile(bin, []byte("#!/bin/sh\n"+tc.script+"\n"), 0o700); err != nil {
				t.Fatal(err)
			}
			status, err := NewClient(bin).ServerStatus(context.Background())
			if tc.fail {
				if err == nil {
					t.Fatalf("indeterminate status was reported as known: %+v", status)
				}
				return
			}
			if err != nil || status.Running != tc.running {
				t.Fatalf("status=%+v err=%v, want running=%t", status, err, tc.running)
			}
		})
	}
}

func TestFormatCommandPreservesShellArguments(t *testing.T) {
	args := []string{"Gemini Model", "check $PWD and last user's notes", ""}
	command := FormatCommand("printf", append([]string{"%s\n"}, args...))
	out, err := exec.Command("/bin/sh", "-c", command).Output()
	if err != nil || string(out) != strings.Join(args, "\n")+"\n" {
		t.Fatalf("command %s did not round-trip: %q, %v", command, out, err)
	}
}
