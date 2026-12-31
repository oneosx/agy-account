package service

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strings"

	"agy-account/internal/i18n"
	"agy-account/internal/keyring"
)

// DoctorCheck represents a single diagnostic check performed by `agy-account doctor`.
type DoctorCheck struct {
	Name    string `json:"name"`
	Status  string `json:"status"` // "ok", "warn", "error"
	Message string `json:"message"`
	Hint    string `json:"hint,omitempty"`
}

// DoctorReport summarizes environment, credential storage, store integrity, and server health.
type DoctorReport struct {
	OK         bool          `json:"ok"`
	OS         string        `json:"os"`
	Arch       string        `json:"arch"`
	AgyVersion string        `json:"agy_version,omitempty"`
	Checks     []DoctorCheck `json:"checks"`
	Summary    string        `json:"summary"`
}

// Doctor runs end-to-end health checks across agy binary, credential layers, encrypted store, and server.
func (s *Service) Doctor(ctx context.Context) (*DoctorReport, error) {
	report := &DoctorReport{
		OK:     true,
		OS:     runtime.GOOS,
		Arch:   runtime.GOARCH,
		Checks: []DoctorCheck{},
	}

	add := func(check DoctorCheck) {
		if check.Status == "error" {
			report.OK = false
		}
		report.Checks = append(report.Checks, check)
	}

	// 1. agy binary lookup
	agyBin := "agy"
	if s.Agy != nil && strings.TrimSpace(s.Agy.Binary) != "" {
		agyBin = s.Agy.Binary
	}
	if path, err := exec.LookPath(agyBin); err != nil {
		add(DoctorCheck{
			Name:    "agy_binary",
			Status:  "error",
			Message: i18n.Tf("binary %q not found in PATH", "PATH 中未找到 %q 可执行文件", agyBin),
			Hint:    i18n.T("Install Antigravity CLI and ensure `agy` is in PATH.", "请安装 Antigravity CLI 并确保 `agy` 位于 PATH 中。"),
		})
	} else {
		msg := i18n.Tf("found %s", "已找到 %s", path)
		if s.Agy != nil {
			if ver, verErr := s.Agy.Version(ctx); verErr == nil && ver != "" {
				report.AgyVersion = ver
				msg = i18n.Tf("found %s (%s)", "已找到 %s（%s）", path, ver)
			}
		}
		add(DoctorCheck{
			Name:    "agy_binary",
			Status:  "ok",
			Message: msg,
		})
	}

	// 2. Store directory & encryption master key storage / permissions
	keyStatus, keyErr := s.Store.KeyStorageStatus(ctx)
	switch {
	case keyErr != nil:
		if keyring.IsKeyringLocked(keyErr) {
			hint := i18n.T(
				"Unlock gnome-keyring/KWallet or set AGY_ACCOUNT_KEY_BACKEND=file on headless machines.",
				"请解锁钥匙串，或在无桌面环境下设置 AGY_ACCOUNT_KEY_BACKEND=file。",
			)
			if runtime.GOOS == "darwin" {
				hint = i18n.T(
					"Run `security unlock-keychain ~/Library/Keychains/login.keychain-db` in SSH sessions to unlock the master key.",
					"在 macOS SSH 会话下请先执行 `security unlock-keychain ~/Library/Keychains/login.keychain-db` 以解锁主密钥。",
				)
			}
			add(DoctorCheck{
				Name:    "store_permissions",
				Status:  "warn",
				Message: i18n.Tf("master encryption key in keyring is locked (%v)", "钥匙串中的加密主密钥处于锁定状态（%v）", keyErr),
				Hint:    hint,
			})
		} else {
			add(DoctorCheck{
				Name:    "store_permissions",
				Status:  "error",
				Message: i18n.Tf("cannot inspect master key storage: %v", "无法检查主密钥存储状态: %v", keyErr),
			})
		}
	case keyStatus.Mode == "os-keyring":
		msg := i18n.Tf(
			"master key stored in OS keyring (%s); store %s",
			"主密钥已安全托管于系统钥匙串（%s）；存储目录 %s",
			keyStatus.BackendName,
			s.Store.BaseDir,
		)
		if keyStatus.KeyFileExists {
			add(DoctorCheck{
				Name:    "store_permissions",
				Status:  "warn",
				Message: i18n.Tf("%s; legacy plaintext key file %s still exists (auto-cleans on next store access)", "%s；仍残留旧版明文密钥文件 %s（下次读写存储时将自动清理）", msg, keyStatus.KeyPath),
			})
		} else {
			add(DoctorCheck{
				Name:    "store_permissions",
				Status:  "ok",
				Message: msg,
			})
		}
	case keyStatus.Mode == "file":
		if keyStatus.KeyFileMode&0o077 != 0 {
			add(DoctorCheck{
				Name:    "store_permissions",
				Status:  "warn",
				Message: i18n.Tf("encryption key %s has mode %04o (expected 0600)", "加密密钥 %s 权限为 %04o（建议 0600）", keyStatus.KeyPath, keyStatus.KeyFileMode),
				Hint:    fmt.Sprintf("chmod 600 %s", keyStatus.KeyPath),
			})
		} else {
			add(DoctorCheck{
				Name:    "store_permissions",
				Status:  "ok",
				Message: i18n.Tf("store %s and encryption key permissions are 0600", "存储目录 %s 及密钥权限正常 (0600)", s.Store.BaseDir),
			})
		}
	default:
		add(DoctorCheck{
			Name:    "store_permissions",
			Status:  "ok",
			Message: i18n.Tf("store %s not initialized yet (will be created on first save)", "存储目录 %s 尚未初始化（首次保存账号时自动创建）", s.Store.BaseDir),
		})
	}

	// 3. Keyring backend availability & unlock probe
	if s.Keyring != nil && s.Keyring.Backend != nil {
		if s.Keyring.Backend.Available() {
			probeErr := s.Keyring.ProbeBackend(ctx)
			switch {
			case probeErr == nil:
				add(DoctorCheck{
					Name:    "keyring_backend",
					Status:  "ok",
					Message: i18n.Tf("%s is available and unlocked", "%s 可用且已解锁", s.Keyring.Backend.Name()),
				})
			case errors.Is(probeErr, keyring.ErrKeyringUnavailable):
				add(DoctorCheck{
					Name: "keyring_backend", Status: "warn",
					Message: i18n.T("No Secret Service provider is running or activatable.", "没有运行中或可启动的 Secret Service 提供程序。"),
					Hint:    i18n.T("Verified credential files can be used without a Secret Service provider.", "无需启动 Secret Service，即可使用已校验的本地凭据文件。"),
				})
			case keyring.IsKeyringLocked(probeErr):
				hint := i18n.T(
					"Unlock gnome-keyring/KWallet or start the Secret Service daemon; in headless/SSH sessions agy-account safely falls back to 0600 credential files.",
					"请解锁 gnome-keyring/KWallet 或启动 Secret Service 服务；在无桌面/SSH 环境下 agy-account 会安全降级到 0600 凭据文件。",
				)
				if runtime.GOOS == "darwin" {
					hint = i18n.T(
						"Run `security unlock-keychain ~/Library/Keychains/login.keychain-db` (required in headless/SSH macOS sessions), or rely on 0600 file fallback.",
						"在 macOS SSH/无桌面会话下请执行 `security unlock-keychain ~/Library/Keychains/login.keychain-db`，或依赖 0600 文件存储降级。",
					)
				}
				add(DoctorCheck{
					Name:    "keyring_backend",
					Status:  "warn",
					Message: i18n.Tf("%s is locked or unreachable (%v)", "%s 已锁定或不可达（%v）", s.Keyring.Backend.Name(), probeErr),
					Hint:    hint,
				})
			default:
				add(DoctorCheck{
					Name:    "keyring_backend",
					Status:  "warn",
					Message: i18n.Tf("%s probe returned warning (%v)", "%s 探测返回异常（%v）", s.Keyring.Backend.Name(), probeErr),
					Hint:    i18n.T("File mirror fallback (0600) remains active.", "0600 文件镜像降级仍可正常工作。"),
				})
			}
		} else {
			hint := ""
			if IsHeadlessSession() {
				hint = i18n.T(
					"Headless/SSH session detected; 0600 file fallback is active and works without a desktop keyring.",
					"检测到无桌面/SSH 会话；已自动启用 0600 文件降级存储，无需桌面钥匙串即可正常工作。",
				)
			}
			add(DoctorCheck{
				Name:    "keyring_backend",
				Status:  "warn",
				Message: i18n.Tf("%s unavailable; using 0600 file fallback", "%s 不可用，将降级使用 0600 文件存储", s.Keyring.Backend.Name()),
				Hint:    hint,
			})
		}
	}

	// 4. Live credentials & shadowing check
	live, liveWarnings, liveErr := s.Keyring.ReadLive(ctx)
	switch {
	case liveErr == nil:
		layers := describeLiveLayers(live)
		meta := keyring.InspectMetadata(live.PrimaryPayload())
		matched, _ := s.Store.FindByFingerprint(meta.Fingerprint)
		status := "ok"
		hint := ""
		msg := i18n.Tf(
			"live credential readable (%s, fingerprint=%s)",
			"实时凭据可读（%s，指纹=%s）",
			strings.Join(layers, ", "),
			meta.Fingerprint,
		)
		if matched != "" {
			msg += i18n.Tf(", matches saved %q", "，匹配已保存账号 %q", matched)
		} else {
			status = "warn"
			hint = i18n.T(
				"Current live credentials are not saved (or tokens refreshed). Run `agy-account save <alias>` or switch to auto-backfill.",
				"当前实时凭据尚未保存（或 OAuth 令牌已刷新）。可运行 `agy-account save <别名>` 或在切换时自动回写。",
			)
		}
		if len(liveWarnings) > 0 && status == "ok" {
			status = "warn"
			hint = strings.Join(liveWarnings, "; ")
		}
		add(DoctorCheck{
			Name:    "live_credentials",
			Status:  status,
			Message: msg,
			Hint:    hint,
		})

		// Check for potential shadowing between unified and legacy files.
		if (live.UnifiedFound || live.UnifiedTokenFound) && live.FileFound {
			add(DoctorCheck{
				Name:    "credential_shadowing",
				Status:  "warn",
				Message: i18n.T("both unified and legacy token files exist simultaneously", "同时存在统一令牌文件与旧版令牌镜像文件"),
				Hint:    i18n.T("Switching accounts via `agy-account switch` will clean up stale shadowing files automatically.", "使用 `agy-account switch` 切号时会自动清理残留遮蔽文件。"),
			})
		} else {
			add(DoctorCheck{
				Name:    "credential_shadowing",
				Status:  "ok",
				Message: i18n.T("no conflicting unified/legacy credential files detected", "未检测到统一/旧版凭据文件冲突"),
			})
		}

	case errors.Is(liveErr, keyring.ErrNotFound):
		add(DoctorCheck{
			Name:    "live_credentials",
			Status:  "warn",
			Message: i18n.T("no live agy credentials found", "未检测到当前已登录的 agy 凭据"),
			Hint:    i18n.T("Run `agy login` or `agy-account switch <alias>`.", "请执行 `agy login` 或 `agy-account switch <别名>`。"),
		})
	default:
		add(DoctorCheck{
			Name:    "live_credentials",
			Status:  "error",
			Message: liveErr.Error(),
		})
	}

	// 5. Saved accounts & backups count
	accounts, activeAlias, accErr := s.Store.List()
	if accErr != nil {
		add(DoctorCheck{
			Name:    "saved_accounts",
			Status:  "error",
			Message: i18n.Tf("failed to read account index: %v", "读取账号索引失败: %v", accErr),
		})
	} else {
		backups, _ := s.Store.ListBackups()
		add(DoctorCheck{
			Name:   "saved_accounts",
			Status: "ok",
			Message: i18n.Tf(
				"%d saved account(s), active=%q, %d backup(s)",
				"已保存 %d 个账号，当前激活=%q，加密备份 %d 份",
				len(accounts),
				activeAlias,
				len(backups),
			),
		})
	}

	// 6. agy login & server status
	if s.Agy != nil {
		if loginSt, err := s.Agy.LoginStatus(ctx); err == nil {
			if loginSt.SignedIn {
				email := extractEmailFromStatus(loginSt.Output)
				add(DoctorCheck{
					Name:    "agy_login_status",
					Status:  "ok",
					Message: i18n.Tf("signed in (%s)", "已登录（%s）", email),
				})
			} else {
				add(DoctorCheck{
					Name:    "agy_login_status",
					Status:  "warn",
					Message: i18n.T("agy reports not signed in", "agy 报告当前未登录"),
				})
			}
		}
		if srvSt, err := s.Agy.ServerStatus(ctx); err == nil {
			add(DoctorCheck{
				Name:   "agy_server",
				Status: "ok",
				Message: i18n.Tf(
					"running=%t (%s)",
					"运行中=%t（%s）",
					srvSt.Running,
					srvSt.Output,
				),
			})
		}
	}

	// 7. Active agy CLI processes & shared keyring slot collision check
	procInfo := s.detectActiveProcesses(ctx)
	if procInfo.Count > 0 {
		hint := i18n.T(
			"Active agy sessions cache credentials in memory; exit/reopen them (or use `agy-account continue`) after switching.",
			"活跃 agy 会话会在内存中缓存旧凭据，切号后请退出重开（或直接使用 `agy-account continue`）。",
		)
		if procInfo.Count > 1 {
			hint = i18n.T(
				"Multiple concurrent agy sessions share a single global keyring slot (service=gemini); background OAuth token refreshes can overwrite each other. Exit extra sessions before switching.",
				"多个并发 agy 会话共用同一全局钥匙串槽位（service=gemini），后台 OAuth 令牌刷新可能互相覆盖。切号前请先退出多余会话。",
			)
		}
		add(DoctorCheck{
			Name:   "active_processes",
			Status: "warn",
			Message: i18n.Tf(
				"%d active agy process(es) detected (PIDs: %v)",
				"检测到 %d 个活跃 agy 进程（PID: %v）",
				procInfo.Count,
				procInfo.PIDs,
			),
			Hint: hint,
		})
	} else {
		add(DoctorCheck{
			Name:    "active_processes",
			Status:  "ok",
			Message: i18n.T("no conflicting active agy CLI sessions detected", "未检测到冲突的活跃 agy CLI 进程"),
		})
	}

	if len(procInfo.CustomDirPIDs) > 0 {
		add(DoctorCheck{
			Name:   "profile_slot_isolation",
			Status: "warn",
			Message: i18n.Tf(
				"agy process(es) using --gemini-dir/--app-data-dir detected (PIDs: %v)",
				"检测到使用 --gemini-dir/--app-data-dir 的 agy 进程（PID: %v）",
				procInfo.CustomDirPIDs,
			),
			Hint: i18n.T(
				"Upstream agy CLI keeps Google sign-in in one global keyring slot (service=gemini) regardless of --gemini-dir/--app-data-dir; concurrent profiles can overwrite each other's tokens. Prefer `agy-account switch`/`continue`.",
				"上游 agy CLI 即使指定 --gemini-dir/--app-data-dir 仍共用同一全局钥匙串槽位（service=gemini），多目录并发会互相覆盖令牌；建议改用 `agy-account switch`/`continue` 切号。",
			),
		})
	}

	warnCount := 0
	errCount := 0
	for _, c := range report.Checks {
		switch c.Status {
		case "warn":
			warnCount++
		case "error":
			errCount++
		}
	}
	report.Summary = i18n.Tf(
		"%d check(s): %d error(s), %d warning(s)",
		"共 %d 项检查：%d 项错误，%d 项警告",
		len(report.Checks),
		errCount,
		warnCount,
	)

	return report, nil
}

func describeLiveLayers(live *keyring.LiveCredential) []string {
	layers := []string{}
	if live.UnifiedFound {
		layers = append(layers, "unified-session")
	} else if live.UnifiedSessionMarker {
		layers = append(layers, "unified-marker")
	}
	if live.UnifiedKeyringFound {
		layers = append(layers, "unified-keyring")
	}
	if live.UnifiedTokenFound {
		layers = append(layers, "unified-token")
	}
	if live.KeyringFound {
		layers = append(layers, "legacy-keyring")
	}
	if live.FileFound {
		layers = append(layers, "legacy-file")
	}
	if len(layers) == 0 {
		layers = append(layers, "none")
	}
	return layers
}
