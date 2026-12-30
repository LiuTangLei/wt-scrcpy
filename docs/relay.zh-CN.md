# 家里没有公网 IP，怎样用域名远控

[返回首页](../README.zh-CN.md) · [English](relay.md) · [安全说明](../SECURITY.md)

只要有一台自己信任、能接收 UDP 的公网服务器，就可以让家里的 USB 网关或安卓手机主动连接它。家里不需要端口映射、动态域名、固定 IP 或额外的穿透服务。一个中继同时服务一台手机和一个操作者。

```text
iPhone Safari ── TCP 443 ──▶ 云端 Nginx ── HTTPS ──▶ 本机 127.0.0.1:8787
              └─ UDP 8443 ─▶ 云端 wt-scrcpy 中继 ◀─ UDP 8443 ── 安卓 APK 或家用电脑
```

网页走 HTTPS。视频、音频和操作都走 WebTransport，两端都主动发起连接。中继只转发压缩流，无需显卡。**两条连接分别加密，中继能读取画面、声音和操作。** 请使用自管服务器，保护系统、Nginx 和证书。请勿把 ADB、无线调试、配对端口或家庭局域网暴露到公网。

## 1. 选择入口

| 云服务器现状 | 浏览器打开 | 设备端填写 | 入口配置 |
| --- | --- | --- | --- |
| TCP 443 已有其他网站 | `https://phone.example.com` | `https://phone.example.com:8443` | 推荐，按下文分端口 |
| 独占同一地址的 TCP 和 UDP 443 | `https://phone.example.com` | `https://phone.example.com` | 见文末同端口方案 |

下文用 `phone.example.com` 举例，实际使用时统一替换。把域名的 A 记录指向服务器。示例监听 IPv4，仅在 IPv6 也能接通两个端口时才发布 AAAA。使用纯 DNS 解析，确保两个端口都能到达这台服务器。申请包含这个名字、浏览器和安卓系统都信任的完整证书链。

在云安全组和系统防火墙放行 **TCP 443 和 UDP 8443**，能限制来源时尽量限制。只允许本机访问 8787。普通 HTTP 反代、网页鉴权、仅支持 TCP 的隧道或 CDN 无法代替 UDP 入口。两端所在网络也要允许出站 UDP。若网络只放行 UDP 443，可以用文末方案。

## 2. 准备服务和两把密钥

解压匹配云服务器架构的 Linux ZIP，核对 `SHA256SUMS`。以下在解压目录执行，使用可以管理专用配置目录的账号。原生服务示例将四个文件仅授予管理员读取。把证书和私钥放到 `/etc/wt-scrcpy/fullchain.pem` 和 `/etc/wt-scrcpy/privkey.pem`，保留证书续期流程。云端无需 ADB。

```sh
umask 077
install -d -m 700 /etc/wt-scrcpy
./wt-scrcpy -generate-token /etc/wt-scrcpy/browser.key
./wt-scrcpy -generate-token /etc/wt-scrcpy/device.key
```

私下把 `browser.key` 的内容交给操作者，设备端只拿 `device.key`。这两把密钥必须不同，不要放到 URL、命令行参数、截图或配置仓库。生成命令会拒绝覆盖已有文件。

```sh
run_relay() {
  ./wt-scrcpy -relay -origin https://phone.example.com \
    -listen 127.0.0.1:8787 -udp-listen 0.0.0.0:8443 \
    -cert /etc/wt-scrcpy/fullchain.pem -key /etc/wt-scrcpy/privkey.pem \
    -token-file /etc/wt-scrcpy/browser.key \
    -device-key-file /etc/wt-scrcpy/device.key "$@"
}
run_relay -check
```

`-origin` 与浏览器地址一致，小写、无路径、无末尾斜杠、省去默认 `:443`。`-udp-listen` 的端口会写进网页连接地址，公网必须使用这个 UDP 端口。`-check` 只检查本地证书、域名和密钥。要用安卓 APK，可再运行下列命令，生成只含设备端地址和设备密钥的私有文件。

```sh
run_relay -export-device "$HOME/Android.wt-device"
```

## 3. 启动中继并接入 Nginx

以下任选一种方式。短时间调试也可以直接在有权读配置的终端运行 `run_relay`，结束时按 Ctrl+C。

**systemd**。把 [服务文件](../deploy/wt-scrcpy.service) 中的域名改为自己的域名。服务通过 `LoadCredential` 读取配置，以动态用户运行。

```sh
install -m 755 wt-scrcpy /usr/local/bin/wt-scrcpy
install -m 644 deploy/wt-scrcpy.service /etc/systemd/system/wt-scrcpy.service
systemctl daemon-reload
systemctl enable --now wt-scrcpy
systemctl status wt-scrcpy --no-pager
```

**Docker Compose**。从解压后的 Linux 目录运行，宿主机运行 Nginx。[容器](../deploy/compose.yaml) 使用只读文件系统，用户和组均为 65532。挂载目录仅放上述四个文件，使用真实文件，避免符号链接指向容器外。用专用的 65532 组授予读取权限，例如目录 `root:65532`、`0750`，四个文件 `root:65532`、`0640`。启用用户命名空间时按实际映射调整。

```sh
export WT_HOST=phone.example.com
docker compose -p wt-scrcpy -f deploy/compose.yaml build
docker compose -p wt-scrcpy -f deploy/compose.yaml run --rm --no-deps relay -check
docker compose -p wt-scrcpy -f deploy/compose.yaml up -d
```

