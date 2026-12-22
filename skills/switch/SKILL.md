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
2. Call MCP tool `account_switch` with `alias` (keep `restart_server: false` inside an active turn unless the user explicitly asks to restart immediately).
3. If the user asks to preserve coding context or prepare a handoff, also call `account_handoff` with `target_alias`.
4. Report the switch result (including any `backfilled_alias`, backup path, and warnings) and remind the user:
   - Exit and reopen `agy` (and run `agy server restart` if the shared server is running), or use `agy-account continue <alias>` / `agy-account continue <alias> --handoff` from a standalone terminal.
5. Never read or print raw token files or `encryption.key`.
