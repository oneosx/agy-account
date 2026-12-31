# Fish completion for agy-account.

function __agy_account_complete
    set -l tokens (commandline -opc)
    set -l current (commandline -ct)
    if test (count $tokens) -gt 0
        set -e tokens[1]
    end
    agy-account __complete $tokens "$current" 2>/dev/null
end

complete -c agy-account -f -a '(__agy_account_complete)'
