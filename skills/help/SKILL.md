---
name: help
description: >-
  Show the agy-account plugin command reference, available slash commands,
  CLI workflows, and environment variables for managing Google Antigravity CLI accounts.
---

# agy-account Help

Reply in Simplified Chinese when the user writes in Chinese or system locale is `zh*`; otherwise reply in English.

Present a concise quick-reference of `agy-account` capabilities:

- **Slash Commands**:
  - `/agy-account:list` — List saved accounts, distinguishing actual live account vs last-recorded active alias, priority, cached quota display (cache age/windows, estimated vs measured), and shallow live status (`account_list`, `account_status`).
  - `/agy-account:switch [alias]` — Switch active credentials to an alias, or use `back=true` with no alias to return to the previous account (mutually exclusive), with auto-backfill and safety backup (`account_switch`, `account_handoff`).
  - `/agy-account:next [group] [min-quota]` — Preview (read-only) or apply smart rotation by priority/quota; omitted `group`/`min_quota` use persistent preference defaults (`account_next`).
  - `/agy-account:save <alias>` — Save current login snapshot or edit account metadata (`account_save`, `account_edit`, `account_remove`).
  - `/agy-account:usage` — Query & cache current quota usage with human-readable cache age/windows and estimated vs measured display, or inspect offline local stats (`account_usage`, `account_stats`).
  - `/agy-account:doctor` — Run diagnostics and list pre-switch backups (`account_doctor`, `account_backups`).
  - `/agy-account:help` — Show this guide.
- **Restart & Preference Behavior**:
  - Persistent preferences supply defaults for `account_next` (`group`, `min_quota`) and restart behavior in switch/next/restore only when the corresponding option is omitted; explicit arguments always win.
  - In MCP, both `auto`/default and `wait` restart modes defer via background `agy server restart --wait` so the current reply is not interrupted; explicit `restart_server: false` skips restart and `force_restart: true` forces one.
  - Switch results distinguish credentials written vs unchanged, and shared server restart pending/scheduled vs verified/restarted vs reopen-required vs unconfirmed. Never claim an unverified restart.
- **Standalone Terminal Commands**:
  - `agy-account login <alias> [--no-browser]` — Sign in to a new account via interactive OAuth and save it.
  - `agy-account switch <alias>` / `agy-account next` — Switch credentials and follow persistent/CLI restart behavior (`--no-restart` to skip, `--strict` to abort if active sessions exist).
  - `agy-account usage --all` — Serially refresh cached quota for all enabled accounts and restore original credentials.
  - `agy-account continue [alias|--next] [--handoff] [--model <m>]` — Switch, restart `agy server`, and resume coding.
  - `agy-account export <file>` / `agy-account import <file> [--overwrite]` — Cross-machine AES-256-GCM encrypted bundle migration.
  - `agy-account backup list` / `agy-account backup restore latest` — Manage encrypted pre-switch backups; restore applies the persistent restart preference when restart behavior is omitted.

## Reporting Rules

- Report shallow tool statuses accurately; if a tool errors or returns pending/unconfirmed state, state that and offer a concrete retry/verification suggestion (re-run the tool, check `account_status`, or run `agy server status`).
- Previews are read-only; only perform mutations the user explicitly requested.

## Security Rules

- Never read or print raw token files (`~/.gemini/antigravity-cli/antigravity-oauth-token*`, `~/.gemini/antigravity-unified-session`) or `~/.config/agy-account/encryption.key`.
