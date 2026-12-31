package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"agy-account/internal/agy"
	"agy-account/internal/i18n"
	"agy-account/internal/mcp"
	"agy-account/internal/preferences"
	"agy-account/internal/service"
	"agy-account/internal/store"
)

const version = "0.7.1"

func main() {
	args := os.Args[1:]
	ctx := context.Background()
	if shouldInstallSignalContext(args) {
		var stop context.CancelFunc
		ctx, stop = signal.NotifyContext(context.Background(), notifySignals()...)
		defer stop()
		if len(args) > 0 && (args[0] == "mcp" || args[0] == "hook") {
			stopInput := context.AfterFunc(ctx, func() { _ = os.Stdin.Close() })
			defer stopInput()
		}
	}
	stdout, stderr := io.Writer(terminalOutput{os.Stdout}), terminalOutput{os.Stderr}
	if len(args) > 0 && (args[0] == "mcp" || args[0] == "hook") {
		stdout = os.Stdout
	}
	if err := run(ctx, args, stdout, stderr); err != nil {
		if errors.Is(err, errSelectionCanceled) {
			fmt.Fprintln(stderr, i18n.T("Canceled.", "已取消。"))
			return
		}
		fmt.Fprintf(stderr, "%s: %v\n", i18n.T("Error", "错误"), err)
		os.Exit(1)
	}
}

// Passphrase commands manage terminal input themselves. Credential-changing
// commands must receive cancellation so they can restore the previous login.
func shouldInstallSignalContext(args []string) bool {
	if len(args) == 0 {
		return true
	}
	switch args[0] {
	case "export", "import":
		return false
	default:
		return true
	}
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		printUsage(stdout)
		return nil
	}

	cmd := args[0]
	rest := args[1:]

	switch cmd {
	case "-h", "--help", "help":
		printUsage(stdout)
		return nil
	case "completion":
		return runCompletion(rest, stdout)
	case "__complete":
		return runComplete(rest, stdout)
	case "config":
		return runConfig(nil, rest, stdout, stderr)
	case "version", "--version", "-v":
		svc, err := service.New()
		backend := "unknown"
		if err == nil && svc.Keyring != nil && svc.Keyring.Backend != nil {
			backend = svc.Keyring.Backend.Name()
		}
		fmt.Fprintf(
			stdout,
			"agy-account %s (%s/%s, keyring: %s, lang: %s)\n",
			version,
			runtime.GOOS,
			runtime.GOARCH,
			backend,
			i18n.Detect(),
		)
		return nil
	}

	svc, err := service.New()
	if err != nil {
		return err
	}

	switch cmd {
	case "save":
		return runSave(ctx, svc, rest, stdout, stderr)
	case "login":
		return runLogin(ctx, svc, rest, stdout, stderr)
	case "list", "ls":
		return runList(ctx, svc, rest, stdout)
	case "status":
		return runStatus(ctx, svc, rest, stdout)
	case "switch", "use":
		return runSwitch(ctx, svc, rest, os.Stdin, stdout, stderr)
	case "next":
		return runNext(ctx, svc, rest, stdout, stderr)
	case "continue", "resume":
		return runContinue(ctx, svc, rest, os.Stdin, stdout, stderr)
	case "handoff":
		return runHandoff(ctx, svc, rest, stdout, stderr)
	case "backup", "backups":
		return runBackup(ctx, svc, rest, stdout, stderr)
	case "export":
		return runExport(svc, rest, os.Stdin, stdout, stderr)
	case "import":
		return runImport(svc, rest, os.Stdin, stdout, stderr)
	case "doctor":
		return runDoctor(ctx, svc, rest, stdout)
	case "stats":
		return runStats(svc, rest, stdout)
	case "edit":
		return runEdit(svc, rest, stdout, stderr)
	case "disable":
		return runSetDisabled(svc, rest, true, stdout)
	case "enable":
		return runSetDisabled(svc, rest, false, stdout)
	case "remove", "rm", "delete":
		return runRemove(svc, rest, stdout)
	case "rename", "mv":
		return runRename(svc, rest, stdout)
	case "usage":
		return runUsage(ctx, svc, rest, stdout)
	case "mcp":
		return mcp.NewServer(svc, version).Serve(ctx, os.Stdin, stdout)
	case "hook":
		return runHook(ctx, svc, rest, os.Stdin, stdout)
	default:
		return errors.New(i18n.Tf(
			"unknown command %q (run `agy-account --help`)",
			"未知命令 %q（运行 `agy-account --help` 查看帮助）",
			cmd,
		))
	}
}

func runSave(ctx context.Context, svc *service.Service, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("save", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var email, note string
	var asJSON bool
	fs.StringVar(&email, "email", "", i18n.T("Optional email label", "可选邮箱标签"))
	fs.StringVar(&note, "note", "", i18n.T("Optional note", "可选备注"))
	fs.BoolVar(&asJSON, "json", false, i18n.T("Output JSON", "以 JSON 格式输出"))

	alias, err := parseAliasAndFlags(fs, args)
	if err != nil {
		return err
	}

	meta, warnings, err := svc.SaveCurrent(ctx, alias, email, note)
	if err != nil {
		return err
	}

	if asJSON {
		return writeJSON(stdout, map[string]any{
			"saved":    meta,
			"warnings": warnings,
		})
	}

	if meta.Email != "" {
		fmt.Fprintln(stdout, i18n.Tf(
			"Saved account %q (fingerprint: %s, email: %s)",
			"已保存账号 %q（指纹: %s，邮箱: %s）",
			meta.Alias,
			meta.Fingerprint,
			meta.Email,
		))
	} else {
		fmt.Fprintln(stdout, i18n.Tf(
			"Saved account %q (fingerprint: %s)",
			"已保存账号 %q（指纹: %s）",
			meta.Alias,
			meta.Fingerprint,
		))
	}
	printWarnings(stderr, warnings)
	return nil
}

func runLogin(ctx context.Context, svc *service.Service, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("login", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var email, note string
	var noBrowser bool
	fs.StringVar(&email, "email", "", i18n.T("Optional email label", "可选邮箱标签"))
	fs.StringVar(&note, "note", "", i18n.T("Optional note", "可选备注"))
	fs.BoolVar(&noBrowser, "no-browser", false, i18n.T("Pass --no-browser to agy login", "向 agy login 传递 --no-browser"))

	alias, err := parseAliasAndFlags(fs, args)
	if err != nil {
		return err
	}

	noBrowserSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "no-browser" {
			noBrowserSet = true
		}
	})
	_, _, err = loginAndSave(ctx, svc, alias, email, note, noBrowser, noBrowserSet, stdout, stderr)
	return err
}

func runList(ctx context.Context, svc *service.Service, args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	var asJSON, verbose bool
	fs.BoolVar(&asJSON, "json", false, i18n.T("Output JSON", "以 JSON 格式输出"))
	fs.BoolVar(&verbose, "verbose", false, i18n.T("Show fingerprint column in human-readable output", "在人类可读输出中显示指纹列"))
	if err := fs.Parse(args); err != nil {
		return err
	}

	res, err := svc.List(ctx)
	if err != nil {
		return err
	}
	if asJSON {
		return writeJSON(stdout, res)
	}

	if len(res.Accounts) == 0 {
		fmt.Fprintln(stdout, i18n.T(
			"No saved accounts. Run `agy-account save <alias>` or `agy-account login <alias>`.",
			"暂无已保存账号。请运行 `agy-account save <别名>` 或 `agy-account login <别名>`。",
		))
		return nil
	}
	return writeAccountList(stdout, res, time.Now().UTC(), verbose)
}

