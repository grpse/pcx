# The waiting shell owns ble.sh's resize trap. Keep it out of the foreground
# job while Rex resizes a split. pcx handles its own SIGWINCH.
function pcx {
    # A lazy node function lives only in this shell. Let its loader select
    # the Node version before the detached runner inherits our environment.
    if builtin declare -F _lazy_load_nvm >/dev/null &&
       [[ $(builtin declare -f node) == *"_lazy_load_nvm"* ]]; then
        _lazy_load_nvm || builtin printf '%s\n' 'pcx: nvm initialization failed, continuing with current PATH' >&2
    fi

    local saved_winch='' status=0
    if [[ -n ${REX_BLOCK-} && ${BLE_ATTACHED-} == 1 ]]; then
        saved_winch=$(builtin trap -p WINCH)
        case $saved_winch in
            *ble/builtin/trap/.handler*) builtin trap - WINCH ;;
            *) saved_winch='' ;;
        esac
    fi
    command pcx "$@" || status=$?
    if [[ -n $saved_winch ]]; then
        builtin eval "builtin $saved_winch"
    fi
    return "$status"
}
