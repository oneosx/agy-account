package main

import (
	"errors"
	"fmt"
	"io"

	"agy-account/internal/i18n"
	"agy-account/internal/service"
)

func previewSwitch(svc *service.Service, alias string, back, asJSON bool, w io.Writer) error {
	if back {
		var err error
		alias, err = svc.Store.PreviousAlias()
		if err != nil {
			return err
		}
		if alias == "" {
			return errors.New(i18n.T("no previous account recorded", "没有已确认的上一个账号"))
		}
	}
	if alias == "" {
		return errors.New(i18n.T("--dry-run requires an alias or --back", "--dry-run 需要指定别名或 --back"))
	}
	accounts, _, err := svc.Store.List()
	if err != nil {
		return err
	}
	for _, account := range accounts {
		if account.Alias == alias {
			if asJSON {
				return writeJSON(w, map[string]any{"alias": alias, "dry_run": true, "back": back})
			}
			_, err := fmt.Fprintln(w, i18n.Tf("[dry-run] Target account: %q", "[预览] 目标账号：%q", alias))
			return err
		}
	}
	return errors.New(i18n.Tf("no saved account named %q", "没有名为 %q 的保存账号", alias))
}
