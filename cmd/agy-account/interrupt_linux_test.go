//go:build linux

package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"agy-account/internal/keyring"
	"agy-account/internal/store"
)

func TestInterruptChild(t *testing.T) {
	if os.Getenv("AGY_ACCOUNT_INTERRUPT_FIXTURE") != "1" {
		return
	}
	for i, arg := range os.Args {
		if arg == "--" {
			os.Args = append([]string{"agy-account"}, os.Args[i+1:]...)
			main()
			os.Exit(0)
		}
	}
	os.Exit(3)
}

func TestInterruptRestoresLocalLogin(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
	}{
		{name: "batch", args: []string{"usage", "--all", "--force"}},
		{name: "login", args: []string{"login", "new", "--no-browser"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			st, err := store.Open(filepath.Join(tmp, "store"))
			if err != nil {
				t.Fatal(err)
			}
			old := []byte(`{"email":"old@example.invalid","token":"old-fixture"}`)
			other := []byte(`{"email":"other@example.invalid","token":"other-fixture"}`)
			if _, err := st.Save("other", "", "", &keyring.LiveCredential{FileMirror: other}); err != nil {
				t.Fatal(err)
			}
			live := filepath.Join(tmp, "live")
			ready := filepath.Join(tmp, "ready")
			if err := os.WriteFile(live, old, 0o600); err != nil {
				t.Fatal(err)
			}
			fake := "#!/bin/sh\ncase \"$1\" in usage|login) : > \"$READY\"; exec /bin/sleep 30;; *) exit 17;; esac\n"
			if err := os.WriteFile(filepath.Join(tmp, "agy"), []byte(fake), 0o700); err != nil {
				t.Fatal(err)
			}
			args := append([]string{"-test.run=^TestInterruptChild$", "--"}, tc.args...)
			cmd := exec.Command(os.Args[0], args...)
			cmd.Env = []string{
				"PATH=" + tmp, "HOME=" + tmp, "AGY_ACCOUNT_HOME=" + st.BaseDir,
				"AGY_ACCOUNT_KEY_BACKEND=file", "AGY_ACCOUNT_LANG=en", "AGY_ACCOUNT_INTERRUPT_FIXTURE=1",
				"READY=" + ready, "AGY_TOKEN_FILE=" + live,
			}
			cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			var output bytes.Buffer
			cmd.Stdout, cmd.Stderr = &output, &output
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			exited := false
			defer func() {
				if !exited {
					_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
					<-done
				}
			}()
			for until := time.Now().Add(10 * time.Second); ; time.Sleep(15 * time.Millisecond) {
				if _, err := os.Stat(ready); err == nil {
					break
				}
				select {
				case err := <-done:
					exited = true
					t.Fatalf("CLI exited before reaching fake agy: %v, %s", err, output.String())
				default:
				}
				if time.Now().After(until) {
					t.Fatal("fake agy did not signal readiness")
				}
			}
			got, err := os.ReadFile(live)
			if tc.name == "login" && !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("expected local login cleared while browser login runs: %v", err)
			}
			if tc.name == "batch" && (err != nil || !bytes.Equal(got, other)) {
				t.Fatalf("expected temporary account during batch: %v", err)
			}
			if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGINT); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-done:
				exited = true
				var exit *exec.ExitError
				if !errors.As(err, &exit) || exit.ExitCode() != 1 {
					t.Fatalf("expected handled cancellation, got %v: %s", err, output.String())
				}
			case <-time.After(10 * time.Second):
				t.Fatal("CLI did not finish rollback after SIGINT")
			}
			got, err = os.ReadFile(live)
			if err != nil || !bytes.Equal(got, old) {
				t.Fatalf("original account not restored: %v; %s", err, output.String())
			}
		})
	}
}
