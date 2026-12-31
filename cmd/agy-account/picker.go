package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"agy-account/internal/i18n"
	"agy-account/internal/preferences"
	"agy-account/internal/service"
	"agy-account/internal/store"
)

var errSelectionCanceled = errors.New("selection canceled")

type pickerAccount struct {
	Alias          string
	Email          string
	Note           string
	Disabled       bool
	LiveMatch      bool
	RecordedActive bool
	Recommended    bool
	Quota          *store.QuotaSnapshot
}

// selectAccountInteractive preserves the original helper signature for callers/tests
// that do not have loaded preferences.
func selectAccountInteractive(ctx context.Context, svc *service.Service, stdin io.Reader, stderr io.Writer) (string, error) {
	settings, err := preferences.Load(storeBaseDir(svc))
	if err != nil {
		settings = preferences.DefaultSettings()
	}
	return selectAccountInteractiveWithSettings(ctx, svc, settings, stdin, stderr)
}

func selectAccountInteractiveWithSettings(
	ctx context.Context,
	svc *service.Service,
	settings preferences.Settings,
	stdin io.Reader,
	stderr io.Writer,
) (string, error) {
	res, err := svc.List(ctx)
	if err != nil {
		return "", err
	}
	if len(res.Accounts) == 0 {
		return onboardingMenu(ctx, svc, stdin, stderr, isTerminal(stdin))
	}

	plan, planErr := svc.SelectNext(ctx, service.NextOptions{
		Group:    settings.Group,
		MinQuota: settings.MinQuota,
	})
	if planErr != nil {
		plan = nil
	}

	entries := buildPickerAccounts(res, plan)
	now := time.Now().UTC()
	if res.LiveMatchAlias == "" && res.ActiveAlias != "" {
		fmt.Fprintln(stderr, i18n.T(
			"No live credential match; showing last recorded profile.",
			"未匹配到当前实时凭据；已标记上次记录的账号。",
		))
	} else if res.LiveMatchAlias != "" && res.ActiveAlias != "" && res.LiveMatchAlias != res.ActiveAlias {
		fmt.Fprintln(stderr, i18n.Tf(
			"Live credentials match %q; last recorded profile was %q.",
			"当前实时凭据匹配 %q；上次记录的账号为 %q。",
			res.LiveMatchAlias,
			res.ActiveAlias,
		))
	}
	fmt.Fprintln(stderr, i18n.T(
		"Select an account (number, alias, or unique prefix; q to cancel):",
		"请选择账号（序号、别名或唯一前缀；q 取消）:",
	))
	renderPicker(stderr, entries, now)
	return promptPickerSelection(ctx, stdin, entries, stderr, isTerminal(stdin))
}

func buildPickerAccounts(res *service.ListResult, plan *service.NextResult) []pickerAccount {
	byAlias := make(map[string]service.AccountItem, len(res.Accounts))
	for _, acc := range res.Accounts {
		byAlias[acc.Alias] = acc
	}
	recommendedAlias := ""
	if plan != nil && !plan.Skipped && plan.Selected != nil {
		recommendedAlias = plan.Selected.Alias
	}

	seen := map[string]bool{}
	ordered := make([]pickerAccount, 0, len(res.Accounts))
	add := func(alias string, live, recorded bool) {
		if alias == "" || seen[alias] {
			return
		}
		acc, ok := byAlias[alias]
		if !ok {
			return
		}
		seen[alias] = true
		ordered = append(ordered, pickerAccount{
			Alias:          acc.Alias,
			Email:          acc.Email,
			Note:           acc.Note,
			Disabled:       acc.Disabled,
			LiveMatch:      live,
			RecordedActive: recorded,
			Recommended:    acc.Alias == recommendedAlias,
			Quota:          acc.Quota,
		})
	}

	add(res.LiveMatchAlias, true, false)
	if res.ActiveAlias != res.LiveMatchAlias {
		add(res.ActiveAlias, false, true)
	}
	if recommendedAlias != "" && recommendedAlias != res.LiveMatchAlias && recommendedAlias != res.ActiveAlias {
		add(recommendedAlias, false, false)
	}
	for _, acc := range res.Accounts {
		add(acc.Alias, acc.Alias == res.LiveMatchAlias, acc.Alias == res.ActiveAlias && acc.Alias != res.LiveMatchAlias)
	}
	return ordered
}

