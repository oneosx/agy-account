---
name: list
description: >-
  List all saved Google Antigravity CLI (agy) accounts, actual live account vs
  last-recorded active alias, priority, disabled state, cached quota display,
  and shallow login/server status.
---

# List Accounts (`agy-account`)

Reply in Simplified Chinese when the user writes in Chinese or system locale is `zh*`; otherwise reply in English.

## Steps

1. Call MCP tools `account_list` and `account_status` in parallel.
2. Summarize concisely in bullet points or a compact table:
   - **Actual live account** (matched live alias/email, unmatched live credentials, or none) separately from the **last-recorded active alias**. If they differ, call out the mismatch instead of assuming the recorded alias is live.
   - Shallow status only: login email, keyring backend/availability, and whether the shared `agy server` reports running. Do not claim credentials are verified, synced, or restarted beyond what the tools returned.
   - All saved accounts with alias, recorded-active/live-match flags, priority, disabled flag, email, note, short fingerprint, and cached quota.
   - Present cached quota using the human-readable quota display (cache age, time windows, and estimated vs measured). Say "unchecked" when no cached quota exists; do not present stale/estimated values as fresh measurements.
3. If either tool fails or returns warnings, report the shallow error/warning accurately and suggest a concrete retry (re-run `account_list`/`account_status`, or run `agy-account doctor` in a terminal).
4. Never read or display raw token files or `encryption.key`.
