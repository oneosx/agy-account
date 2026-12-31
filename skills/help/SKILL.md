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
  - `/agy-account:list` — List saved accounts, priority, cached quota, and live match (`account_list`, `account_status`).
  - `/agy-account:switch [alias]` — Switch active credentials with auto-backfill and safety backup (`account_switch`, `account_handoff`).
  - `/agy-account:next [group] [min-quota]` — Smart-rotate to the next enabled account by priority/quota (`account_next`).
  - `/agy-account:save <alias>` — Save current login snapshot or edit account metadata (`account_save`, `account_edit`, `account_remove`).
  - `/agy-account:usage` — Query & cache current quota usage or inspect offline local stats (`account_usage`, `account_stats`).
  - `/agy-account:doctor` — Run diagnostics and list/restore pre-switch backups (`account_doctor`, `account_backups`).
  - `/agy-account:help` — Show this guide.
- **Standalone Terminal Commands**:
  - `agy-account login <alias> [--no-browser]` — Sign in to a new account via interactive OAuth and save it.
  - `agy-account switch <alias>` / `agy-account next` — Switch credentials and automatically restart the running `agy server` (`--no-restart` to skip, `--strict` to abort if active sessions exist).
  - `agy-account usage --all` — Serially refresh cached quota for all enabled accounts and restore original credentials.
  - `agy-account continue [alias|--next] [--handoff] [--model <m>]` — Switch, restart `agy server`, and resume coding.
  - `agy-account export <file>` / `agy-account import <file> [--overwrite]` — Cross-machine AES-256-GCM encrypted bundle migration.
  - `agy-account backup list` / `agy-account backup restore latest` — Manage encrypted pre-switch backups.

## Security Rules

- Never read or print raw token files (`~/.gemini/antigravity-cli/antigravity-oauth-token*`, `~/.gemini/antigravity-unified-session`) or `~/.config/agy-account/encryption.key`.
