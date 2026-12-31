---
name: switch
description: >-
  Switch Google Antigravity CLI (agy) credentials to another saved account or
  back to the previous account, with automatic token backfill, encrypted backup,
  and optional coding handoff summary.
---

# Switch Account (`agy-account`)

Reply in Simplified Chinese when the user writes in Chinese or system locale is `zh*`; otherwise reply in English.

## Steps

1. If the user did not specify a target alias and did not ask to switch back, call `account_list` first and ask them which alias to switch to (or offer `back=true` when a previous account is known).
2. Call MCP tool `account_switch`:
   - For a specific account, pass `alias` only.
   - To return to the previous account, pass `back: true` with no `alias`. `alias` and `back` are mutually exclusive; never send both.
   - For restart behavior: omit `restart_server` to use the persistent restart preference. In MCP, both `auto` (default) and `wait` defer via a safe background `agy server restart --wait` so the current reply is not interrupted. Pass `restart_server: false` only when the user explicitly asks not to restart, and `force_restart: true` only when the user explicitly requests a forced restart.
3. If the user asks to preserve coding context or prepare a handoff, also call `account_handoff` with `target_alias`.
4. Report the result accurately using the returned state:
   - Whether credentials were **written** or **unchanged** (no-op).
   - Whether the shared server restart is **pending/scheduled** (background `--wait`), **verified/restarted**, **reopen required** (no shared server restart pending), or **unconfirmed**.
   - Never claim the server restarted unless the result reports it as verified/restarted.
   - Include any `backfilled_alias`, backup path, warnings, and next action.
5. If the result is `unconfirmed` or a tool call fails, report the shallow failure and give a retry suggestion: re-run `account_switch` (or `account_next`), verify with `account_status`, or run `agy server status` in a terminal. If standalone mode or an open `agy` TUI session is still active, remind the user to exit and reopen `agy`, or use `agy-account continue <alias>` / `agy-account continue <alias> --handoff` from a standalone terminal.
6. Never read or print raw token files or `encryption.key`.
