package main

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"agy-account/internal/i18n"
	"agy-account/internal/service"
	"agy-account/internal/store"
)

func loginAndSave(
	ctx context.Context,
	svc *service.Service,
	alias string,
	email string,
	note string,
	noBrowser bool,
	noBrowserSet bool,
	stdout io.Writer,
	stderr io.Writer,
) (*store.AccountMeta, string, error) {
	if !noBrowserSet && service.IsHeadlessSession() {
		noBrowser = true
		fmt.Fprintln(stderr, i18n.T(
			"Headless/SSH session detected; automatically passing --no-browser to `agy login`.",
			"检测到无桌面/SSH 会话，已自动向 `agy login` 传递 --no-browser。",
		))
	}
	fmt.Fprintln(stderr, i18n.Tf(
		"Preparing to sign in %q: the current local login will be backed up and temporarily cleared.",
		"准备登录 %q：当前本地登录态会先备份，再暂时清除。",
		alias,
	))

	meta, backupPath, err := svc.LoginAndSave(ctx, alias, email, note, noBrowser)
	if err != nil {
		if backupPath != "" {
			fmt.Fprintln(stderr, i18n.Tf(
				"Backed up previous credentials to %s",
				"已备份原凭据到 %s",
				backupPath,
			))
		}
		return nil, backupPath, loginError(err, svc, backupPath)
	}

	if backupPath != "" {
		fmt.Fprintln(stdout, i18n.Tf(
			"Backed up previous credentials to %s",
			"已备份原凭据到 %s",
			backupPath,
		))
	}
	fmt.Fprintln(stdout, i18n.Tf(
		"Logged in and saved account %q (fingerprint: %s)",
		"已登录并保存账号 %q（指纹: %s）",
		meta.Alias,
		meta.Fingerprint,
	))
	return meta, backupPath, nil
}

// loginError adds actionable context for backup and post-sign-out failures without
// exposing credential payloads.
func loginError(err error, svc *service.Service, backupPath string) error {
	if err == nil {
		return nil
	}
	if backupPath != "" {
		hint := i18n.Tf(
			"previous credentials were backed up to %s; if needed, run `agy-account backup restore %s`",
			"原凭据已备份至 %s；如需手动恢复，请运行 `agy-account backup restore %s`",
			backupPath, filepath.Base(backupPath),
		)
		return fmt.Errorf("%w (%s)", err, hint)
	}
	if strings.Contains(strings.ToLower(err.Error()), "login recovery backup") {
		hint := i18n.Tf(
			"backup of existing credentials failed; login aborted before changing credentials; check permissions and free space in %s",
			"备份原凭据失败，未修改登录态；请检查 %s 的权限与剩余空间",
			storeBaseDir(svc),
		)
		return fmt.Errorf("%w (%s)", err, hint)
	}
	return err
}