func renderPicker(w io.Writer, entries []pickerAccount, now time.Time) {
	for i, entry := range entries {
		marker := " "
		if entry.LiveMatch {
			marker = "*"
		} else if entry.RecordedActive {
			marker = "~"
		} else if entry.Recommended {
			marker = "+"
		}
		tags := make([]string, 0, 4)
		if entry.LiveMatch {
			tags = append(tags, i18n.T("live", "实时"))
		}
		if entry.RecordedActive && !entry.LiveMatch {
			tags = append(tags, i18n.T("last recorded", "上次记录"))
		}
		if entry.Recommended {
			tags = append(tags, i18n.T("recommended", "推荐"))
		}
		if entry.Disabled {
			tags = append(tags, i18n.T("disabled", "已禁用"))
		}

		parts := []string{fmt.Sprintf("%s %d) %s", marker, i+1, entry.Alias)}
		if entry.Email != "" {
			parts = append(parts, entry.Email)
		}
		if len(tags) > 0 {
			parts = append(parts, "["+strings.Join(tags, ", ")+"]")
		}
		if quota := service.QuotaDisplay(entry.Quota, now); quota != "" {
			parts = append(parts, quota)
		}
		if entry.Note != "" {
			parts = append(parts, entry.Note)
		}
		fmt.Fprintln(w, strings.Join(parts, "  "))
	}
}

func promptPickerSelection(
	ctx context.Context,
	stdin io.Reader,
	entries []pickerAccount,
	stderr io.Writer,
	interactive bool,
) (string, error) {
	reader := bufio.NewReader(stdin)
	if !interactive {
		line, err := readLineContext(ctx, reader)
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return "", errSelectionCanceled
			}
			if errors.Is(err, io.EOF) && strings.TrimSpace(line) == "" {
				return "", errors.New(i18n.T(
					"no selection provided on stdin; pass an alias or run interactively",
					"标准输入未提供选择；请传入账号别名或在交互终端中运行",
				))
			}
			if !errors.Is(err, io.EOF) {
				return "", err
			}
		}
		if strings.TrimSpace(line) == "" {
			return "", errors.New(i18n.T(
				"no selection provided on stdin; pass an alias or run interactively",
				"标准输入未提供选择；请传入账号别名或在交互终端中运行",
			))
		}
		return resolvePickerChoice(line, entries)
	}

	for {
		fmt.Fprint(stderr, i18n.T(
			"Enter number, alias, or prefix (q to cancel): ",
			"请输入序号、别名或前缀（q 取消）: ",
		))
		line, err := readLineContext(ctx, reader)
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return "", errSelectionCanceled
			}
			if errors.Is(err, io.EOF) {
				if strings.TrimSpace(line) == "" {
					return "", errSelectionCanceled
				}
			} else {
				return "", err
			}
		}
		alias, choiceErr := resolvePickerChoice(line, entries)
		if choiceErr == nil {
			return alias, nil
		}
		if errors.Is(choiceErr, errSelectionCanceled) {
			return "", errSelectionCanceled
		}
		fmt.Fprintf(stderr, "%s: %v\n", i18n.T("Invalid selection", "无效选择"), choiceErr)
	}
}

func resolvePickerChoice(raw string, entries []pickerAccount) (string, error) {
	choice := strings.TrimSpace(raw)
	if choice == "" {
		return "", errSelectionCanceled
	}
	switch strings.ToLower(choice) {
	case "q", "quit", "cancel", "exit":
		return "", errSelectionCanceled
	}

	for _, entry := range entries {
		if entry.Alias == choice {
			return entry.Alias, nil
		}
	}

	if n, err := strconv.Atoi(choice); err == nil {
		if n < 1 || n > len(entries) {
			return "", errors.New(i18n.Tf(
				"selection %d out of range (1-%d)",
				"序号 %d 超出范围（1-%d）",
				n,
				len(entries),
			))
		}
		return entries[n-1].Alias, nil
	}

	lower := strings.ToLower(choice)
	matches := make([]string, 0, 2)
	for _, entry := range entries {
		if strings.EqualFold(entry.Alias, choice) {
			// Case-insensitive exact alias match wins over prefix matches.
			return entry.Alias, nil
		}
		if strings.HasPrefix(strings.ToLower(entry.Alias), lower) {
			matches = append(matches, entry.Alias)
		}
	}
	switch len(matches) {
	case 1:
		return matches[0], nil
	case 0:
		return "", errors.New(i18n.Tf("unknown account alias %q", "未找到账号别名 %q", choice))
	default:
		return "", errors.New(i18n.Tf(
			"ambiguous prefix %q matches: %s",
			"前缀 %q 不唯一，匹配: %s",
			choice,
			strings.Join(matches, ", "),
		))
	}
}