func writeAccountList(stdout io.Writer, res *service.ListResult, now time.Time, verbose bool) error {
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	if verbose {
		fmt.Fprintln(tw, i18n.T(
			"STATE\tALIAS\tPRI\tEMAIL\tQUOTA\tFINGERPRINT\tNOTE\tLAST USED",
			"状态\t别名\t优先级\t邮箱\t缓存额度\t指纹\t备注\t最近使用",
		))
	} else {
		fmt.Fprintln(tw, i18n.T(
			"STATE\tALIAS\tPRI\tEMAIL\tQUOTA\tNOTE\tLAST USED",
			"状态\t别名\t优先级\t邮箱\t缓存额度\t备注\t最近使用",
		))
	}
	for _, acc := range res.Accounts {
		state := ""
		switch {
		case acc.Disabled && acc.LiveMatch:
			state = i18n.T("live(off)", "当前(禁用)")
		case acc.Disabled:
			state = i18n.T("off", "已禁用")
		case acc.LiveMatch && acc.Active:
			state = i18n.T("* live", "* 当前")
		case acc.LiveMatch:
			state = i18n.T("live", "当前")
		case acc.Active:
			state = "*"
		}
		lastUsed := "-"
		if !acc.LastUsedAt.IsZero() {
			lastUsed = acc.LastUsedAt.Local().Format("2006-01-02 15:04")
		}
		pri := "-"
		if acc.Priority != 0 {
			pri = strconv.Itoa(acc.Priority)
		}
		email := acc.Email
		if email == "" {
			email = "-"
		}
		quota := service.QuotaDisplay(acc.Quota, now)
		if quota == "" {
			quota = "-"
		}
		note := acc.Note
		if note == "" {
			note = "-"
		}
		if verbose {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", state, acc.Alias, pri, email, quota, acc.Fingerprint, note, lastUsed)
		} else {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", state, acc.Alias, pri, email, quota, note, lastUsed)
		}
	}
	return tw.Flush()
}

func runStatus(ctx context.Context, svc *service.Service, args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	var asJSON bool
	fs.BoolVar(&asJSON, "json", false, i18n.T("Output JSON", "以 JSON 格式输出"))
	if err := fs.Parse(args); err != nil {
		return err
	}

	res, err := svc.Status(ctx)
	if err != nil {
		return err
	}
	if asJSON {
		return writeJSON(stdout, res)
	}

	fmt.Fprintln(stdout, i18n.Tf("Platform:        %s/%s", "运行平台:        %s/%s", res.OS, res.Arch))
	if res.AgyVersion != "" {
		fmt.Fprintln(stdout, i18n.Tf("agy Version:     %s", "agy 版本:        %s", res.AgyVersion))
	}
	fmt.Fprintln(stdout, i18n.Tf("Store Dir:       %s (%d saved)", "存储目录:        %s（已保存 %d 个）", res.StoreDir, res.SavedCount))
	if res.KeyStorage != "" {
		fmt.Fprintln(stdout, i18n.Tf("Master Key:      %s", "加密主密钥:      %s", res.KeyStorage))
	}
	fmt.Fprintln(stdout, i18n.Tf("Keyring:         %s (available: %t)", "系统钥匙串:      %s（可用: %t）", res.KeyringBackend, res.KeyringAvailable))
	fmt.Fprintln(stdout, i18n.Tf("Unified Session: %s", "统一会话文件:    %s", emptyDash(res.UnifiedSessionFile)))
	fmt.Fprintln(stdout, i18n.Tf("Unified Token:   %s", "统一令牌镜像:    %s", emptyDash(res.UnifiedTokenFile)))
	fmt.Fprintln(stdout, i18n.Tf("Token Mirror:    %s", "旧版令牌镜像:    %s", res.TokenFile))
	fmt.Fprintln(stdout, i18n.Tf("Active Alias:    %s", "当前激活别名:    %s", emptyDash(res.ActiveAlias)))
	fmt.Fprintln(stdout, i18n.Tf("Live Match:      %s", "实时凭据匹配:    %s", emptyDash(res.LiveMatchAlias)))
	if res.LiveFingerprint != "" {
		fmt.Fprintln(stdout, i18n.Tf("Live Token Hash: %s", "实时凭据指纹:    %s", res.LiveFingerprint))
	}
	if res.LiveEmail != "" {
		fmt.Fprintln(stdout, i18n.Tf("Live Email:      %s", "当前登录邮箱:    %s", res.LiveEmail))
	}
	if res.LoginStatus != nil {
		fmt.Fprintln(stdout, i18n.Tf("agy login:       signed_in=%t (%s)", "agy 登录状态:    已登录=%t（%s）", res.LoginStatus.SignedIn, res.LoginStatus.Output))
	}
	if res.ServerStatus != nil {
		fmt.Fprintln(stdout, i18n.Tf("agy server:      running=%t", "agy 后台服务:    运行中=%t", res.ServerStatus.Running))
	}
	return nil
}

const (
	switchStateUnchanged          = "unchanged"
	switchStateCredentialsWritten = "credentials_written"
	switchStateRestartScheduled   = "restart_scheduled"
	switchStateRestarted          = "restarted"
	switchStateReopenRequired     = "reopen_required"
	switchStateUnconfirmed        = "unconfirmed"
)

func validateSwitchTarget(alias string, back bool) error {
	if back && strings.TrimSpace(alias) != "" {
		return errors.New(i18n.T(
			"cannot combine --back with an explicit alias",
			"不能同时传入 --back 与具体账号别名",
		))
	}
	return nil
}

