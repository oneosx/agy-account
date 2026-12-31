# Bash completion for agy-account.
# Compatible with macOS Bash 3.2 and newer.

_agy_account_complete() {
    local cword="${COMP_CWORD:-0}"
    local cur="${COMP_WORDS[COMP_CWORD]:-}"
    local -a args
    local i
    args=()

    for ((i = 1; i <= cword; i++)); do
        args+=("${COMP_WORDS[i]:-}")
    done
    if [ "${#args[@]}" -eq 0 ]; then
        args=("")
    fi

    local out
    out="$(agy-account __complete "${args[@]}" 2>/dev/null)"

    COMPREPLY=()
    if [ -n "$out" ]; then
        local IFS=$'\n'
        COMPREPLY=( $(compgen -W "$out" -- "$cur") )
    fi
    return 0
}

complete -F _agy_account_complete agy-account
