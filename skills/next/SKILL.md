---
name: next
description: >-
  Recommend or switch to the next available Google Antigravity CLI (agy) account
  based on priority, cached quota thresholds, and round-robin rotation.
---

# Smart Next Account (`agy-account`)

Reply in Simplified Chinese when the user writes in Chinese or system locale is `zh*`; otherwise reply in English.

## Steps

1. Parse only the optional hints explicitly present in the user's message:
   - `group`: `"gemini"` or `"3p"`/`"claude"` if specified.
   - `min_quota`: integer `0-100` if the user mentions a threshold.
   - `only_if_low`: `true` if the user asks to switch only when current quota is low.
   - `apply`: `true` only if the user explicitly asks to switch now; otherwise leave it `false` (preview first).
2. Omit `group`/`min_quota` when the user did not specify them so the tool applies persistent preference defaults. Explicit values always win (including an explicit `min_quota: 0` or empty group).
3. For restart behavior, omit `restart_server` to use the persistent restart preference. In MCP, `auto`/default and `wait` both defer via a safe background `agy server restart --wait` without interrupting the current reply; pass `restart_server: false` only when the user explicitly asks not to restart, and `force_restart: true` only on explicit request.
4. Call MCP tool `account_next`. A preview (`apply: false`) is read-only: it must not switch credentials, schedule restarts, or mutate account state. Only call with `apply: true` when the user requested a mutation.
5. Show the recommended account, selection reason, and human-readable quota display (cache age, windows, and estimated vs measured). Do not present cached/estimated quota as a live measurement. If applied, report the switch state accurately: credentials written vs unchanged, and shared server restart pending/scheduled vs verified/restarted vs reopen-required vs unconfirmed. Never claim a restart is verified when it is pending or unconfirmed.
6. If skipped, show the reason. If the tool fails or the switch state is unconfirmed, report the shallow result and suggest a retry (re-run `account_next`, verify with `account_status`, or run `agy server status` in a terminal). Remind the user to exit and reopen standalone `agy` sessions (or run `agy-account continue --next` in a terminal) when a reopen is required.
