---
name: doctor
description: >-
  Run agy-account environment diagnostics (binary, credential layers, shadowing files,
  key permissions, active agy processes, server status) and list encrypted pre-switch backups.
---

# Diagnostics & Backups (`agy-account`)

Reply in Simplified Chinese when the user writes in Chinese or system locale is `zh*`; otherwise reply in English.

## Steps

1. Call MCP tool `account_doctor` (and `account_backups` if the user asks about backups or recovery).
2. Report each check concisely and shallowly, highlighting any `[WARN]` or `[ERR]` items along with actionable next steps. Distinguish what was actually observed (e.g. keyring backend available vs functional, shared server running vs restart verified, actual live account vs last-recorded active alias) and never overstate unverified state.
3. If a check fails transiently or cannot confirm a state, report the shallow failure and suggest a retry (re-run `account_doctor` / `account_status` or run `agy-account doctor` in a terminal).
4. Remind the user that backups can be restored from a terminal via `agy-account backup restore latest [--save-as <alias>]`. When restart behavior is omitted, restore uses the persistent restart preference; use `--no-restart` only when explicitly requested. Never read raw token or key files directly.
