---
name: save
description: >-
  Save the currently signed-in Google Antigravity CLI (agy) account as an encrypted snapshot,
  or edit saved account metadata (note, email, priority, disabled state) and manage profiles.
---

# Save or Edit Account (`agy-account`)

Reply in Simplified Chinese when the user writes in Chinese or system locale is `zh*`; otherwise reply in English.

## Steps

1. **Save current login**:
   - If the user gave an alias, call MCP tool `account_save` with `alias` (and optional `email`, `note`). Only save when the user requested it.
   - If no alias was given, call `account_status` to check the live email (and distinguish the actual live account from the last-recorded active alias) and ask the user for the desired alias. If the status is shallow/unknown, say so rather than assuming a signed-in account.
2. **Edit metadata / disable / enable**:
   - Call MCP tool `account_edit` with `alias` and any requested `note`, `email`, `priority`, or `disabled` fields. Only mutate fields the user requested.
3. **Add a brand-new account via OAuth**:
   - Interactive OAuth requires a terminal; instruct the user to run `agy-account login <alias>` (or `--no-browser` on headless Linux).
4. **Delete a saved profile**:
   - Call MCP tool `account_remove` only when the user explicitly requests deleting a specific alias.
5. If a tool fails, report the shallow error and suggest a retry (re-run the same tool or `account_status`; use `agy-account doctor` in a terminal for deeper checks).
6. Never inspect raw token files or `encryption.key`.