func onboardingMenu(
	ctx context.Context,
	svc *service.Service,
	stdin io.Reader,
	stderr io.Writer,
	interactive bool,
) (string, error) {
	if !interactive {
		return "", errors.New(i18n.T(
			"no saved accounts available; run `agy-account save <alias>` or `agy-account login <alias>` first",
			"暂无已保存账号，请先运行 `agy-account save <别名>` 或 `agy-account login <别名>`",
		))
	}

	reader := bufio.NewReader(stdin)
	fmt.Fprintln(stderr, i18n.T("No saved accounts yet.", "暂无已保存账号。"))
	for {
		fmt.Fprintln(stderr, i18n.T(
			"  1) Save current signed-in account",
			"  1) 保存当前已登录账号",
		))
		fmt.Fprintln(stderr, i18n.T(
			"  2) Add another account (back up and sign out current session first)",
			"  2) 添加另一个账号（先备份并登出当前会话）",
		))
		fmt.Fprintln(stderr, i18n.T("  q) Cancel", "  q) 取消"))
		fmt.Fprint(stderr, i18n.T("Choose an option: ", "请选择操作: "))

		line, err := readLineContext(ctx, reader)
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return "", errSelectionCanceled
			}
			if errors.Is(err, io.EOF) && strings.TrimSpace(line) == "" {
				return "", errSelectionCanceled
			}
			if !errors.Is(err, io.EOF) {
				return "", err
			}
		}

		switch strings.ToLower(strings.TrimSpace(line)) {
		case "1":
			alias, aliasErr := promptOnboardingAlias(ctx, reader, stderr)
			if aliasErr != nil {
				return "", aliasErr
			}
			meta, warnings, saveErr := svc.SaveCurrent(ctx, alias, "", "")
			if saveErr != nil {
				return "", saveErr
			}
			printWarnings(stderr, warnings)
			fmt.Fprintln(stderr, i18n.Tf("Saved account %q.", "已保存账号 %q。", meta.Alias))
			return meta.Alias, nil
		case "2":
			alias, aliasErr := promptOnboardingAlias(ctx, reader, stderr)
			if aliasErr != nil {
				return "", aliasErr
			}
			confirmed, confirmErr := promptConfirm(ctx, reader, stderr, i18n.T(
				"This will back up and sign out the current agy session before `agy login`. Continue? [y/N]: ",
				"此操作会先备份并登出当前 agy 会话，然后运行 `agy login`。是否继续？[y/N]: ",
			))
			if confirmErr != nil {
				return "", confirmErr
			}
			if !confirmed {
				return "", errSelectionCanceled
			}
			if _, _, loginErr := loginAndSave(ctx, svc, alias, "", "", false, false, stderr, stderr); loginErr != nil {
				return "", loginErr
			}
			return alias, nil
		case "q", "quit", "cancel", "":
			return "", errSelectionCanceled
		default:
			fmt.Fprintln(stderr, i18n.T("Invalid option.", "无效选项。"))
		}
	}
}

func promptOnboardingAlias(ctx context.Context, reader *bufio.Reader, stderr io.Writer) (string, error) {
	for {
		fmt.Fprint(stderr, i18n.T("Account alias: ", "账号别名: "))
		line, err := readLineContext(ctx, reader)
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return "", errSelectionCanceled
			}
			if errors.Is(err, io.EOF) && strings.TrimSpace(line) == "" {
				return "", errSelectionCanceled
			}
			if !errors.Is(err, io.EOF) {
				return "", err
			}
		}
		alias := strings.TrimSpace(line)
		if alias == "" {
			fmt.Fprintln(stderr, i18n.T("Alias cannot be empty.", "别名不能为空。"))
			continue
		}
		if err := store.ValidateAlias(alias); err != nil {
			fmt.Fprintf(stderr, "%v\n", err)
			continue
		}
		return alias, nil
	}
}

func promptConfirm(ctx context.Context, reader *bufio.Reader, stderr io.Writer, prompt string) (bool, error) {
	fmt.Fprint(stderr, prompt)
	line, err := readLineContext(ctx, reader)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return false, errSelectionCanceled
		}
		if errors.Is(err, io.EOF) && strings.TrimSpace(line) == "" {
			return false, nil
		}
		if !errors.Is(err, io.EOF) {
			return false, err
		}
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return true, nil
	default:
		return false, nil
	}
}

type lineResult struct {
	line string
	err  error
}

func readLineContext(ctx context.Context, reader *bufio.Reader) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	ch := make(chan lineResult, 1)
	go func() {
		line, err := reader.ReadString('\n')
		ch <- lineResult{line: line, err: err}
	}()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case res := <-ch:
		return res.line, res.err
	}
}

func isTerminal(r io.Reader) bool {
	f, ok := r.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

func storeBaseDir(svc *service.Service) string {
	if svc != nil && svc.Store != nil {
		return svc.Store.BaseDir
	}
	return ""
}