func runSwitch(ctx context.Context, svc *service.Service, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("switch", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var restart, noRestart, forceRestart, waitRestart, strict, back, dryRun, asJSON bool
	fs.BoolVar(&back, "back", false, i18n.T("Switch back to the previously active account", "切回上一个账号"))
	fs.BoolVar(&dryRun, "dry-run", false, i18n.T("Show the target without changing credentials", "显示目标账号，不修改凭据"))
	fs.BoolVar(&restart, "restart", false, i18n.T("Restart running agy server after switching (default: auto)", "切换后重启运行中的 agy server（默认自动执行）"))
	fs.BoolVar(&noRestart, "no-restart", false, i18n.T("Skip automatic `agy server restart` after switching", "切换后跳过自动重启 agy server"))
	fs.BoolVar(&forceRestart, "force-restart", false, i18n.T("Pass --force when restarting agy server", "重启 agy server 时传递 --force"))
	fs.BoolVar(&waitRestart, "wait-restart", false, i18n.T("Wait for active turns before restarting agy server (--wait)", "等待活跃对话结束后再重启 agy server（--wait）"))
	fs.BoolVar(&strict, "strict", false, i18n.T("Abort switch if active agy processes are running", "检测到活跃 agy 进程时中止切号"))
	fs.BoolVar(&asJSON, "json", false, i18n.T("Output JSON", "以 JSON 格式输出"))

	alias, err := parseOptionalAliasAndFlags(fs, args)
	if err != nil {
		return err
	}
	if err := validateSwitchTarget(alias, back); err != nil {
		return err
	}
	if dryRun {
		return previewSwitch(svc, alias, back, asJSON, stdout)
	}
	settings, err := loadSettings(svc)
	if err != nil {
		return err
	}
	swOpts, err := buildSwitchOptions(restartFlagValues{
		restart:      restart,
		noRestart:    noRestart,
		forceRestart: forceRestart,
		waitRestart:  waitRestart,
	}, strict, settings.RestartMode())
	if err != nil {
		return err
	}
	if back {
		swOpts.Back = true
		alias = ""
	} else if alias == "" {
		alias, err = selectAccountInteractiveWithSettings(ctx, svc, settings, stdin, stderr)
		if err != nil {
			if errors.Is(err, errSelectionCanceled) {
				fmt.Fprintln(stderr, i18n.T("Selection canceled.", "已取消选择。"))
				return nil
			}
			return err
		}
	}

	res, err := svc.Switch(ctx, alias, swOpts)
	if err != nil {
		return err
	}

	if asJSON {
		return writeJSON(stdout, res)
	}

	printSwitchResult(res, stdout, stderr)
	return nil
}

func printSwitchResult(res *service.SwitchResult, stdout, stderr io.Writer) {
	noop := res.Noop || res.State == switchStateUnchanged
	if noop {
		if res.Email != "" {
			fmt.Fprintln(stdout, i18n.Tf(
				"No change: already using %q (%s)",
				"无变更：当前已在使用 %q（%s）",
				res.Alias,
				res.Email,
			))
		} else {
			fmt.Fprintln(stdout, i18n.Tf(
				"No change: already using %q",
				"无变更：当前已在使用 %q",
				res.Alias,
			))
		}
		state := res.State
		if state == "" {
			state = switchStateUnchanged
		}
		fmt.Fprintln(stdout, i18n.Tf("State: %s", "结果状态: %s", state))
		if res.Sync != nil {
			printWarnings(stderr, res.Sync.Warnings)
		}
		if res.NextAction != "" {
			fmt.Fprintln(stdout, i18n.Tf("Next: %s", "下一步: %s", res.NextAction))
		}
		return
	}

	if res.Email != "" {
		fmt.Fprintln(stdout, i18n.Tf(
			"Switched active credentials to %q (%s)",
			"已将当前凭据切换到 %q（%s）",
			res.Alias,
			res.Email,
		))
	} else {
		fmt.Fprintln(stdout, i18n.Tf(
			"Switched active credentials to %q",
			"已将当前凭据切换到 %q",
			res.Alias,
		))
	}
	if res.State != "" {
		fmt.Fprintln(stdout, i18n.Tf("State: %s", "结果状态: %s", res.State))
	}
	if res.BackfilledAlias != "" {
		fmt.Fprintln(stdout, i18n.Tf(
			"Backfilled refreshed tokens into %q before switching",
			"切换前已自动回写刷新后的令牌到 %q",
			res.BackfilledAlias,
		))
	}
	if res.Sync != nil {
		fmt.Fprintln(stdout, i18n.Tf(
			"Sync: unified_session=%t, unified_token=%t, keyring(%s)=%t, file_mirror=%t",
			"同步结果: 统一会话=%t, 统一令牌=%t, 钥匙串(%s)=%t, 旧版镜像=%t",
			res.Sync.UnifiedUpdated,
			res.Sync.UnifiedTokenUpdated,
			res.Sync.BackendName,
			res.Sync.KeyringUpdated || res.Sync.UnifiedKeyringUpdated,
			res.Sync.FileUpdated,
		))
		if res.Sync.FileFallback {
			fmt.Fprintln(stdout, i18n.T("No system keyring provider; using local credential files.", "系统钥匙串不可用，已使用本地凭据文件。"))
		}
	}
	if res.BackupPath != "" {
		fmt.Fprintln(stdout, i18n.Tf("Backup: %s", "切换前备份: %s", res.BackupPath))
	}
	restarted := res.ServerRestarted || res.State == switchStateRestarted
	scheduled := res.ServerRestartScheduled || res.State == switchStateRestartScheduled
	printServerRestartOutcome(stdout, restarted, scheduled, res.ServerRestartPID)
	switch res.State {
	case switchStateReopenRequired:
		fmt.Fprintln(stdout, i18n.T(
			"Server: not restarted; reopen active agy sessions to apply the switched credentials.",
			"后台服务: 未重启；请重新打开活跃 agy 会话以应用切换后的凭据。",
		))
	case switchStateUnconfirmed:
		fmt.Fprintln(stdout, i18n.T(
			"Account activation could not be confirmed; see the warnings below.",
			"账号生效状态尚未确认，请查看下方警告。",
		))
	}
	if res.Sync != nil {
		printWarnings(stderr, res.Sync.Warnings)
	}
	if res.NextAction != "" {
		fmt.Fprintln(stdout, i18n.Tf("Next: %s", "下一步: %s", res.NextAction))
	}
}

func printServerRestartOutcome(stdout io.Writer, restarted, scheduled bool, pid int) {
	switch {
	case restarted:
		fmt.Fprintln(stdout, i18n.T("Server: restarted", "后台服务: 已重启"))
	case scheduled:
		fmt.Fprintln(stdout, i18n.Tf("Server: scheduled background restart (--wait, PID %d)", "后台服务: 已排期安全重启（--wait，PID %d）", pid))
	}
}

func runNext(ctx context.Context, svc *service.Service, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("next", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var group string
	var minQuota int
	var onlyIfLow, restart, noRestart, forceRestart, waitRestart, strict, dryRun, asJSON bool
	fs.StringVar(&group, "group", "", i18n.T("Optional quota group filter: gemini or 3p/claude (default: saved config or all)", "可选配额分组过滤: gemini 或 3p/claude（默认读取配置或 all）"))
	fs.IntVar(&minQuota, "min-quota", 0, i18n.T("Minimum remaining quota percent threshold (0-100; default: saved config)", "最低剩余额度百分比阈值（0-100；默认读取配置）"))
	fs.BoolVar(&onlyIfLow, "if-low", false, i18n.T("Only switch if current account's cached quota is below --min-quota", "仅在当前账号缓存额度低于 --min-quota 阈值时才切换"))
	fs.BoolVar(&restart, "restart", false, i18n.T("Restart running agy server after switching (default: saved config or auto)", "切换后重启运行中的 agy server（默认读取配置或自动执行）"))
	fs.BoolVar(&noRestart, "no-restart", false, i18n.T("Skip automatic `agy server restart` after switching", "切换后跳过自动重启 agy server"))
	fs.BoolVar(&forceRestart, "force-restart", false, i18n.T("Pass --force when restarting agy server", "重启 agy server 时传递 --force"))
	fs.BoolVar(&waitRestart, "wait-restart", false, i18n.T("Wait for active turns before restarting agy server (--wait)", "等待活跃对话结束后再重启 agy server（--wait）"))
	fs.BoolVar(&strict, "strict", false, i18n.T("Abort switch if active agy processes are running", "检测到活跃 agy 进程时中止切号"))
	fs.BoolVar(&dryRun, "dry-run", false, i18n.T("Only preview the recommended next account without switching", "仅预览推荐的下一个账号，不执行切换"))
	fs.BoolVar(&asJSON, "json", false, i18n.T("Output JSON", "以 JSON 格式输出"))

	if err := fs.Parse(args); err != nil {
		return err
	}
	visited := map[string]bool{}
	fs.Visit(func(f *flag.Flag) {
		visited[f.Name] = true
	})
	settings, err := loadSettings(svc)
	if err != nil {
		return err
	}
	swOpts, err := buildSwitchOptions(restartFlagValues{
		restart:      restart,
		noRestart:    noRestart,
		forceRestart: forceRestart,
		waitRestart:  waitRestart,
	}, strict, settings.RestartMode())
	if err != nil {
		return err
	}

	res, err := svc.SwitchNext(ctx, resolveNextOptions(
		settings,
		group,
		minQuota,
		visited["group"],
		visited["min-quota"],
		onlyIfLow,
	), swOpts, dryRun)
	if err != nil {
		return err
	}
	if asJSON {
		return writeJSON(stdout, res)
	}

	if res.Skipped {
		fmt.Fprintln(stdout, res.Reason)
		return nil
	}

	if res.Selected != nil {
		if dryRun {
			fmt.Fprintln(stdout, i18n.Tf(
				"[dry-run] Recommended next account: %q (%s)",
				"[预览] 推荐下一个账号: %q（%s）",
				res.Selected.Alias,
				res.Reason,
			))
			return nil
		}
		fmt.Fprintln(stdout, i18n.Tf("Selection reason: %s", "选择依据: %s", res.Reason))
	}
	if res.Switch != nil {
		printSwitchResult(res.Switch, stdout, stderr)
	}
	return nil
}

func runContinue(ctx context.Context, svc *service.Service, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("continue", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var convID, model, handoffOut, group string
	var useHandoff, restart, noRestart, forceRestart, waitRestart, strict, dryRun, asJSON, useNext bool
	var maxMessages, minQuota int

	fs.StringVar(&convID, "conversation", "", i18n.T("Resume a specific conversation ID instead of the latest (-c)", "恢复指定会话 ID（默认恢复最近会话 -c）"))
	fs.StringVar(&convID, "r", "", i18n.T("Short alias for --conversation", "--conversation 的简写"))
	fs.StringVar(&model, "model", "", i18n.T("Override model for the resumed session", "为恢复的会话指定模型"))
	fs.BoolVar(&useNext, "next", false, i18n.T("Automatically select the next recommended account by quota/rotation", "按缓存配额与轮换顺序自动选择下一个可用账号"))
	fs.StringVar(&group, "group", "", i18n.T("Quota group filter when using --next (default: saved config or all)", "配合 --next 使用的配额分组过滤（默认读取配置或 all）"))
	fs.IntVar(&minQuota, "min-quota", 0, i18n.T("Minimum remaining quota percent threshold when using --next (default: saved config)", "配合 --next 使用的最低剩余额度百分比阈值（默认读取配置）"))
	fs.BoolVar(&useHandoff, "handoff", false, i18n.T("Generate a local handoff summary and start a fresh agy session with it", "生成本地交接摘要并用新会话接力"))
	fs.StringVar(&handoffOut, "handoff-out", "", i18n.T("Custom output path for the handoff summary markdown", "自定义交接摘要输出路径"))
	fs.IntVar(&maxMessages, "max-messages", 10, i18n.T("Max recent transcript messages to include with --handoff", "--handoff 包含的最近消息上限"))
	fs.BoolVar(&restart, "restart", false, i18n.T("Restart running agy server before launching agy (default: saved config or auto)", "启动 agy 前重启运行中的 agy server（默认读取配置或自动执行）"))
	fs.BoolVar(&noRestart, "no-restart", false, i18n.T("Skip `agy server restart` before launching agy", "启动 agy 前跳过 `agy server restart`"))
	fs.BoolVar(&forceRestart, "force-restart", false, i18n.T("Pass --force to `agy server restart`", "向 `agy server restart` 传递 --force"))
	fs.BoolVar(&waitRestart, "wait-restart", false, i18n.T("Wait for active turns before restarting agy server (--wait)", "等待活跃对话结束后再重启 agy server（--wait）"))
	fs.BoolVar(&strict, "strict", false, i18n.T("Abort switch if active agy processes are running", "检测到活跃 agy 进程时中止切号"))
	fs.BoolVar(&dryRun, "dry-run", false, i18n.T("Show switch and launch plan without changing credentials or launching agy", "仅预览切换与启动计划，不修改凭据也不启动 agy"))
	fs.BoolVar(&asJSON, "json", false, i18n.T("Output JSON (useful with --dry-run)", "以 JSON 格式输出（可配合 --dry-run）"))

	alias, err := parseOptionalAliasAndFlags(fs, args)
	if err != nil {
		return err
	}
	visited := map[string]bool{}
	fs.Visit(func(f *flag.Flag) {
		visited[f.Name] = true
	})
	settings, err := loadSettings(svc)
	if err != nil {
		return err
	}
	restartMode, continueNoRestart, continueForceRestart, continueWaitRestart, err := buildContinueRestartOptions(restartFlagValues{
		restart:      restart,
		noRestart:    noRestart,
		forceRestart: forceRestart,
		waitRestart:  waitRestart,
	}, settings.RestartMode())
	if err != nil {
		return err
	}

	if useNext {
		if alias != "" {
			return errors.New(i18n.T("--next cannot be used with an alias", "--next 不能与别名同时使用"))
		}
		plan, nextErr := svc.SelectNext(ctx, resolveNextOptions(
			settings,
			group,
			minQuota,
			visited["group"],
			visited["min-quota"],
			false,
		))
		if nextErr != nil {
			return nextErr
		}
		if plan.Skipped {
			return errors.New(plan.Reason)
		}
		if plan.Selected == nil {
			return errors.New(i18n.T("no candidate account found", "未找到可切换账号"))
		}
		alias = plan.Selected.Alias
		if !asJSON {
			fmt.Fprintln(stderr, i18n.Tf("Auto-selected %q (%s)", "已自动选择 %q（%s）", alias, plan.Reason))
		}
	} else if alias == "" {
		alias, err = selectAccountInteractiveWithSettings(ctx, svc, settings, stdin, stderr)
		if err != nil {
			if errors.Is(err, errSelectionCanceled) {
				fmt.Fprintln(stderr, i18n.T("Selection canceled.", "已取消选择。"))
				return nil
			}
			return err
		}
	}

	var beforeLaunch func(*service.ContinueResult)
	if !asJSON {
		beforeLaunch = func(result *service.ContinueResult) { printSwitchResult(result.Switch, stderr, stderr) }
	}
	res, err := svc.Continue(ctx, alias, service.ContinueOptions{
		ConversationID: convID,
		Model:          model,
		UseHandoff:     useHandoff,
		HandoffOut:     handoffOut,
		MaxMessages:    maxMessages,
		NoRestart:      continueNoRestart,
		ForceRestart:   continueForceRestart,
		WaitRestart:    continueWaitRestart,
		Strict:         strict,
		BeforeLaunch:   beforeLaunch,
		DryRun:         dryRun,
	})
	if err != nil {
		if res != nil {
			if asJSON {
				_ = writeJSON(stdout, res)
			} else {
				printContinueFailure(res, stdout, stderr)
			}
		}
		return err
	}

	if dryRun {
		if asJSON {
			return writeJSON(stdout, res)
		}
		fmt.Fprintln(stdout, i18n.Tf("[dry-run] Target alias: %s", "[预览] 目标账号别名: %s", res.Alias))
		fmt.Fprintln(stdout, i18n.Tf("[dry-run] Restart server: %t", "[预览] 重启后台服务: %t", !continueNoRestart))
		fmt.Fprintln(stdout, i18n.Tf("[dry-run] Restart mode: %s", "[预览] 重启模式: %s", restartMode))
		if strict {
			fmt.Fprintln(stdout, i18n.Tf("[dry-run] Strict: %t", "[预览] 严格模式: %t", strict))
		}
		fmt.Fprintln(stdout, i18n.Tf("[dry-run] Launch command: %s", "[预览] 启动命令: %s", res.LaunchCmd))
		return nil
	}

	if res.Handoff != nil {
		fmt.Fprintln(stdout, i18n.Tf("Handoff summary: %s", "交接摘要文件: %s", res.Handoff.OutputPath))
	}
	return nil
}

func printContinueFailure(res *service.ContinueResult, stdout, stderr io.Writer) {
	if res == nil {
		return
	}
	if res.Alias != "" {
		fmt.Fprintln(stdout, i18n.Tf("Selected account: %q", "已选择账号: %q", res.Alias))
	}
	if res.Switch != nil {
		printSwitchResult(res.Switch, stdout, stderr)
	}
	if retry := continueRetryCommand(res); retry != "" {
		fmt.Fprintln(stdout, i18n.Tf("Retry: %s", "重试: %s", retry))
	}
}

func continueRetryCommand(res *service.ContinueResult) string {
	if res == nil {
		return ""
	}
	if cmd := strings.TrimSpace(res.LaunchCmd); cmd != "" {
		return cmd
	}
	if len(res.LaunchArgs) > 0 {
		return agy.FormatCommand("agy", res.LaunchArgs)
	}
	return ""
}

func runHandoff(ctx context.Context, svc *service.Service, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("handoff", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var convID, targetAlias, outPath string
	var maxMessages int
	var asJSON bool

	fs.StringVar(&convID, "conversation", "", i18n.T("Specific conversation ID (defaults to latest)", "指定会话 ID（默认取最近会话）"))
	fs.StringVar(&convID, "r", "", i18n.T("Short alias for --conversation", "--conversation 的简写"))
	fs.StringVar(&targetAlias, "target", "", i18n.T("Optional target account alias to record in header", "可选目标账号别名（写入交接文档头部）"))
	fs.StringVar(&outPath, "out", "", i18n.T("Custom output markdown path", "自定义输出 Markdown 路径"))
	fs.IntVar(&maxMessages, "max-messages", 10, i18n.T("Maximum recent messages to include", "最多包含的最近消息条数"))
	fs.BoolVar(&asJSON, "json", false, i18n.T("Output JSON", "以 JSON 格式输出"))

	if err := fs.Parse(args); err != nil {
		return err
	}

	res, err := svc.Handoff(ctx, service.HandoffOptions{
		ConversationID: convID,
		TargetAlias:    targetAlias,
		OutputPath:     outPath,
		MaxMessages:    maxMessages,
	})
	if err != nil {
		return err
	}

	if asJSON {
		return writeJSON(stdout, res)
	}

	fmt.Fprintln(stdout, i18n.Tf("Generated handoff summary: %s", "已生成交接摘要: %s", res.OutputPath))
	if res.ConversationID != "" {
		fmt.Fprintln(stdout, i18n.Tf(
			"Conversation: %s (%d messages)",
			"关联会话: %s（共 %d 条消息）",
			res.ConversationID,
			res.MessageCount,
		))
	}
	return nil
}

func runRemove(svc *service.Service, args []string, stdout io.Writer) error {
	if len(args) != 1 {
		return errors.New(i18n.T("usage: agy-account remove <alias>", "用法: agy-account remove <别名>"))
	}
	if err := svc.Store.Remove(args[0]); err != nil {
		return err
	}
	fmt.Fprintln(stdout, i18n.Tf("Removed account %q", "已删除账号 %q", args[0]))
	return nil
}

func runRename(svc *service.Service, args []string, stdout io.Writer) error {
	if len(args) != 2 {
		return errors.New(i18n.T("usage: agy-account rename <old-alias> <new-alias>", "用法: agy-account rename <旧别名> <新别名>"))
	}
	if err := svc.Store.Rename(args[0], args[1]); err != nil {
		return err
	}
	fmt.Fprintln(stdout, i18n.Tf("Renamed account %q -> %q", "已重命名账号 %q -> %q", args[0], args[1]))
	return nil
}

func runBackup(ctx context.Context, svc *service.Service, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 || args[0] == "list" || args[0] == "ls" {
		fs := flag.NewFlagSet("backup list", flag.ContinueOnError)
		fs.SetOutput(stderr)
		var asJSON bool
		fs.BoolVar(&asJSON, "json", false, i18n.T("Output JSON", "以 JSON 格式输出"))
		subArgs := args
		if len(args) > 0 && (args[0] == "list" || args[0] == "ls") {
			subArgs = args[1:]
		}
		if err := fs.Parse(subArgs); err != nil {
			return err
		}

		backups, err := svc.ListBackups()
		if err != nil {
			return err
		}
		if asJSON {
			return writeJSON(stdout, backups)
		}
		if len(backups) == 0 {
			fmt.Fprintln(stdout, i18n.T("No encrypted backups found.", "暂无加密备份文件。"))
			return nil
		}
		tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, i18n.T("NAME\tSIZE\tCREATED", "文件名\t大小\t创建时间"))
		for _, b := range backups {
			fmt.Fprintf(tw, "%s\t%d B\t%s\n", b.Name, b.Size, b.ModTime.Local().Format("2006-01-02 15:04:05"))
		}
		return tw.Flush()
	}

	if args[0] == "restore" {
		fs := flag.NewFlagSet("backup restore", flag.ContinueOnError)
		fs.SetOutput(stderr)
		var saveAs string
		var restart, noRestart, forceRestart, waitRestart, asJSON bool
		fs.StringVar(&saveAs, "save-as", "", i18n.T("Also save the restored credentials under this alias", "恢复的同时将凭据保存为指定别名"))
		fs.BoolVar(&restart, "restart", false, i18n.T("Restart running agy server after restoring (default: auto)", "恢复后重启运行中的 agy server（默认自动执行）"))
		fs.BoolVar(&noRestart, "no-restart", false, i18n.T("Skip automatic `agy server restart` after restoring", "恢复后跳过自动重启 agy server"))
		fs.BoolVar(&forceRestart, "force-restart", false, i18n.T("Pass --force when restarting agy server", "重启 agy server 时传递 --force"))
		fs.BoolVar(&waitRestart, "wait-restart", false, i18n.T("Wait for active turns before restarting agy server (--wait)", "等待活跃对话结束后再重启 agy server（--wait）"))
		fs.BoolVar(&asJSON, "json", false, i18n.T("Output JSON", "以 JSON 格式输出"))

		target, err := parseOptionalAliasAndFlags(fs, args[1:])
		if err != nil {
			return err
		}
		if target == "" {
			target = "latest"
		}
		settings, err := loadSettings(svc)
		if err != nil {
			return err
		}
		swOpts, err := buildSwitchOptions(restartFlagValues{
			restart:      restart,
			noRestart:    noRestart,
			forceRestart: forceRestart,
			waitRestart:  waitRestart,
		}, false, settings.RestartMode())
		if err != nil {
			return err
		}

		res, err := svc.RestoreBackup(ctx, target, saveAs, swOpts)
		if err != nil {
			return backupRestoreError(svc, err)
		}
		if asJSON {
			return writeJSON(stdout, res)
		}
		fmt.Fprintln(stdout, i18n.Tf("Restored backup %q", "已恢复备份 %q", res.Backup.Name))
		if res.SavedAlias != "" {
			fmt.Fprintln(stdout, i18n.Tf("Saved restored profile as %q", "已同步保存为账号别名 %q", res.SavedAlias))
		}
		if res.BackupPath != "" {
			fmt.Fprintln(stdout, i18n.Tf("Safety backup: %s", "恢复前备份: %s", res.BackupPath))
		}
		printServerRestartOutcome(stdout, res.ServerRestarted, res.ServerRestartScheduled, res.ServerRestartPID)
		printWarnings(stderr, res.Sync.Warnings)
		fmt.Fprintln(stdout, i18n.Tf("Next: %s", "下一步: %s", res.NextAction))
		return nil
	}

	return errors.New(i18n.T(
		"usage: agy-account backup <list|restore> [args]",
		"用法: agy-account backup <list|restore> [参数]",
	))
}

func backupRestoreError(svc *service.Service, err error) error {
	if err == nil {
		return nil
	}
	lower := strings.ToLower(err.Error())
	if !strings.Contains(lower, "backup") && !strings.Contains(lower, "not found") {
		return err
	}
	backups, listErr := svc.ListBackups()
	if listErr != nil {
		return err
	}
	if len(backups) == 0 {
		return fmt.Errorf(
			"%w (no encrypted backups found; backups are created automatically before switch/login; run `agy-account backup list`)",
			err,
		)
	}
	names := make([]string, 0, 5)
	for i, b := range backups {
		if i >= 5 {
			break
		}
		names = append(names, b.Name)
	}
	return fmt.Errorf(
		"%w (available backups: %s; run `agy-account backup list`)",
		err,
		strings.Join(names, ", "),
	)
}

func runExport(svc *service.Service, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("export", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var aliasesCSV, passphrase string
	var asJSON bool
	fs.StringVar(&aliasesCSV, "aliases", "", i18n.T("Comma-separated aliases to export (default: all)", "逗号分隔的要导出别名（默认导出全部）"))
	fs.StringVar(&passphrase, "passphrase", "", i18n.T("Passphrase for bundle encryption (or set AGY_ACCOUNT_PASSPHRASE)", "导出包加密口令（或通过 AGY_ACCOUNT_PASSPHRASE 设置）"))
	fs.BoolVar(&asJSON, "json", false, i18n.T("Output JSON", "以 JSON 格式输出"))

	outPath, err := parseAliasAndFlags(fs, args)
	if err != nil {
		return errors.New(i18n.T(
			"usage: agy-account export <output-file> [--aliases a,b] [--passphrase ...]",
			"用法: agy-account export <输出文件> [--aliases a,b] [--passphrase ...]",
		))
	}

	pass, err := resolvePassphrase(passphrase, true, stdin, stderr)
	if err != nil {
		return err
	}

	var aliases []string
	if strings.TrimSpace(aliasesCSV) != "" {
		for _, part := range strings.Split(aliasesCSV, ",") {
			if p := strings.TrimSpace(part); p != "" {
				aliases = append(aliases, p)
			}
		}
	}

	sealed, summary, err := svc.Export(aliases, pass)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o700); err != nil && filepath.Dir(outPath) != "." {
		return err
	}
	if err := os.WriteFile(outPath, sealed, 0o600); err != nil {
		return fmt.Errorf("writing export file: %w", err)
	}

	if asJSON {
		return writeJSON(stdout, map[string]any{
			"output_path": outPath,
			"count":       summary.Count,
			"aliases":     summary.Aliases,
		})
	}
	fmt.Fprintln(stdout, i18n.Tf(
		"Exported %d account(s) (%s) to %s (AES-256-GCM)",
		"已加密导出 %d 个账号（%s）到 %s（AES-256-GCM）",
		summary.Count,
		strings.Join(summary.Aliases, ", "),
		outPath,
	))
	return nil
}

func runImport(svc *service.Service, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("import", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var passphrase string
	var overwrite, asJSON bool
	fs.StringVar(&passphrase, "passphrase", "", i18n.T("Passphrase for bundle decryption (or set AGY_ACCOUNT_PASSPHRASE)", "导出包解密口令（或通过 AGY_ACCOUNT_PASSPHRASE 设置）"))
	fs.BoolVar(&overwrite, "overwrite", false, i18n.T("Overwrite existing accounts with the same alias", "覆盖本地已存在的同名账号"))
	fs.BoolVar(&asJSON, "json", false, i18n.T("Output JSON", "以 JSON 格式输出"))

	inPath, err := parseAliasAndFlags(fs, args)
	if err != nil {
		return errors.New(i18n.T(
			"usage: agy-account import <bundle-file> [--overwrite] [--passphrase ...]",
			"用法: agy-account import <导出文件> [--overwrite] [--passphrase ...]",
		))
	}

	data, err := os.ReadFile(inPath)
	if err != nil {
		return fmt.Errorf("reading bundle %q: %w", inPath, err)
	}
	pass, err := resolvePassphrase(passphrase, false, stdin, stderr)
	if err != nil {
		return err
	}

	summary, err := svc.Import(data, pass, overwrite)
	if err != nil {
		return err
	}
	if asJSON {
		return writeJSON(stdout, summary)
	}
	fmt.Fprintln(stdout, i18n.Tf(
		"Import complete: %d imported, %d updated, %d skipped",
		"导入完成：新增 %d 个，覆盖更新 %d 个，跳过 %d 个",
		len(summary.Imported),
		len(summary.Updated),
		len(summary.Skipped),
	))
	if len(summary.Skipped) > 0 {
		fmt.Fprintln(stdout, i18n.Tf(
			"Skipped existing aliases: %s (pass --overwrite to replace)",
			"已跳过同名账号: %s（如需覆盖请附加 --overwrite）",
			strings.Join(summary.Skipped, ", "),
		))
	}
	return nil
}

func runStats(svc *service.Service, args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("stats", flag.ContinueOnError)
	var days int
	var asJSON bool
	fs.IntVar(&days, "days", 7, i18n.T("Number of recent days to aggregate (0 = all)", "统计最近天数（0 表示全部）"))
	fs.BoolVar(&asJSON, "json", false, i18n.T("Output JSON", "以 JSON 格式输出"))
	if err := fs.Parse(args); err != nil {
		return err
	}

	report, err := svc.LocalStats(days)
	if err != nil {
		return err
	}
	if asJSON {
		return writeJSON(stdout, report)
	}

	windowLabel := i18n.Tf("last %d day(s)", "最近 %d 天", days)
	if days <= 0 {
		windowLabel = i18n.T("all time", "全部时间")
	}
	fmt.Fprintln(stdout, i18n.Tf(
		"Local offline stats (%s): %d session(s), %d user turn(s), %d assistant turn(s), %d tool call(s), ~%d tokens",
		"本地离线统计（%s）：%d 个会话，%d 次提问，%d 次回复，%d 次工具调用，约 %d tokens",
		windowLabel,
		report.TotalSessions,
		report.TotalUserTurns,
		report.TotalAssistantTurns,
		report.TotalToolCalls,
		report.TotalApproxTokens,
	))
	if len(report.Daily) == 0 {
		return nil
	}
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, i18n.T("DATE\tSESSIONS\tUSER\tASSISTANT\tTOOLS\t~TOKENS", "日期\t会话数\t提问\t回复\t工具调用\t估算Token"))
	for _, d := range report.Daily {
		fmt.Fprintf(tw, "%s\t%d\t%d\t%d\t%d\t%d\n", d.Date, d.Sessions, d.UserTurns, d.AssistantTurns, d.ToolCalls, d.ApproxTokens)
	}
	return tw.Flush()
}

func runEdit(svc *service.Service, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("edit", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var email, note string
	var priority int
	var disable, enable, asJSON bool
	fs.StringVar(&email, "email", "", i18n.T("Set account email label", "设置账号邮箱标签"))
	fs.StringVar(&note, "note", "", i18n.T("Set account note", "设置账号备注"))
	fs.IntVar(&priority, "priority", 0, i18n.T("Set rotation priority (higher is preferred first)", "设置轮换优先级（数值越大越优先）"))
	fs.BoolVar(&disable, "disable", false, i18n.T("Disable account in smart rotation", "在智能轮换中禁用该账号"))
	fs.BoolVar(&enable, "enable", false, i18n.T("Enable account in smart rotation", "在智能轮换中启用该账号"))
	fs.BoolVar(&asJSON, "json", false, i18n.T("Output JSON", "以 JSON 格式输出"))

	alias, err := parseAliasAndFlags(fs, args)
	if err != nil {
		return errors.New(i18n.T(
			"usage: agy-account edit <alias> [--note ...] [--email ...] [--priority N] [--disable|--enable]",
			"用法: agy-account edit <别名> [--note ...] [--email ...] [--priority N] [--disable|--enable]",
		))
	}
	if disable && enable {
		return errors.New(i18n.T("cannot pass both --disable and --enable", "不能同时传入 --disable 和 --enable"))
	}

	visited := map[string]bool{}
	fs.Visit(func(f *flag.Flag) {
		visited[f.Name] = true
	})

	patch := store.MetaPatch{}
	if visited["email"] {
		patch.Email = &email
	}
	if visited["note"] {
		patch.Note = &note
	}
	if visited["priority"] {
		patch.Priority = &priority
	}
	if disable {
		v := true
		patch.Disabled = &v
	} else if enable {
		v := false
		patch.Disabled = &v
	}

	meta, err := svc.EditAccount(alias, patch)
	if err != nil {
		return err
	}
	if asJSON {
		return writeJSON(stdout, meta)
	}
	fmt.Fprintln(stdout, i18n.Tf(
		"Updated account %q (priority=%d, disabled=%t, email=%s, note=%s)",
		"已更新账号 %q（优先级=%d，禁用=%t，邮箱=%s，备注=%s）",
		meta.Alias,
		meta.Priority,
		meta.Disabled,
		emptyDash(meta.Email),
		emptyDash(meta.Note),
	))
	return nil
}

func runSetDisabled(svc *service.Service, args []string, disabled bool, stdout io.Writer) error {
	if len(args) != 1 {
		if disabled {
			return errors.New(i18n.T("usage: agy-account disable <alias>", "用法: agy-account disable <别名>"))
		}
		return errors.New(i18n.T("usage: agy-account enable <alias>", "用法: agy-account enable <别名>"))
	}
	meta, err := svc.SetDisabled(args[0], disabled)
	if err != nil {
		return err
	}
	if disabled {
		fmt.Fprintln(stdout, i18n.Tf("Disabled account %q (excluded from smart rotation)", "已禁用账号 %q（智能轮换将跳过该账号）", meta.Alias))
	} else {
		fmt.Fprintln(stdout, i18n.Tf("Enabled account %q", "已启用账号 %q", meta.Alias))
	}
	return nil
}

func runDoctor(ctx context.Context, svc *service.Service, args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	var asJSON bool
	fs.BoolVar(&asJSON, "json", false, i18n.T("Output JSON", "以 JSON 格式输出"))
	if err := fs.Parse(args); err != nil {
		return err
	}

	report, err := svc.Doctor(ctx)
	if err != nil {
		return err
	}
	if asJSON {
		return writeJSON(stdout, report)
	}

	fmt.Fprintln(stdout, i18n.Tf("agy-account doctor (%s/%s)", "agy-account 自检（%s/%s）", report.OS, report.Arch))
	for _, c := range report.Checks {
		tag := "[OK]"
		switch c.Status {
		case "warn":
			tag = "[WARN]"
		case "error":
			tag = "[ERR]"
		}
		fmt.Fprintf(stdout, "  %-6s %-22s %s\n", tag, c.Name, c.Message)
		if c.Hint != "" {
			fmt.Fprintf(stdout, "         -> %s\n", c.Hint)
		}
	}
	fmt.Fprintln(stdout, report.Summary)
	return nil
}

func runUsage(ctx context.Context, svc *service.Service, args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("usage", flag.ContinueOnError)
	var all, force, asJSON bool
	fs.BoolVar(&all, "all", false, i18n.T("Serially refresh cached quota for all enabled accounts and restore original credentials", "串行刷新所有已启用账号的额度缓存并恢复原登录态"))
	fs.BoolVar(&force, "force", false, i18n.T("Allow `usage --all` even when active agy processes are detected", "即使检测到活跃 agy 进程也强制执行 `usage --all`"))
	fs.BoolVar(&asJSON, "json", false, i18n.T("Output JSON", "以 JSON 格式输出"))
	if err := fs.Parse(args); err != nil {
		return err
	}
	if all {
		res, batchErr := svc.UsageAll(ctx, force)
		if res == nil {
			return batchErr
		}
		if asJSON {
			return errors.Join(batchErr, writeJSON(stdout, res))
		}
		now := time.Now()
		tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, i18n.T("ALIAS\tEMAIL\tQUOTA\tSTATUS", "别名\t邮箱\t额度摘要\t状态"))
		for _, item := range res.Accounts {
			status := i18n.T("ok", "成功")
			summary := service.QuotaDisplay(item.Quota, now)
			if item.Error != "" {
				status = "ERR: " + item.Error
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", item.Alias, emptyDash(item.Email), emptyDash(summary), status)
		}
		if err := tw.Flush(); err != nil {
			return err
		}
		fmt.Fprintln(stdout, i18n.Tf("Refreshed %d/%d enabled account(s).", "已刷新 %d/%d 个已启用账号。",
			res.Succeeded, res.Total))
		if res.Restored {
			if res.RestoredAlias == "" {
				fmt.Fprintln(stdout, i18n.T("Previous local login restored (no matching saved alias).", "已恢复原本地登录态（无匹配的保存别名）。"))
			} else {
				fmt.Fprintln(stdout, i18n.Tf("Previous local login restored: %s.", "已恢复原本地登录态：%s。", res.RestoredAlias))
			}
		}
		printWarnings(stdout, res.Warnings)
		return batchErr
	}
	out, quota, owner, err := svc.Usage(ctx, asJSON)
	if err != nil {
		return err
	}
	if !asJSON && quota != nil {
		fmt.Fprintln(stdout, service.QuotaDisplay(quota, time.Now()))
		if owner == "" {
			fmt.Fprintln(stdout, i18n.T("No saved account matches this login; the quota was not cached.", "没有保存的账号匹配此登录，额度未缓存。"))
		}
		return nil
	}
	fmt.Fprintln(stdout, out)
	return nil
}

func runHook(ctx context.Context, svc *service.Service, args []string, stdin io.Reader, stdout io.Writer) error {
	// Drain stdin so the hook runner never gets a broken pipe.
	_, _ = io.Copy(io.Discard, stdin)

	if len(args) == 0 || args[0] != "session-start" {
		_, err := io.WriteString(stdout, "{}\n")
		return err
	}

	res, err := svc.List(ctx)
	if err != nil {
		_, writeErr := io.WriteString(stdout, "{}\n")
		return writeErr
	}
	msg := buildHookMessage(res, time.Now().UTC())
	if msg == "" {
		_, writeErr := io.WriteString(stdout, "{}\n")
		return writeErr
	}

	payload := map[string]any{
		"injectSteps": []map[string]any{
			{
				"systemMessage": map[string]any{
					"systemMessage": msg,
				},
			},
		},
	}
	return writeJSON(stdout, payload)
}

// buildHookMessage returns an empty string when there is nothing truthful to inject:
// no saved accounts, or neither a live match nor a recorded active alias.
func buildHookMessage(res *service.ListResult, now time.Time) string {
	if res == nil || len(res.Accounts) == 0 {
		return ""
	}
	live := strings.TrimSpace(res.LiveMatchAlias)
	recorded := strings.TrimSpace(res.ActiveAlias)
	if live == "" && recorded == "" {
		return ""
	}

	target := live
	if target == "" {
		target = recorded
	}
	quotaHint := ""
	for _, acc := range res.Accounts {
		if acc.Alias == target && acc.Quota != nil {
			if display := service.QuotaDisplay(acc.Quota, now); display != "" {
				quotaHint = i18n.Tf(", cached quota: %s", "，缓存额度: %s", display)
			}
			break
		}
	}

	if live != "" {
		return i18n.Tf(
			"agy-account active profile: %s (%d saved%s; use `/agy-account:switch` or `/agy-account:help`).",
			"agy-account 当前生效账号: %s（共保存 %d 个%s；可使用 `/agy-account:switch` 或 `/agy-account:help`）。",
			live,
			len(res.Accounts),
			quotaHint,
		)
	}
	return i18n.Tf(
		"agy-account: no live credential match; last recorded profile: %s (%d saved%s; use `/agy-account:switch` or `/agy-account:help`).",
		"agy-account: 未匹配到当前实时凭据；上次记录的账号: %s（共保存 %d 个%s；可使用 `/agy-account:switch` 或 `/agy-account:help`）。",
		recorded,
		len(res.Accounts),
		quotaHint,
	)
}

// parseAliasAndFlags allows flags either before or after the positional alias argument.
func parseAliasAndFlags(fs *flag.FlagSet, args []string) (string, error) {
	positional, err := parsePositionalAndFlags(fs, args)
	if err != nil {
		return "", err
	}
	if len(positional) != 1 {
		return "", errors.New(i18n.Tf(
			"expected exactly 1 alias argument, got %d",
			"需要且仅需要 1 个账号别名参数，当前传入 %d 个",
			len(positional),
		))
	}
	return positional[0], nil
}

// parseOptionalAliasAndFlags allows 0 or 1 positional arguments mixed with flags.
func parseOptionalAliasAndFlags(fs *flag.FlagSet, args []string) (string, error) {
	positional, err := parsePositionalAndFlags(fs, args)
	if err != nil {
		return "", err
	}
	if len(positional) > 1 {
		return "", errors.New(i18n.Tf(
			"expected at most 1 positional argument, got %d",
			"最多接受 1 个位置参数，当前传入 %d 个",
			len(positional),
		))
	}
	if len(positional) == 0 {
		return "", nil
	}
	return positional[0], nil
}

func parsePositionalAndFlags(fs *flag.FlagSet, args []string) ([]string, error) {
	var positional []string
	var flagArgs []string

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if strings.HasPrefix(arg, "-") {
			flagArgs = append(flagArgs, arg)
			name := strings.TrimLeft(arg, "-")
			if !strings.Contains(name, "=") {
				if f := fs.Lookup(name); f != nil {
					if bf, ok := f.Value.(interface{ IsBoolFlag() bool }); !ok || !bf.IsBoolFlag() {
						if i+1 < len(args) {
							i++
							flagArgs = append(flagArgs, args[i])
						}
					}
				}
			}
			continue
		}
		positional = append(positional, arg)
	}

	if err := fs.Parse(flagArgs); err != nil {
		return nil, err
	}
	return positional, nil
}

func defaultAutoRestart() bool {
	return preferences.Settings{}.RestartMode() != preferences.RestartNever
}

func resolveSwitchServerOpts(restart, noRestart, forceRestart, waitRestart, strict bool) (service.SwitchOptions, error) {
	return buildSwitchOptions(restartFlagValues{
		restart:      restart,
		noRestart:    noRestart,
		forceRestart: forceRestart,
		waitRestart:  waitRestart,
	}, strict, preferences.Settings{}.RestartMode())
}

func resolvePassphrase(flagVal string, confirm bool, stdin io.Reader, stderr io.Writer) (string, error) {
	if strings.TrimSpace(flagVal) != "" {
		return flagVal, nil
	}
	if env := strings.TrimSpace(os.Getenv("AGY_ACCOUNT_PASSPHRASE")); env != "" {
		return env, nil
	}
	reader := bufio.NewReader(stdin)
	fmt.Fprint(stderr, i18n.T("Enter passphrase: ", "请输入加密口令: "))
	pass, err := readPassphraseLine(stdin, reader, stderr)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(pass) == "" {
		return "", errors.New(i18n.T("passphrase cannot be empty", "口令不能为空"))
	}
	if confirm {
		fmt.Fprint(stderr, i18n.T("Confirm passphrase: ", "请再次确认口令: "))
		pass2, err2 := readPassphraseLine(stdin, reader, stderr)
		if err2 != nil {
			return "", err2
		}
		if pass != pass2 {
			return "", errors.New(i18n.T("passphrases do not match", "两次输入的口令不一致"))
		}
	}
	return pass, nil
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

func printWarnings(w io.Writer, warnings []string) {
	prefix := i18n.T("Warning", "警告")
	for _, warn := range warnings {
		fmt.Fprintf(w, "%s: %s\n", prefix, warn)
	}
}

func emptyDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}

func printUsage(w io.Writer) {
	fmt.Fprint(w, i18n.T(`agy-account - Zero-dependency Go multi-account switcher & Antigravity CLI plugin

Usage:
  agy-account <command> [flags]

Commands:
  save <alias> [--email ...] [--note ...]     Snapshot current signed-in agy account
  login <alias> [--no-browser] [--email ...]  Run agy login and snapshot the new account
  list [--json] [--verbose]                   List saved accounts and live match (fingerprint with --verbose)
  status [--json]                             Show live auth, keyring, store, and server status
  config [--group gemini|3p|all] [--min-quota N] [--restart auto|wait|never] [--reset] [--json]
  completion bash|zsh|fish                  Print a shell completion script
                                              Show or persist default quota/restart preferences
  switch [alias|--back] [--dry-run] [--no-restart] [--force-restart] [--wait-restart] [--strict]
                                              Switch credentials (or --back) & auto-restart running agy server
  next [--group gemini|3p] [--min-quota N] [--if-low] [--no-restart] [--strict] [--dry-run]
                                              Smart-switch to next enabled account by priority/quota/rotation
  continue [alias|--next] [--min-quota N] [-r <id>] [--model <m>] [--handoff] [--restart|--no-restart|--wait-restart|--force-restart] [--strict] [--dry-run]
                                              Switch account, restart agy server, and resume coding
  edit <alias> [--note ...] [--email ...] [--priority N] [--disable|--enable]
                                              Update account metadata, priority, or enabled state
  disable <alias> / enable <alias>            Exclude or re-include an account in smart rotation
  handoff [-r <id>] [--target <alias>] [--out <file>]
                                              Generate a local progress handoff summary markdown
  backup <list|restore [name|latest]> [--save-as <alias>] [--no-restart]
                                              List or restore encrypted pre-switch backups
  export <file> [--aliases a,b] [--passphrase ...]
                                              Export accounts into a passphrase-encrypted portable bundle
  import <file> [--overwrite] [--passphrase ...]
                                              Import accounts from an encrypted bundle
  stats [--days 7] [--json]                   Show offline local session/token stats (zero API calls)
  doctor [--json]                             Run environment, credential, process, permission, and server diagnostics
  remove <alias>                              Delete a saved account profile
  rename <old> <new>                          Rename a saved account alias
  usage [--all] [--force] [--json]            Check current (or all enabled) account quota and cache summary
  mcp                                         Start MCP stdio server (used by agy plugin)
  hook session-start                          Antigravity SessionStart hook handler
  version                                     Show version, platform, keyring, and language

Environment Variables:
  AGY_ACCOUNT_LANG          Override display language (zh or en; auto-detected from system locale)
  AGY_ACCOUNT_HOME          Override encrypted profile store directory (default: ~/.config/agy-account)
  AGY_ACCOUNT_KEY_BACKEND   Set "file" to force 0600 file key instead of OS keyring master key storage
  AGY_ACCOUNT_AUTO_RESTART  Set "0"/"false" to disable automatic agy server restart (overrides saved config)
  AGY_ACCOUNT_MAX_BACKUPS   Max encrypted backups to keep during rotation (default: 20)
  AGY_ACCOUNT_PASSPHRASE    Passphrase for non-interactive export/import
  AGY_BRAIN_DIR             Override Antigravity brain directory for stats/handoff
  AGY_UNIFIED_SESSION_FILE  Override unified session file (default: ~/.gemini/antigravity-unified-session)
  AGY_UNIFIED_TOKEN_FILE    Override unified OAuth token file (default: ~/.gemini/antigravity-cli/antigravity-oauth-token-unified)
  AGY_TOKEN_FILE            Override legacy agy token mirror file (default: ~/.gemini/antigravity-cli/antigravity-oauth-token)
`, `agy-account - 零第三方依赖的 Go 多账号切换工具与 Antigravity CLI 原生插件

用法:
  agy-account <命令> [参数]

命令:
  save <别名> [--email ...] [--note ...]       保存当前已登录的 agy 账号快照
  login <别名> [--no-browser] [--email ...]    登出后运行 agy login 并自动保存新账号
  list [--json] [--verbose]                    列出已保存账号、缓存额度与实时匹配状态（--verbose 显示指纹）
  status [--json]                              查看当前登录态、钥匙串、存储与后台服务状态
  config [--group gemini|3p|all] [--min-quota N] [--restart auto|wait|never] [--reset] [--json]
  completion bash|zsh|fish                    输出 Shell 自动补全脚本
                                               查看或保存默认配额分组、最低额度与重启策略
  switch [别名|--back] [--dry-run] [--no-restart] [--force-restart] [--wait-restart] [--strict]
                                               切换当前凭据（或 --back 切回上一账号）并自动重启运行中的 agy server
  next [--group gemini|3p] [--min-quota N] [--if-low] [--no-restart] [--strict] [--dry-run]
                                               按优先级、最低额度阈值与轮换顺序自动切换下一个可用账号
  continue [别名|--next] [--min-quota N] [-r <id>] [--model <m>] [--handoff] [--restart|--no-restart|--wait-restart|--force-restart] [--strict] [--dry-run]
                                               一键切号、重启 agy server 并继续编码进度
  edit <别名> [--note ...] [--email ...] [--priority N] [--disable|--enable]
                                               编辑账号备注、邮箱、轮换优先级或启用状态
  disable <别名> / enable <别名>                禁用或重新启用账号（控制是否参与智能轮换）
  handoff [-r <id>] [--target <别名>] [--out <文件>]
                                               生成本地进度交接摘要 Markdown
  backup <list|restore [文件名|latest]> [--save-as <别名>] [--no-restart]
                                               查看或恢复切换前自动保存的加密备份
  export <文件> [--aliases a,b] [--passphrase ...]
                                               将账号加密导出为跨设备迁移包（PBKDF2 + AES-256-GCM）
  import <文件> [--overwrite] [--passphrase ...]
                                               从加密迁移包导入账号到本地存储
  stats [--days 7] [--json]                    离线统计本地会话与估算 Token 消耗（零网络请求）
  doctor [--json]                              自检运行环境、凭据文件、活跃进程、权限与后台服务状态
  remove <别名>                                删除已保存账号快照
  rename <旧别名> <新别名>                      重命名账号别名
  usage [--all] [--force] [--json]             查询当前（或批量刷新所有已启用）账号额度并缓存
  mcp                                          启动 MCP Stdio 服务（供 agy 插件调用）
  hook session-start                           Antigravity SessionStart 钩子处理程序
  version                                      查看版本、平台、钥匙串与语言设置

环境变量:
  AGY_ACCOUNT_LANG          手动覆盖显示语言（zh 或 en；默认随系统语言自动检测）
  AGY_ACCOUNT_HOME          覆盖加密快照目录（默认: ~/.config/agy-account）
  AGY_ACCOUNT_KEY_BACKEND   设为 "file" 可强制使用 0600 文件密钥而非系统钥匙串托管主密钥
  AGY_ACCOUNT_AUTO_RESTART  设为 "0"/"false" 可关闭自动重启后台服务（优先于 config 保存值）
  AGY_ACCOUNT_MAX_BACKUPS   加密备份最大保留数量（默认: 20）
  AGY_ACCOUNT_PASSPHRASE    非交互式 export/import 口令
  AGY_BRAIN_DIR             覆盖 stats/handoff 读取的 Antigravity brain 目录
  AGY_UNIFIED_SESSION_FILE  覆盖统一会话文件路径（默认: ~/.gemini/antigravity-unified-session）
  AGY_UNIFIED_TOKEN_FILE    覆盖统一令牌文件路径（默认: ~/.gemini/antigravity-cli/antigravity-oauth-token-unified）
  AGY_TOKEN_FILE            覆盖旧版令牌镜像路径（默认: ~/.gemini/antigravity-cli/antigravity-oauth-token）
`))
}
