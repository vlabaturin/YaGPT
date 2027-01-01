#!/bin/sh
# Local operator only: never launch from boot, heartbeat or a remote job.
# Do not change Pairable, start an agent, trust devices or power the radio on.
set -eu
case "$#:${1:-}" in
    1:status|1:visible) ;;
    *) echo "usage: bluetooth.sh status|visible" >&2; exit 2 ;;
esac
command -v dbus-send >/dev/null || { echo "dbus-send required" >&2; exit 1; }
bus=system
if [ -S /tmp/btbus/socket ]; then
    export DBUS_SYSTEM_BUS_ADDRESS=unix:path=/tmp/btbus/socket
    bus=private
fi
call() {
    dbus-send --system --print-reply --reply-timeout=2500 --dest=org.bluez \
        /org/bluez/hci0 "org.freedesktop.DBus.Properties.$1" \
        string:org.bluez.Adapter1 "string:$2" ${3:+"$3"}
}
get() {
    reply=$(call Get "$1") || return 1
    value=$(printf '%s\n' "$reply" | awk -v t="$2" 'NF>=2 && $(NF-1)==t {print $NF}')
    case "$2:$value" in
        boolean:true|boolean:false) ;;
        uint32:*) case "$value" in ""|*[!0-9]*) return 1;; esac ;;
        *) return 1 ;;
    esac
    printf '%s\n' "$value"
}
set_property() { call Set "$1" "variant:$2:$3" >/dev/null; }
powered=$(get Powered boolean)
pairable=$(get Pairable boolean)
visible=$(get Discoverable boolean)
timeout=$(get DiscoverableTimeout uint32)
printf 'bus=%s powered=%s pairable=%s discoverable=%s timeout_s=%s\n' \
    "$bus" "$powered" "$pairable" "$visible" "$timeout"
[ "$1" = visible ] || exit 0
[ "$powered" = true ] || { echo "Bluetooth is off; no changes" >&2; exit 1; }
[ "$visible" = false ] || { echo "Already visible; no changes" >&2; exit 0; }
[ "$pairable" = true ] || echo "Pairing is disabled; only visibility will change" >&2
# Set the adapter timer BEFORE making the device visible. Even a killed
# shell cannot leave the speaker indefinitely discoverable.
cleanup() {
    trap - EXIT INT TERM HUP
    now=$(get DiscoverableTimeout uint32) || exit 1
    [ "$now" = 60 ] || return 0
    set_property Discoverable boolean false || exit 1
    [ "$(get Discoverable boolean)" = false ] || exit 1
    set_property DiscoverableTimeout uint32 "$timeout" || exit 1
}
trap cleanup EXIT
trap 'exit 1' INT TERM HUP
set_property DiscoverableTimeout uint32 60
[ "$(get DiscoverableTimeout uint32)" = 60 ] || exit 1
set_property Discoverable boolean true
[ "$(get Discoverable boolean)" = true ] || exit 1
echo "Discoverable for up to 60 seconds. Check Bluetooth on your phone."
sleep 60
