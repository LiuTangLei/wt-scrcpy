#!/bin/sh
# First installation of only the wt-scrcpy backend on a Linux systemd host.
set -eu
umask 077
PATH=/usr/sbin:/usr/bin:/sbin:/bin
export PATH

fail() {
    printf '%s\n' "$@" >&2
    exit 1
}

if [ "$#" -lt 1 ] || [ "$#" -gt 2 ]; then
    fail 'sudo sh deploy/install-relay.sh WEB_ADDRESS [PUBLIC_UDP_ADDRESS]' \
        'sudo sh deploy/install-relay.sh phone.example.com' \
        'sudo sh deploy/install-relay.sh 192.0.2.10:9443 :8443' \
        'sudo sh deploy/install-relay.sh phone.example.com media.example.com:8443'
fi
[ "$(id -u)" -eq 0 ] || fail 'Use sudo to install the system service.'
cd "$(dirname "$0")/.."
unit=wt-scrcpy.service
[ -x ./wt-scrcpy ] && [ -f "deploy/$unit" ] || fail 'Extract the complete Linux ZIP first.'
version=$(systemctl show --property=Version --value) || fail 'This installer requires a running systemd manager.'
major=${version%%[!0-9]*}
[ -n "$major" ] && [ "$major" -ge 247 ] || fail 'Use systemd 247 or newer for LoadCredential.'

config=/etc/wt-scrcpy
program=/usr/local/bin/wt-scrcpy
for item in "$config" "$program" "/etc/systemd/system/$unit"; do
    if [ -e "$item" ] || [ -L "$item" ]; then
        fail "Already exists: $item" 'Nothing overwritten. For upgrades see docs/relay.md.'
    fi
done
if command -v ss >/dev/null 2>&1; then
    [ -z "$(ss -H -lnt 'sport = :8787')" ] || fail 'TCP 8787 is busy. See docs/relay.md for custom listeners.'
    [ -z "$(ss -H -lnu 'sport = :8443')" ] || fail 'UDP 8443 is busy. See docs/relay.md for custom listeners.'
fi

stage=$(mktemp -d /etc/.wt-scrcpy.XXXXXXXXXX)
trap 'rm -rf -- "$stage"' EXIT
# Let the application normalize URLs, IP literals and ports. Never render
# user input into shell commands, proxy directives or the service unit.
./wt-scrcpy -init-relay "$stage/relay" -proxy -origin "$1" -media "${2-}" >/dev/null
./wt-scrcpy -relay "$stage/relay" -check
mv -T -n "$stage/relay" "$config"
[ ! -d "$stage/relay" ] || fail "Already exists: $config"
install -D -m 0755 ./wt-scrcpy "$program"
install -D -m 0644 "deploy/$unit" "/etc/systemd/system/$unit"
systemctl daemon-reload
systemctl enable --now "$unit"
systemctl is-active --quiet "$unit" || fail "Check journalctl -u $unit"

page=$(sed -n '2p' "$config/browser.wt-browser")
media=$(sed -n '4s,^https://,,p' "$config/device.wt-device")
case "$media" in
    *]) media="$media:443" ;;
    *:*) ;;
    *) media="$media:443" ;;
esac
printf '%s\n' \
    "Web    $page -> http://127.0.0.1:8787" \
    "UDP    $media -> UDP 8443" \
    'Proxy the whole HTTPS site here, preserve Host. Route UDP separately.' \
    '请把整站 HTTPS 反代到上面的本机地址，保留原 Host。另行放通或转发 UDP。' \
    'Your website and certificates are unchanged. 未修改网站和证书。' \
    "Browser / 浏览器         $config/browser.wt-browser" \
    "USB or Android / 设备端  $config/device.wt-device" \
    'Keep both files private. Leave transport.key on this server.' \
    '请分开保管两份配置。transport.key 只留在中继服务器。' \
    'SFTP as your regular account / 普通账号通过 SFTP 领取配置' \
    '    sh deploy/transfer.sh browser' \
    '    sh deploy/transfer.sh device' \
    "Open $page and choose Guide > Run test." \
    "打开 $page 在使用指南中检查连接。" \
    "Service log / 服务日志    journalctl -u $unit -f"
