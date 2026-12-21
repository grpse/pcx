# The waiting shell owns ble.sh's resize trap. Keep it out of the foreground
# job while Rex resizes a split. pcx handles its own SIGWINCH.
function pcx {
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
