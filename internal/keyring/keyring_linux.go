//go:build linux

package keyring

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

const secretToolTimeout = 4 * time.Second
const probeAccountName = "__agy_account_probe__"

type linuxSecretService struct{}

// NewPlatformBackend returns the Linux Secret Service backend backed by `secret-tool`.
func NewPlatformBackend() Backend {
	return &linuxSecretService{}
}

func (l *linuxSecretService) Name() string {
	return "linux-secret-service"
}

func (l *linuxSecretService) Available() bool {
	if _, err := exec.LookPath("secret-tool"); err != nil {
		return false
	}
	if strings.TrimSpace(os.Getenv("DBUS_SESSION_BUS_ADDRESS")) != "" {
		return true
	}
	busPath := "/run/user/" + strconv.Itoa(os.Getuid()) + "/bus"
	_, err := os.Stat(busPath)
	return err == nil
}

// Probe performs a read-only lookup to verify the Secret Service daemon is reachable and unlocked.
func (l *linuxSecretService) Probe(ctx context.Context) error {
	_, err := l.lookup(ctx, "service", DefaultService, "username", probeAccountName)
	if err == nil || errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

func (l *linuxSecretService) Get(ctx context.Context, service, account string) ([]byte, error) {
	// Match Secret Service attribute convention ("service" + "username"),
	// falling back to ("service" + "account").
	if val, err := l.lookup(ctx, "service", service, "username", account); err == nil {
		return val, nil
	} else if err != ErrNotFound {
		return nil, err
	}

	return l.lookup(ctx, "service", service, "account", account)
}

func (l *linuxSecretService) lookup(ctx context.Context, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, secretToolTimeout)
	defer cancel()

	cmdArgs := append([]string{"lookup"}, args...)
	cmd := exec.CommandContext(ctx, "secret-tool", cmdArgs...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	raw := bytes.TrimRight(stdout.Bytes(), "\r\n")
	if err != nil {
		errMsg := strings.TrimSpace(stderr.String())
		if errMsg == "" && len(raw) == 0 && ctx.Err() == nil {
			return nil, ErrNotFound
		}
		return nil, wrapLinuxSecretError("secret-tool lookup", ctx, err, errMsg)
	}
	if len(raw) == 0 {
		return nil, ErrNotFound
	}
	return raw, nil
}

func (l *linuxSecretService) Set(ctx context.Context, service, account string, secret []byte) error {
	ctx, cancel := context.WithTimeout(ctx, secretToolTimeout)
	defer cancel()

	cmd := exec.CommandContext(
		ctx,
		"secret-tool",
		"store",
		"--label", "Antigravity CLI",
		"service", service,
		"username", account,
	)
	cmd.Stdin = bytes.NewReader(secret)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return wrapLinuxSecretError("secret-tool store", ctx, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (l *linuxSecretService) Delete(ctx context.Context, service, account string) error {
	ctx, cancel := context.WithTimeout(ctx, secretToolTimeout)
	defer cancel()

	cmd := exec.CommandContext(
		ctx,
		"secret-tool",
		"clear",
		"service", service,
		"username", account,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return wrapLinuxSecretError("secret-tool clear", ctx, err, strings.TrimSpace(string(out)))
	}

	// Best-effort clear of alternate attribute key.
	_ = exec.CommandContext(
		ctx,
		"secret-tool",
		"clear",
		"service", service,
		"account", account,
	).Run()

	return nil
}

func wrapLinuxSecretError(op string, ctx context.Context, err error, detail string) error {
	if ctx.Err() != nil {
		return fmt.Errorf("%s: %w (%v)", op, ErrKeyringLocked, ctx.Err())
	}
	lower := strings.ToLower(detail)
	if strings.Contains(lower, "the name is not activatable") ||
		strings.Contains(lower, "org.freedesktop.dbus.error.serviceunknown") ||
		(strings.Contains(lower, "org.freedesktop.secrets") && strings.Contains(lower, "not provided by any .service")) {
		return fmt.Errorf("%s: %w (%s)", op, ErrKeyringUnavailable, detail)
	}
	for _, needle := range []string{
		"locked",
		"cannot autolaunch d-bus",
		"org.freedesktop.secrets",
		"no such interface",
		"dismissed",
		"prompt",
		"not provided by any .service",
	} {
		if strings.Contains(lower, needle) {
			return fmt.Errorf("%s: %w (%s)", op, ErrKeyringLocked, detail)
		}
	}
	if detail != "" {
		return fmt.Errorf("%s: %w (%s)", op, err, detail)
	}
	return fmt.Errorf("%s: %w", op, err)
}
