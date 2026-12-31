package main

import (
	"errors"
	"flag"
	"fmt"
	"io"

	"agy-account/internal/i18n"
	"agy-account/internal/preferences"
	"agy-account/internal/service"
)

type restartFlagValues struct {
	restart      bool
	noRestart    bool
	forceRestart bool
	waitRestart  bool
}

func runConfig(svc *service.Service, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("config", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var group, restart string
	var minQuota int
	var reset, asJSON bool
	fs.StringVar(&group, "group", "", i18n.T("Default quota group: gemini, 3p, or all", "默认配额分组: gemini、3p 或 all"))
	fs.IntVar(&minQuota, "min-quota", 0, i18n.T("Default minimum remaining quota percent (0-100)", "默认最低剩余额度百分比（0-100）"))
	fs.StringVar(&restart, "restart", "", i18n.T("Default restart mode: auto, wait, or never", "默认重启策略: auto、wait 或 never"))
	fs.BoolVar(&reset, "reset", false, i18n.T("Reset saved preferences to built-in defaults", "将保存的偏好重置为内置默认值"))
	fs.BoolVar(&asJSON, "json", false, i18n.T("Output JSON", "以 JSON 格式输出"))

	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return errors.New(i18n.T(
			"usage: agy-account config [--group gemini|3p|all] [--min-quota N] [--restart auto|wait|never] [--reset] [--json]",
			"用法: agy-account config [--group gemini|3p|all] [--min-quota N] [--restart auto|wait|never] [--reset] [--json]",
		))
	}

	visited := map[string]bool{}
	fs.Visit(func(f *flag.Flag) {
		visited[f.Name] = true
	})

	baseDir := storeBaseDir(svc)
	if reset {
		if visited["group"] || visited["min-quota"] || visited["restart"] {
			return errors.New(i18n.T(
				"cannot combine --reset with --group/--min-quota/--restart",
				"不能同时传入 --reset 与 --group/--min-quota/--restart",
			))
		}
		if err := preferences.Reset(baseDir); err != nil {
			return err
		}
		return printConfigResult(preferences.DefaultSettings(), baseDir, stdout, asJSON)
	}

	settings, err := preferences.Load(baseDir)
	if err != nil {
		return fmt.Errorf(
			"%w (%s)",
			err,
			i18n.T(
				"run `agy-account config --reset` to restore defaults",
				"可运行 `agy-account config --reset` 恢复默认设置",
			),
		)
	}

	updating := visited["group"] || visited["min-quota"] || visited["restart"]
	if !updating {
		return printConfigResult(settings, baseDir, stdout, asJSON)
	}

	if visited["group"] {
		settings.Group = group
	}
	if visited["min-quota"] {
		settings.MinQuota = minQuota
	}
	if visited["restart"] {
		settings.Restart = restart
	}
	saved, err := preferences.Save(baseDir, settings)
	if err != nil {
		return err
	}
	return printConfigResult(saved, baseDir, stdout, asJSON)
}

func printConfigResult(settings preferences.Settings, baseDir string, stdout io.Writer, asJSON bool) error {
	effective := settings.RestartMode()
	if asJSON {
		return writeJSON(stdout, map[string]any{
			"group":             settings.Group,
			"min_quota":         settings.MinQuota,
			"restart":           settings.Restart,
			"restart_effective": effective,
		})
	}
	fmt.Fprintln(stdout, i18n.Tf("Group:       %s", "配额分组:    %s", settings.Group))
	fmt.Fprintln(stdout, i18n.Tf("Min quota:   %d%%", "最低额度:    %d%%", settings.MinQuota))
	fmt.Fprintln(stdout, i18n.Tf("Restart:     %s", "重启策略:    %s", settings.Restart))
	if effective != settings.Restart {
		fmt.Fprintln(stdout, i18n.Tf(
			"Effective restart: %s (AGY_ACCOUNT_AUTO_RESTART override)",
			"实际重启策略: %s（AGY_ACCOUNT_AUTO_RESTART 覆盖）",
			effective,
		))
	}
	if path, err := preferences.Path(baseDir); err == nil {
		fmt.Fprintln(stdout, i18n.Tf("Config file: %s", "配置文件:    %s", path))
	}
	return nil
}

func loadSettings(svc *service.Service) (preferences.Settings, error) {
	settings, err := preferences.Load(storeBaseDir(svc))
	if err != nil {
		return preferences.DefaultSettings(), fmt.Errorf(
			"%w (%s)",
			err,
			i18n.T(
				"run `agy-account config --reset` to restore defaults",
				"可运行 `agy-account config --reset` 恢复默认设置",
			),
		)
	}
	return settings, nil
}

func resolveRestartMode(flags restartFlagValues, savedMode string) (string, error) {
	if flags.noRestart && (flags.restart || flags.forceRestart || flags.waitRestart) {
		return "", errors.New(i18n.T(
			"cannot pass --no-restart together with --restart/--force-restart/--wait-restart",
			"不能同时传入 --no-restart 与 --restart/--force-restart/--wait-restart",
		))
	}
	if flags.noRestart {
		return preferences.RestartNever, nil
	}
	if flags.waitRestart {
		return preferences.RestartWait, nil
	}
	if flags.forceRestart || flags.restart {
		return preferences.RestartAuto, nil
	}
	switch savedMode {
	case preferences.RestartWait:
		return preferences.RestartWait, nil
	case preferences.RestartNever:
		return preferences.RestartNever, nil
	default:
		return preferences.RestartAuto, nil
	}
}

func buildSwitchOptions(flags restartFlagValues, strict bool, savedMode string) (service.SwitchOptions, error) {
	mode, err := resolveRestartMode(flags, savedMode)
	if err != nil {
		return service.SwitchOptions{}, err
	}
	opts := service.SwitchOptions{Strict: strict}
	switch mode {
	case preferences.RestartNever:
		// No restart requested.
	case preferences.RestartWait:
		opts.RestartServer = true
		opts.WaitRestart = true
	default:
		opts.RestartServer = true
		if flags.forceRestart {
			opts.ForceRestart = true
		}
	}
	return opts, nil
}

func buildContinueRestartOptions(flags restartFlagValues, savedMode string) (mode string, noRestart, forceRestart, waitRestart bool, err error) {
	mode, err = resolveRestartMode(flags, savedMode)
	if err != nil {
		return "", false, false, false, err
	}
	return mode, mode == preferences.RestartNever, flags.forceRestart, mode == preferences.RestartWait, nil
}

func resolveNextOptions(
	settings preferences.Settings,
	groupFlag string,
	minQuotaFlag int,
	groupSet bool,
	minQuotaSet bool,
	onlyIfLow bool,
) service.NextOptions {
	group := groupFlag
	if !groupSet {
		group = settings.Group
		if group == preferences.GroupAll {
			group = ""
		}
	}
	minQuota := minQuotaFlag
	if !minQuotaSet {
		minQuota = settings.MinQuota
	}
	return service.NextOptions{
		Group:     group,
		MinQuota:  minQuota,
		OnlyIfLow: onlyIfLow,
	}
}
