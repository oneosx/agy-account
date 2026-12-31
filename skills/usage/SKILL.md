---
name: usage
description: >-
  Check and cache Google Antigravity CLI (agy) account quota usage via official `agy usage --json`,
  or view purely offline local session and token usage statistics.
---

# Quota Usage & Local Stats (`agy-account`)

Reply in Simplified Chinese when the user writes in Chinese or system locale is `zh*`; otherwise reply in English.

## Steps

1. If the user asks for local/offline statistics (`stats`), call MCP tool `account_stats` (default `days: 7`, or `0` for all time).
2. If the user asks to batch-refresh all saved accounts (`usage --all`), inform them that batch rotation must be run in a standalone terminal after closing active `agy` sessions: `agy-account usage --all`.
3. Otherwise call MCP tool `account_usage` (which runs official `agy usage --json` and automatically caches the quota summary onto the active account).
4. Present remaining percentages and reset times cleanly by model group (Gemini Models vs Claude/GPT models), and suggest `/agy-account:next` if any group is exhausted.
