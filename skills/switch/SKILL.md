---
name: switch
description: >-
  Switch Google Antigravity CLI (agy) credentials to another saved account
  with automatic token backfill, encrypted backup, and optional coding handoff summary.
---

# Switch Account (`agy-account`)

Reply in Simplified Chinese when the user writes in Chinese or system locale is `zh*`; otherwise reply in English.

## Steps

1. If the user did not specify a target alias, call `account_list` first and ask them which alias to switch to.
2. Call MCP tool `account_switch` with `alias` (by default it schedules a safe background `agy server restart --wait` when the shared server is running without interrupting the current reply; pass `restart_server: false` only if the user asks not to restart).
3. If the user asks to preserve coding context or prepare a handoff, also call `account_handoff` with `target_alias`.
4. Report the switch result (including any `backfilled_alias`, backup path, whether `server_restart_scheduled` / `server_restarted` happened, and warnings) and remind the user:
   - If the shared server was not running (standalone mode) or an open `agy` TUI session is still active, exit and reopen `agy`, or use `agy-account continue <alias>` / `agy-account continue <alias> --handoff` from a standalone terminal.
5. Never read or print raw token files or `encryption.key`.
