//go:build darwin

package keyring

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	securityBin            = "/usr/bin/security"
	secItemNotFound        = 44
	secInteractionDisabled = 36
	keychainOpTimeout      = 8 * time.Second
)

type darwinKeychain struct{}

// NewPlatformBackend returns the macOS Keychain backend using /usr/bin/security.
func NewPlatformBackend() Backend {
	return &darwinKeychain{}
}

func (d *darwinKeychain) Name() string {
	return "macos-keychain"
}

func (d *darwinKeychain) Available() bool {
	_, err := exec.LookPath(securityBin)
	return err == nil
}

// Probe verifies that the default macOS login Keychain is accessible without prompting.
func (d *darwinKeychain) Probe(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, keychainOpTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, securityBin, "show-keychain-info")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return wrapDarwinKeychainError("security show-keychain-info", ctx, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (d *darwinKeychain) Get(ctx context.Context, service, account string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, keychainOpTimeout)
	defer cancel()

	cmd := exec.CommandContext(
		ctx,
		securityBin,
		"find-generic-password",
		"-s", service,
		"-a", account,
		"-w",
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == secItemNotFound {
			return nil, ErrNotFound
		}
		return nil, wrapDarwinKeychainError("security find-generic-password", ctx, err, strings.TrimSpace(stderr.String()))
	}

	raw := bytes.TrimRight(stdout.Bytes(), "\r\n")
	if len(raw) == 0 {
		return nil, ErrNotFound
	}

	// macOS `security -w` hex-encodes payloads that contain newlines or non-UTF8 bytes.
	if decoded, ok := maybeDecodeHexJSON(raw); ok {
		return decoded, nil
	}

	return raw, nil
}

func (d *darwinKeychain) Set(ctx context.Context, service, account string, secret []byte) error {
	ctx, cancel := context.WithTimeout(ctx, keychainOpTimeout)
	defer cancel()

	secretStr := string(secret)
	// Always use `security -i` via stdin so secrets never appear in process argv.
	// Use `-X <hex>` when the payload contains CR/LF or invalid UTF-8.
	var line string
	if !strings.ContainsAny(secretStr, "\r\n") && utf8ValidString(secretStr) {
		line = fmt.Sprintf(
			"add-generic-password -U -s %s -a %s -w %s\n",
			quoteSecurityArg(service),
			quoteSecurityArg(account),
			quoteSecurityArg(secretStr),
		)
	} else {
		line = fmt.Sprintf(
			"add-generic-password -U -s %s -a %s -X %s\n",
			quoteSecurityArg(service),
			quoteSecurityArg(account),
			quoteSecurityArg(hex.EncodeToString(secret)),
		)
	}

	cmd := exec.CommandContext(ctx, securityBin, "-i")
	cmd.Stdin = strings.NewReader(line)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return wrapDarwinKeychainError("security add-generic-password", ctx, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (d *darwinKeychain) Delete(ctx context.Context, service, account string) error {
	ctx, cancel := context.WithTimeout(ctx, keychainOpTimeout)
	defer cancel()

	cmd := exec.CommandContext(
		ctx,
		securityBin,
		"delete-generic-password",
		"-s", service,
		"-a", account,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == secItemNotFound {
			return ErrNotFound
		}
		return wrapDarwinKeychainError("security delete-generic-password", ctx, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func wrapDarwinKeychainError(op string, ctx context.Context, err error, detail string) error {
	if ctx.Err() != nil {
		return fmt.Errorf("%s: %w (%v)", op, ErrKeyringLocked, ctx.Err())
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == secInteractionDisabled {
		return fmt.Errorf("%s: %w (%s)", op, ErrKeyringLocked, detail)
	}
	lower := strings.ToLower(detail)
	for _, needle := range []string{
		"user interaction is not allowed",
		"keychain is locked",
		"errsecinteractionnotallowed",
		"errsecauthfailed",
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

func quoteSecurityArg(s string) string {
	escaped := strings.ReplaceAll(s, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `"`, `\"`)
	return `"` + escaped + `"`
}

func utf8ValidString(s string) bool {
	return utf8.ValidString(s)
}

func maybeDecodeHexJSON(raw []byte) ([]byte, bool) {
	if len(raw) < 4 || len(raw)%2 != 0 || bytes.HasPrefix(raw, []byte("{")) {
		return nil, false
	}
	decoded := make([]byte, hex.DecodedLen(len(raw)))
	n, err := hex.Decode(decoded, raw)
	if err != nil {
		return nil, false
	}
	decoded = decoded[:n]
	if json.Valid(decoded) {
		return decoded, true
	}
	return nil, false
}
