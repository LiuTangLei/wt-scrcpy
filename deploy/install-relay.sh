#!/bin/sh
# First installation on a Linux systemd host. Run from a verified Linux ZIP.
set -eu
umask 077
PATH=/usr/sbin:/usr/bin:/sbin:/bin
export PATH

fail() {
    printf '%s\n' "$@" >&2
    exit 1
}

if [ "$#" -eq 2 ] && [ "$1" = "-letsencrypt" ]; then
    unit=wt-scrcpy-auto.service
elif [ "$#" -eq 4 ] && [ "$1" = "-nginx" ]; then
    unit=wt-scrcpy.service
    for pem in "$3" "$4"; do
        case "$pem" in
            /*) [ -f "$pem" ] && [ -r "$pem" ] || fail "Cannot read $pem" ;;
            *) fail 'Use absolute, administrator-controlled certificate and key paths.' ;;
        esac
    done
else
    fail 'sudo sh deploy/install-relay.sh -letsencrypt phone.example.com' \
        'sudo sh deploy/install-relay.sh -nginx phone.example.com /path/fullchain.pem /path/privkey.pem' \
        'Use a dedicated name. Allow TCP 443 and UDP 443 (automatic TLS) or UDP 8443 (Nginx).' \
        "Passing -letsencrypt accepts the Let's Encrypt subscriber agreement." \
        'https://letsencrypt.org/repository/'
fi
case "$2" in
    *[!a-z0-9.-]*|.*|*..*|*.) fail 'Enter a lowercase domain without a scheme, path or port.' ;;
    *.*[a-z]*) ;;
    *) fail 'Enter a public DNS name, e.g. phone.example.com' ;;
esac
[ "$(id -u)" -eq 0 ] || fail 'Use sudo to install the system service.'
cd "$(dirname "$0")/.."
[ -x ./wt-scrcpy ] && [ -f "deploy/$unit" ] || fail 'Extract the complete Linux ZIP first.'
version=$(systemctl show --property=Version --value) || fail 'This installer requires a running systemd manager.'
major=${version%%[!0-9]*}
[ -n "$major" ] && [ "$major" -ge 247 ] || fail 'Use systemd 247 or newer for LoadCredential.'

config=/etc/wt-scrcpy
program=/usr/local/bin/wt-scrcpy
for item in "$config" "$program" /etc/systemd/system/wt-scrcpy-auto.service /etc/systemd/system/wt-scrcpy.service; do
    if [ -e "$item" ] || [ -L "$item" ]; then
        fail "Already exists: $item" 'Nothing overwritten. For upgrades see docs/relay.md.'
    fi
done
if command -v ss >/dev/null 2>&1; then
    if [ "$1" = "-letsencrypt" ]; then
        [ -z "$(ss -H -lntu 'sport = :443')" ] || fail 'Port 443 is busy. See docs/relay.md for the Nginx setup.'
    else
        [ -z "$(ss -H -lnt 'sport = :8787')" ] || fail 'TCP 8787 is busy.'
        [ -z "$(ss -H -lnu 'sport = :8443')" ] || fail 'UDP 8443 is busy.'
    fi
fi

# A typo or expired certificate must not leave a partial installation.
stage=$(mktemp -d /etc/.wt-scrcpy.XXXXXXXXXX)
trap 'rm -rf -- "$stage"' EXIT
if [ "$1" = "-letsencrypt" ]; then
    ./wt-scrcpy -init-relay "$stage/relay" -origin "https://$2" >/dev/null
    ./wt-scrcpy -relay "$stage/relay" -letsencrypt -check
else
    ./wt-scrcpy -init-relay "$stage/relay" -origin "https://$2" -udp-port 8443 >/dev/null
    # Keep using the live paths when the site's certificate is renewed.
    ln -s "$3" "$stage/relay/fullchain.pem"
    ln -s "$4" "$stage/relay/privkey.pem"
    ./wt-scrcpy -relay "$stage/relay" -check
fi
mv -T -n "$stage/relay" "$config"
[ ! -d "$stage/relay" ] || fail "Already exists: $config"
install -D -m 0755 ./wt-scrcpy "$program"
install -D -m 0644 "deploy/$unit" "/etc/systemd/system/$unit"
systemctl daemon-reload
systemctl enable --now "$unit"
systemctl is-active --quiet "$unit" || fail "Check journalctl -u $unit"
printf '%s\n' "Browser / 浏览器         $config/browser.wt-browser" \
    "USB or Android / 设备端  $config/device.wt-device" \
    'Keep both files private. 请分开保管配置，请勿公开。' \
    'SFTP as your regular account / 普通账号通过 SFTP 领取配置' \
    '    sh deploy/transfer.sh browser' \
    '    sh deploy/transfer.sh device'
if [ "$1" = "-nginx" ]; then
    printf '%s\n' 'Review and include this server block in Nginx http, then test and reload Nginx:' \
        "    include $config/nginx.conf;" \
        '请核对站点配置，再将它引入 Nginx 的 http 块，检查后重载。现有站点未改动。'
else
    printf '%s\n' 'Initial TLS issuance can take a moment. 首次签发证书可能需要一些时间。'
fi
printf '%s\n' "Open https://$2 and choose Guide > Run test." \
    "打开 https://$2 在使用指南中检查连接。" \
    "Service log / 服务日志    journalctl -u $unit -f"