**Nginx**。将 [HTTPS 配置](../deploy/nginx-https.conf) 引入 `http {}`，替换 `server_name` 和 `proxy_ssl_name` 两处域名，检查证书和系统 CA 路径。保留原始 Host、上游 SNI 和证书校验。不要缓存 `/config`。运行 `nginx -t` 通过后重载 Nginx。此时 UDP 8443 应直接到 wt-scrcpy，无需 Nginx 处理 WebTransport。

```sh
curl --fail --silent --show-error https://phone.example.com/config
```

应看到 `"relay":true` 和 `"endpoint":"https://phone.example.com:8443/control"`。这个接口不含密钥，只能证明网页路径可用。

用准备远控的网络打开网页，点**使用指南 → 检查连接**。页面会显示读取配置和向指定 UDP 端口建立 WebTransport 连接各花了多久。无需密钥，手机离线也能测。读取配置失败时先检查 HTTP 反代，握手失败时检查 UDP、证书和网页来源。最后还要按下文从外网连接，确认有画面且能操作。

## 4. 选择家里的设备端

### 长时间无人值守，推荐 USB 电脑

安装 [Android 平台工具](https://developer.android.com/tools/releases/platform-tools)，手机开启 USB 调试并授权这台电脑。解压与电脑匹配的 ZIP，妥善复制设备密钥到私有目录。在解压目录运行以下命令。Windows 使用 `.\wt-scrcpy.exe`，有多台设备时两条命令都加 `-serial 序列号`。

```sh
adb devices
./wt-scrcpy -connect https://phone.example.com:8443 -device-key-file device.key -check
./wt-scrcpy -connect https://phone.example.com:8443 -device-key-file device.key
```

电脑负责 USB 通信和向外连接，保持唤醒。`-check` 离线检查参数、ADB 和 scrcpy 校验值。实际运行才验证公网链路。可用 Ctrl+C 停止。网络中断后会限速重试，凭据被拒或证书无效时先修正配置。

### 不留电脑，直接用 Android 11 及以上手机

<img src="android.zh-CN.png" width="285" alt="wt-scrcpy 安卓设备端的授权、配置导入和连接界面">

1. 在自己的手机上安装核验过的 wt-scrcpy APK 和 [Shizuku](https://shizuku.rikka.app/zh-hans/guide/setup/)。支持 arm64-v8a 和 x86_64。按指南通过无线调试配对并启动 Shizuku，使用 ADB shell 权限。wt-scrcpy 不接受 root 方式启动的 Shizuku。
2. 打开 wt-scrcpy 并授权。点击 **导入配置**，选择前面生成的 `Android.wt-device`，核对域名和端口，删除传输副本。也可以填写 `phone.example.com:8443` 和设备密钥。使用公共证书时无需导入 CA。
3. 允许通知，点击 **开始连接**，等到设备在线，再回到桌面。每次有浏览器通过验证后才开始采集。可在通知或应用内 **停止远控**。从最近任务移除 wt-scrcpy 也会结束共享。
4. 应用不会把密钥写入设置。重启后需重新启动 Shizuku，重新提供配置并开启连接。系统省电策略也可能中断后台共享。离开前先测试熄屏、锁屏和网络切换。需要长时间无人值守时优先用 USB 电脑。

## 5. 从 iPhone 连接

在 Safari 打开 `https://phone.example.com`，建议先添加到主屏幕再启动。输入 **浏览器密钥**，选“流畅 + 自动”，按需开启同步声音和连接后全屏。Android 11 先解锁。点侧边把手，再点状态栏查看两段往返时间、编码器、收解绘帧率和音频队列。详见[手势与全屏操作](../README.zh-CN.md)。

两个网络都要测试。浏览器断开会结束这次采集，设备端仍可等待下一次连接。要撤销分享，从安卓或电脑停止设备端。要撤销密钥，替换对应文件并重启中继，再私下分发新密钥。续期后更新完整证书链和私钥，重启中继并重载 Nginx。

## 独占 443 或排查问题

- **同端口**。使用专用地址，把 [四层配置](../deploy/nginx-stream.conf) 引入顶层 `stream {}`，让 TCP 和 UDP 443 都转给 `127.0.0.1:8787`。中继保留 `-listen 127.0.0.1:8787`，去掉 `-udp-listen`。若选择中继直接监听，改为 `-listen 0.0.0.0:443` 并只授予绑定低端口的权限。两种方式都需要重新导出设备配置。避免和同一地址已有的 HTTPS 或 HTTP/3 监听冲突。
- **网页能打开但连不上**。检查 `/config`、域名、证书链、系统时间，以及客户端到公网 UDP 端口的连通性。分端口时设备地址必须带 `:8443`，浏览器打开的页面不带。不能用普通 TCP 探测代替实际连接。
- **离线或占用**。确认只有一个同名设备端在连接，旧会话已断开，电脑没休眠，手机调试授权或前台通知仍有效。异常掉线后等现有会话超时再试。
- **私有 CA**。浏览器必须自行信任该 CA。电脑可用 `-ca-file ca.pem`，安卓可选择私有 CA，仅用于本次中继连接。Nginx 的上游校验也要信任该 CA。不要关掉证书验证。
- **操作迟缓**。优先选择到两端往返时间都低、丢包少的服务器。先检查家宽上行以及中继带宽，再试流畅、60 FPS。控制 RTT 不包含显示器、编码和解码耗时。
- **带宽与流量**。中继收一路视频再发一路。视频平均每 1 Mbps 连续一小时约产生 0.45 GB 云端出站流量。持续 6 Mbps 约 2.7 GB，18 Mbps 约 8.1 GB，另计音频、重传和协议开销。静止画面通常会降低平均码率。
