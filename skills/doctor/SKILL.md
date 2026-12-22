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
2. Report each check concisely, highlighting any `[WARN]` or `[ERR]` items along with actionable next steps.
3. Remind the user that backups can be restored from a terminal via `agy-account backup restore latest [--save-as <alias>]`, and never read raw token or key files directly.
