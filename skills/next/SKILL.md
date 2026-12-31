---
name: next
description: >-
  Recommend or switch to the next available Google Antigravity CLI (agy) account
  based on priority, cached quota thresholds, and round-robin rotation.
---

# Smart Next Account (`agy-account`)

Reply in Simplified Chinese when the user writes in Chinese or system locale is `zh*`; otherwise reply in English.

## Steps

1. Parse optional hints from the user's message:
   - `group`: `"gemini"` or `"3p"`/`"claude"` if specified.
   - `min_quota`: integer `0-100` if the user mentions a threshold.
   - `only_if_low`: `true` if the user asks to switch only when current quota is low.
   - `apply`: `true` only if the user explicitly asks to switch now; otherwise default to `false` (preview first).
2. Call MCP tool `account_next` with those parameters (when `apply: true`, it automatically schedules a safe background `agy server restart --wait` if the shared server is running).
3. Show the recommended account, selection reason, and cached quota summary. If applied, report whether server restart was scheduled and remind the user to exit and reopen standalone `agy` sessions (or run `agy-account continue --next` in a terminal).
