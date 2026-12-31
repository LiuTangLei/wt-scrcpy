#!/bin/sh
# In an interactive SSH terminal, as the same account used for SFTP.
set -eu
umask 077
PATH=/usr/sbin:/usr/bin:/sbin:/bin
export PATH

if [ "$#" -eq 1 ] && [ "$1" = browser ]; then
    file=browser.wt-browser
elif [ "$#" -eq 1 ] && [ "$1" = device ]; then
    file=device.wt-device
else
    printf '%s\n' 'sh deploy/transfer.sh browser' 'sh deploy/transfer.sh device' >&2
    exit 1
fi
if [ "$(id -u)" -eq 0 ]; then
    printf '%s\n' 'Use your regular SFTP account. 请用普通 SFTP 账号运行此脚本。' >&2
    exit 1
fi

# Only reading the selected service credential requires elevated access.
dir=$(mktemp -d "$HOME/wt-transfer.XXXXXXXX")
trap 'rm -f -- "$dir/$file"; rmdir -- "$dir"' EXIT
trap 'exit 1' HUP INT TERM
sudo cat "/etc/wt-scrcpy/$file" > "$dir/$file"
test -s "$dir/$file"

printf '%s\n' 'Download this file over SFTP. 请用同一账号通过 SFTP 下载此文件。' \
    "$dir/$file" \
    'After download, press Enter to remove the temporary copy.' \
    '下载完成后按回车删除临时副本。'
read -r answer || :
