package agy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

const defaultBinary = "agy"

// Client wraps official agy CLI commands.
type Client struct {
	Binary string
}

// LoginStatusResult describes the result of `agy login --status`.
type LoginStatusResult struct {
	SignedIn bool   `json:"signed_in"`
	Output   string `json:"output"`
}

// ServerStatusResult describes the result of `agy server status`.
type ServerStatusResult struct {
	Running bool   `json:"running"`
	Output  string `json:"output"`
}

// LaunchOptions configures launching an interactive agy CLI session.
type LaunchOptions struct {
	Continue          bool
	ConversationID    string
	Model             string
	PromptInteractive string
}

// BuildLaunchArgs converts LaunchOptions into agy CLI arguments.
func BuildLaunchArgs(opts LaunchOptions) []string {
	args := []string{}
	if strings.TrimSpace(opts.Model) != "" {
		args = append(args, "--model", strings.TrimSpace(opts.Model))
	}
	switch {
	case strings.TrimSpace(opts.PromptInteractive) != "":
		args = append(args, "-i", strings.TrimSpace(opts.PromptInteractive))
	case strings.TrimSpace(opts.ConversationID) != "":
		args = append(args, "-r", strings.TrimSpace(opts.ConversationID))
	case opts.Continue:
		args = append(args, "-c")
	}
	return args
}

// FormatCommand builds a copyable POSIX shell command for display, not execution.
func FormatCommand(binary string, args []string) string {
	quote := func(word string) string {
		safe := word != "" && strings.IndexFunc(word, func(r rune) bool {
			return !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') ||
				strings.ContainsRune("_./:-", r))
		}) < 0
		if safe {
			return word
		}
		return "'" + strings.ReplaceAll(word, "'", "'\"'\"'") + "'"
	}
	words := make([]string, 0, 1+len(args))
	words = append(words, quote(binary))
	for _, arg := range args {
		words = append(words, quote(arg))
	}
	return strings.Join(words, " ")
}

// Launch starts an interactive agy session attached to the current terminal.
func (c *Client) Launch(ctx context.Context, opts LaunchOptions) error {
	args := BuildLaunchArgs(opts)
	cmd := exec.CommandContext(ctx, c.Binary, args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("running %q: %w", c.Binary+" "+strings.Join(args, " "), err)
	}
	return nil
}

// NewClient constructs a Client using the configured binary or "agy".
func NewClient(binary string) *Client {
	if strings.TrimSpace(binary) == "" {
		binary = defaultBinary
	}
	return &Client{Binary: binary}
}

// Version returns the first line of `agy --version`.
func (c *Client) Version(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	out, err := exec.CommandContext(ctx, c.Binary, "--version").CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		if text != "" {
			return "", fmt.Errorf("checking agy version: %w (%s)", err, text)
		}
		return "", fmt.Errorf("checking agy version: %w", err)
	}
	for _, line := range strings.Split(text, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			return trimmed, nil
		}
	}
	return "", nil
}

// Login runs `agy login` interactively attached to the terminal stdio.
func (c *Client) Login(ctx context.Context, noBrowser bool) error {
	args := []string{"login"}
	if noBrowser {
		args = append(args, "--no-browser")
	}
	cmd := exec.CommandContext(ctx, c.Binary, args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("running %q: %w", c.Binary+" "+strings.Join(args, " "), err)
	}
	return nil
}

// Logout runs `agy logout`.
func (c *Client) Logout(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	out, err := exec.CommandContext(ctx, c.Binary, "logout").CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		return text, fmt.Errorf("running agy logout: %w (%s)", err, text)
	}
	return text, nil
}

// LoginStatus checks `agy login --status`.
func (c *Client) LoginStatus(ctx context.Context) (*LoginStatusResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	out, err := exec.CommandContext(ctx, c.Binary, "login", "--status").CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err == nil {
		return &LoginStatusResult{
			SignedIn: true,
			Output:   text,
		}, nil
	}

	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return &LoginStatusResult{
			SignedIn: false,
			Output:   text,
		}, nil
	}
	return nil, fmt.Errorf("checking agy login status: %w", err)
}

// Usage runs `agy usage` with optional JSON output.
func (c *Client) Usage(ctx context.Context, asJSON bool) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	args := []string{"usage"}
	if asJSON {
		args = append(args, "--json")
	}

	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, c.Binary, args...)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	cmd.WaitDelay = 2 * time.Second
	err := cmd.Run()

	out := strings.TrimSpace(stdout.String())
	errOut := strings.TrimSpace(stderr.String())
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if errOut != "" {
			return "", fmt.Errorf("running agy usage: %w (%s)", err, errOut)
		}
		return "", fmt.Errorf("running agy usage: %w", err)
	}

	if asJSON && out != "" && json.Valid([]byte(out)) {
		return out, nil
	}
	if out != "" {
		return out, nil
	}
	return errOut, nil
}

// ServerStatus checks `agy server status`.
func (c *Client) ServerStatus(ctx context.Context) (*ServerStatusResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	out, err := exec.CommandContext(ctx, c.Binary, "server", "status").CombinedOutput()
	text := strings.TrimSpace(string(out))
	if ctx.Err() != nil {
		return nil, fmt.Errorf("checking agy server status: %w", ctx.Err())
	}
	for _, line := range strings.Split(strings.ToLower(text), "\n") {
		status := strings.TrimSpace(line)
		status = strings.TrimSpace(strings.TrimPrefix(status, "status:"))
		switch status {
		case "inactive", "stopped", "not running", "server is not running", "agy server is not running":
			return &ServerStatusResult{Output: text}, nil
		case "active", "running", "server is running", "agy server is running":
			if err == nil {
				return &ServerStatusResult{Running: true, Output: text}, nil
			}
		}
	}
	if err != nil {
		return nil, fmt.Errorf("checking agy server status: %w (%s)", err, text)
	}
	return nil, errors.New("unrecognized agy server status output")
}

// ServerRestart runs `agy server restart`.
func (c *Client) ServerRestart(ctx context.Context, force bool) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	args := []string{"server", "restart"}
	if force {
		args = append(args, "--force")
	}

	out, err := exec.CommandContext(ctx, c.Binary, args...).CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		return text, fmt.Errorf("restarting agy server: %w (%s)", err, text)
	}
	return text, nil
}

// ServerRestartWait runs `agy server restart --wait`, blocking until active turns finish.
func (c *Client) ServerRestartWait(ctx context.Context) (string, error) {
	out, err := exec.CommandContext(ctx, c.Binary, "server", "restart", "--wait").CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		return text, fmt.Errorf("restarting agy server (--wait): %w (%s)", err, text)
	}
	return text, nil
}

// StartDetachedServerRestartWait launches `agy server restart --wait` in a detached background
// session so an MCP call inside an active turn can schedule a safe restart without killing itself.
func (c *Client) StartDetachedServerRestartWait() (int, error) {
	cmd := exec.Command(c.Binary, "server", "restart", "--wait")
	configureDetachedCmd(cmd)
	if err := cmd.Start(); err != nil {
		return 0, fmt.Errorf("starting detached agy server restart --wait: %w", err)
	}
	pid := cmd.Process.Pid
	go func() {
		_ = cmd.Wait()
	}()
	return pid, nil
}
