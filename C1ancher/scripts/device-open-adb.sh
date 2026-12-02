#!/bin/sh
set -eu
PATH=/bin:/sbin:/usr/bin:/usr/sbin
export PATH
umask 077

target=/etc/init.d/S90usb
root_backup=/etc/init.d/S90usb.c1-original
# /usr/data/c1/recovery is disposable core data, never a recovery dependency.
storage_dir=/storage/c1/recovery/open-adb
storage_backup=$storage_dir/S90usb.original
staged_candidate=${0%/*}/S90usb.open
root_writable=0
rollback_needed=0

fail() { echo "USB_ERROR $*" >&2; exit 1; }
safe_path() (
    case "$1" in /*) ;; *) fail path-not-absolute ;; esac
    case "$1" in *[!A-Za-z0-9_./+-]*|*/../*|*/./*|*/..|*/.) fail unsafe-path ;; esac
    checked=$1
    while [ "$checked" != / ]; do
        [ ! -L "$checked" ] || fail "symlink:$checked"
        [ ! -e "$checked" ] || [ -f "$checked" ] || [ -d "$checked" ] || fail "special-file:$checked"
        checked=${checked%/*}; [ -n "$checked" ] || checked=/
    done
)
regular() {
    safe_path "$1" || fail unsafe-path
    [ -f "$1" ] && [ "$(stat -c %h "$1")" = 1 ] || fail "not-single-link-file:$1"
}
hash_file() (
    value=$(sha256sum "$1") || exit 1
    printf '%s\n' "${value%% *}"
)
require_hash() {
    regular "$1"
    [ "$(hash_file "$1")" = "$2" ] || fail "hash mismatch:$1"
}
root_is_read_only() {
    while IFS=' ' read -r device mountpoint filesystem options remainder; do
        [ "$mountpoint" = / ] || continue
        case ",$options," in *,ro,*) return 0 ;; *) return 1 ;; esac
    done < /proc/mounts
    return 1
}
remount_root_rw() {
    root_writable=1
    /bin/mount -o remount,rw / || fail root-remount-rw-failed
    root_is_read_only && fail root-did-not-become-writable
    return 0
}
remount_root_ro() {
    if [ "$root_writable" -eq 1 ]; then
        sync || return 1
        /bin/mount -o remount,ro / || return 1
        root_is_read_only || return 1
        root_writable=0
    fi
}
copy_atomic() (
    source=$1; destination=$2; expected=$3; mode=$4
    require_hash "$source" "$expected"
    safe_path "$destination" || exit 1
    if [ -e "$destination" ]; then regular "$destination"; fi
    temporary=$destination.new.$$
    safe_path "$temporary" || exit 1
    [ ! -e "$temporary" ] || fail interrupted-file-copy
    (set -C; : >"$temporary") || exit 1
    cp "$source" "$temporary" || exit 1
    chmod "$mode" "$temporary" || exit 1
    require_hash "$temporary" "$expected"
    mv -f "$temporary" "$destination" || exit 1
    sync || exit 1
)
cleanup() {
    status=$?
    set +e
    trap - 0 1 2 15
    if [ "$status" -ne 0 ] && [ "$rollback_needed" -eq 1 ]; then
        if root_is_read_only; then
            root_writable=1
            /bin/mount -o remount,rw / || echo 'USB_ERROR rollback-remount-failed' >&2
        fi
        if ! root_is_read_only; then
            root_writable=1
            copy_atomic "$root_backup" "$target" "$original_hash" 755 || echo 'USB_ERROR rollback-copy-failed' >&2
        fi
    fi
    if [ "$root_writable" -eq 1 ]; then
        if ! remount_root_ro; then echo 'USB_ERROR root-remount-ro-failed' >&2; status=1; fi
    fi
    exit "$status"
}
trap cleanup 0
trap 'exit 129' 1
trap 'exit 130' 2
trap 'exit 143' 15

check_authentication() {
    # Even dangling key links are existing authentication configuration.
    for key in /adb_keys /data/misc/adb/adb_keys; do
        [ ! -e "$key" ] && [ ! -L "$key" ] || fail "existing-authentication-key:$key"
    done
}
check_existing_backups() {
    for backup in "$root_backup" "$storage_backup"; do
        safe_path "$backup"
        if [ -e "$backup" ]; then require_hash "$backup" "$original_hash"; fi
    done
}
ensure_backups() {
    # Validate BOTH existing objects before repairing either missing object.
    # A changed startup script can never serve as its own original backup.
    check_existing_backups
    if [ -e "$root_backup" ]; then original_source=$root_backup
    elif [ -e "$storage_backup" ]; then original_source=$storage_backup
    else
        require_hash "$target" "$original_hash"
        original_source=$target
    fi
    safe_path "$storage_dir"
    mkdir -p "$storage_dir"
    safe_path "$storage_dir"
    [ "$(stat -c %u "$storage_dir")" = 0 ] || fail recovery-directory-owner
    chmod 700 "$storage_dir"
    if [ ! -e "$storage_backup" ]; then copy_atomic "$original_source" "$storage_backup" "$original_hash" 755; fi
    if [ ! -e "$root_backup" ]; then
        remount_root_rw
        copy_atomic "$storage_backup" "$root_backup" "$original_hash" 755
        remount_root_ro || fail root-remount-ro-failed
    fi
    require_hash "$root_backup" "$original_hash"
    require_hash "$storage_backup" "$original_hash"
}
persist_recovery_helper() (
    # This uploaded helper was authenticated by the host. Historical helper
    # contents may differ, but links/special objects are never overwritten.
    copy_atomic "$0" "$storage_dir/device-open-adb.sh" "$(hash_file "$0")" 700
    manifest=$storage_dir/manifest.txt
    safe_path "$manifest"
    if [ -e "$manifest" ]; then regular "$manifest"; fi
    temporary=$manifest.new.$$
    safe_path "$temporary" || exit 1
    [ ! -e "$temporary" ] || fail interrupted-manifest-copy
    (set -C; : >"$temporary") || exit 1
    {
        echo 'feature=open-root-adb'
        echo "original_sha256=$original_hash"
        echo "installed_sha256=$installed_hash"
        echo 'authentication=none'
        echo 'usb_functions=adb,mtp'
        echo 'restore_command=sh device-open-adb.sh uninstall ORIGINAL_SHA256 INSTALLED_SHA256'
    } >"$temporary"
    chmod 600 "$temporary"
    mv -f "$temporary" "$manifest"
    sync
)
install_open_adb() {
    check_authentication
    require_hash "$staged_candidate" "$installed_hash"
    case "$current_hash" in "$original_hash"|"$installed_hash") ;; *) fail unexpected-startup-hash ;; esac
    # Validate persistent output paths before any root mutation.
    for output in "$storage_dir/device-open-adb.sh" "$storage_dir/manifest.txt"; do
        safe_path "$output"
        if [ -e "$output" ]; then regular "$output"; fi
    done
    ensure_backups
    if [ "$current_hash" = "$installed_hash" ]; then
        persist_recovery_helper
        root_is_read_only || fail root-not-read-only
        echo 'open root ADB is already installed; persistent recovery revalidated'
        return
    fi
    rollback_needed=1
    remount_root_rw
    copy_atomic "$staged_candidate" "$target" "$installed_hash" 755
    require_hash "$target" "$installed_hash"
    remount_root_ro || fail root-remount-ro-failed
    persist_recovery_helper
    root_is_read_only || fail root-not-read-only
    rollback_needed=0
    echo 'open root ADB installed; reboot is required for cold-start verification'
}
verify_open_adb() {
    # Verification is read-only; only explicit install/continue repairs copies.
    require_hash "$target" "$installed_hash"
    require_hash "$root_backup" "$original_hash"
    require_hash "$storage_backup" "$original_hash"
    check_authentication
    root_is_read_only || fail root-not-read-only
    pidof adbd >/dev/null
    [ -d /sys/kernel/config/usb_gadget/demo/configs/c.1/ffs.adb ]
    [ -d /sys/kernel/config/usb_gadget/demo/configs/c.1/ffs.mtp ]
    echo 'open root ADB persistent state verified'
}
uninstall_open_adb() {
    check_existing_backups
    if [ "$current_hash" = "$original_hash" ]; then
        echo 'original USB startup is already restored'
        return
    fi
    [ "$current_hash" = "$installed_hash" ] || fail unexpected-startup-hash
    ensure_backups
    remount_root_rw
    copy_atomic "$root_backup" "$target" "$original_hash" 755
    require_hash "$target" "$original_hash"
    remount_root_ro || fail root-remount-ro-failed
    echo 'original MTP-only USB startup restored; reboot is required'
}

action=${1:-}
original_hash=${2:-}
installed_hash=${3:-}
[ "$#" = 3 ] || fail usage
case "$action" in install|verify|uninstall) ;; *) fail usage ;; esac
for digest in "$original_hash" "$installed_hash"; do
    printf '%s\n' "$digest" | grep -Eq '^[0-9a-f]{64}$' || fail invalid-digest
done
[ "$original_hash" = c2b278b283e9bf851461d9e8f6edfd207cec3b120585f0e091777d163562e965 ] || fail unknown-factory-baseline
[ "$original_hash" != "$installed_hash" ] || fail unchanged-candidate
root_is_read_only || fail root-must-enter-read-only
regular "$0"
regular "$target"
current_hash=$(hash_file "$target")
case "$action" in
    install) install_open_adb ;;
    verify) verify_open_adb ;;
    uninstall) uninstall_open_adb ;;
esac
root_is_read_only || fail root-must-exit-read-only
