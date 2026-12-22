---
name: list
description: >-
  List all saved Google Antigravity CLI (agy) accounts, active profile,
  priority, disabled state, cached quota summary, and live login status.
---

# List Accounts (`agy-account`)

Reply in Simplified Chinese when the user writes in Chinese or system locale is `zh*`; otherwise reply in English.

## Steps

1. Call MCP tools `account_list` and `account_status` in parallel.
2. Summarize concisely in bullet points or a compact table:
   - Current live login email, keyring status, and `agy server` status.
   - All saved accounts with alias, active/live match state, priority, disabled flag, cached quota summary, email, note, and short fingerprint.
3. Never read or display raw token files or `encryption.key`.
