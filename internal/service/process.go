package service

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ActiveProcessInfo summarizes running `agy` CLI processes that may hold credentials in memory.
type ActiveProcessInfo struct {
	Count         int   `json:"count"`
	PIDs          []int `json:"pids,omitempty"`
	ServerPIDs    []int `json:"server_pids,omitempty"`
	CustomDirPIDs []int `json:"custom_dir_pids,omitempty"`
}

// IsHeadlessSession reports whether the current terminal appears to be a remote SSH
// or headless Linux session where opening a local browser is unlikely to succeed.
func IsHeadlessSession() bool {
	return isHeadlessEnv(runtime.GOOS, os.Getenv)
}

func isHeadlessEnv(goos string, getenv func(string) string) bool {
	inSSH := strings.TrimSpace(getenv("SSH_CONNECTION")) != "" ||
		strings.TrimSpace(getenv("SSH_TTY")) != "" ||
		strings.TrimSpace(getenv("SSH_CLIENT")) != ""
	if goos == "linux" {
		noDisplay := strings.TrimSpace(getenv("DISPLAY")) == "" &&
			strings.TrimSpace(getenv("WAYLAND_DISPLAY")) == ""
		return inSSH || noDisplay
	}
	return inSSH
}

// DetectActiveAgyProcesses scans running OS processes for interactive/server `agy` instances,
// excluding `agy-account` and short-lived diagnostic subcommands.
func DetectActiveAgyProcesses(ctx context.Context) ActiveProcessInfo {
	switch runtime.GOOS {
	case "linux":
		return detectLinuxAgyProcesses()
	case "darwin":
		return detectDarwinAgyProcesses(ctx)
	default:
		return ActiveProcessInfo{}
	}
}

func detectLinuxAgyProcesses() ActiveProcessInfo {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return ActiveProcessInfo{}
	}
	selfPID := os.Getpid()
	pids := []int{}
	serverPIDs := []int{}
	customDirPIDs := []int{}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 0 || pid == selfPID {
			continue
		}
		rawCmdline, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "cmdline"))
		if err != nil || len(rawCmdline) == 0 {
			continue
		}
		args := splitNullArgs(rawCmdline)
		if isActiveAgyCommand(args) {
			pids = append(pids, pid)
			if isAgyServerCommand(args) {
				serverPIDs = append(serverPIDs, pid)
			}
			if hasCustomProfileDirFlag(args) {
				customDirPIDs = append(customDirPIDs, pid)
			}
		}
	}
	slices.Sort(pids)
	slices.Sort(serverPIDs)
	slices.Sort(customDirPIDs)
	return ActiveProcessInfo{
		Count:         len(pids),
		PIDs:          pids,
		ServerPIDs:    serverPIDs,
		CustomDirPIDs: customDirPIDs,
	}
}

func detectDarwinAgyProcesses(ctx context.Context) ActiveProcessInfo {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	out, err := exec.CommandContext(ctx, "ps", "-axo", "pid=,args=").Output()
	if err != nil {
		return ActiveProcessInfo{}
	}
	selfPID := os.Getpid()
	pids := []int{}
	serverPIDs := []int{}
	customDirPIDs := []int{}
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		pid, err := strconv.Atoi(fields[0])
		if err != nil || pid <= 0 || pid == selfPID {
			continue
		}
		args := fields[1:]
		if isActiveAgyCommand(args) {
			pids = append(pids, pid)
			if isAgyServerCommand(args) {
				serverPIDs = append(serverPIDs, pid)
			}
			if hasCustomProfileDirFlag(args) {
				customDirPIDs = append(customDirPIDs, pid)
			}
		}
	}
	slices.Sort(pids)
	slices.Sort(serverPIDs)
	slices.Sort(customDirPIDs)
	return ActiveProcessInfo{
		Count:         len(pids),
		PIDs:          pids,
		ServerPIDs:    serverPIDs,
		CustomDirPIDs: customDirPIDs,
	}
}

func splitNullArgs(raw []byte) []string {
	parts := bytes.Split(raw, []byte{0})
	args := make([]string, 0, len(parts))
	for _, p := range parts {
		if len(p) == 0 {
			continue
		}
		args = append(args, string(p))
	}
	return args
}

// isActiveAgyCommand returns true when argv represents an actual `agy` binary process
// (not `agy-account` and not transient helper subcommands like `usage` or `login --status`).
func isActiveAgyCommand(args []string) bool {
	if len(args) == 0 {
		return false
	}
	base := filepath.Base(strings.TrimSpace(args[0]))
	if base != "agy" {
		return false
	}
	if len(args) >= 2 {
		sub := strings.TrimSpace(args[1])
		switch sub {
		case "usage", "login", "logout", "version", "--version", "help", "--help", "plugin":
			return false
		case "server":
			if len(args) >= 3 && (args[2] == "status" || args[2] == "stop" || args[2] == "restart") {
				return false
			}
		}
	}
	return true
}

func isAgyServerCommand(args []string) bool {
	return len(args) >= 2 && strings.TrimSpace(args[1]) == "server"
}

// hasCustomProfileDirFlag reports whether an `agy` invocation passes `--gemini-dir` or
// `--app-data-dir`. Upstream agy CLI shares a single global OS keyring slot regardless of
// these flags (google-antigravity/antigravity-cli#1610), which can cause concurrent token overwrites.
func hasCustomProfileDirFlag(args []string) bool {
	for _, raw := range args[1:] {
		arg := strings.TrimSpace(raw)
		if arg == "--gemini-dir" ||
			strings.HasPrefix(arg, "--gemini-dir=") ||
			arg == "--app-data-dir" ||
			strings.HasPrefix(arg, "--app-data-dir=") {
			return true
		}
	}
	return false
}
