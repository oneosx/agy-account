package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestResolveSwitchServerOpts(t *testing.T) {
	t.Setenv("AGY_ACCOUNT_AUTO_RESTART", "")
	opts, err := resolveSwitchServerOpts(false, false, false, false, false)
	if err != nil || !opts.RestartServer || opts.ForceRestart || opts.WaitRestart {
		t.Fatalf("expected default auto-restart enabled, got opts=%+v err=%v", opts, err)
	}

	optsNoRestart, err := resolveSwitchServerOpts(false, true, false, false, true)
	if err != nil || optsNoRestart.RestartServer || !optsNoRestart.Strict {
		t.Fatalf("expected --no-restart to disable restart, got opts=%+v err=%v", optsNoRestart, err)
	}

	t.Setenv("AGY_ACCOUNT_AUTO_RESTART", "0")
	optsEnvOff, err := resolveSwitchServerOpts(false, false, false, false, false)
	if err != nil || optsEnvOff.RestartServer {
		t.Fatalf("expected AGY_ACCOUNT_AUTO_RESTART=0 to disable restart, got opts=%+v err=%v", optsEnvOff, err)
	}

	if _, err := resolveSwitchServerOpts(true, true, false, false, false); err == nil {
		t.Fatal("expected error combining --restart and --no-restart")
	}
}

func TestResolvePassphrasePipedMultiLine(t *testing.T) {
	t.Parallel()

	var stderr bytes.Buffer
	stdin := strings.NewReader("my-secret-pass\nmy-secret-pass\n")
	pass, err := resolvePassphrase("", true, stdin, &stderr)
	if err != nil {
		t.Fatalf("resolvePassphrase piped confirm: %v", err)
	}
	if pass != "my-secret-pass" {
		t.Fatalf("passphrase = %q, want my-secret-pass", pass)
	}

	var stderrMismatch bytes.Buffer
	mismatchIn := strings.NewReader("pass-one\npass-two\n")
	if _, err := resolvePassphrase("", true, mismatchIn, &stderrMismatch); err == nil {
		t.Fatal("expected mismatch error")
	}
}
