#compdef agy-account

# Zsh completion for agy-account.
# Works both with `eval "$(agy-account completion zsh)"` and as an autoloaded
# completion file named `_agy_account` in $fpath.

_agy_account() {
    local -a args candidates
    local out

    if (( CURRENT > 1 )); then
        args=("${(@)words[2,CURRENT]}")
    else
        args=("")
    fi

    out="$(agy-account __complete "${args[@]}" 2>/dev/null)"
    if [ -n "$out" ]; then
        candidates=("${(@f)out}")
        compadd -a candidates
    fi
}

if [ "$funcstack[1]" = "_agy_account" ]; then
    _agy_account "$@"
elif (( $+functions[compdef] )); then
    compdef _agy_account agy-account
fi
