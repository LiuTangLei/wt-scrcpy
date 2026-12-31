# 家里没有公网 IP，怎样用域名远控

[返回使用说明](../README.zh-CN.md) · [English](relay.md) · [安全说明](../SECURITY.md#中文安全提示)

准备一个域名和一台能收发 UDP 的公网服务器。手机或 USB 电脑主动连出，家里即使是 CGNAT 也不用映射端口。每个中继同时服务一台安卓和一个控制端，转发压缩数据，无需显卡。

**请只用自己信任的服务器。** 浏览器和安卓到中继各自加密。云端能读取画面、音频和操作，也能更改网页。调试、配对、ADB 端口都留在家中。

## 1. 选一种部署方式

| 服务器情况 | 允许进入云服务器的端口 | 浏览器打开 | 被控端连接 |
| --- | --- | --- | --- |
| [独占 443，自动申请证书](#独占-443自动申请证书) | TCP 443、UDP 443 | `https://phone.example.com` | 同一地址 |
| [已有 Nginx 和证书](#已有-nginx-和证书) | TCP 443、UDP 8443 | `https://phone.example.com` | `https://phone.example.com:8443` |

把例子中的 `phone.example.com` 全部换成你的专用小写域名。将 A 记录直接指向服务器，云安全组和系统防火墙都要允许对应端口。同时检查 IPv4 和 IPv6 防火墙规则，等网页和 WebTransport 都能通过 IPv6 访问再发布 AAAA 记录。仅转发 HTTP 的 CDN、登录页和 TCP 隧道无法代理或保护 WebTransport。两端都要能发出 UDP。

以下安装命令适用于首次安装、正在运行 [systemd 247 或更新版本](https://www.freedesktop.org/software/systemd/man/latest/systemd.exec.html#LoadCredential=) 的 Linux。在服务器下载匹配架构的 [Linux ZIP](../README.zh-CN.md#下载)，核对校验值，完整解压，在目录内执行。云端无需安装 ADB。脚本会启用开机启动，遇到同名配置或程序就停止。已有安装请看[升级](#升级更换密钥和停用)。

### 独占 443，自动申请证书

给新服务器用。确保公网 TCP 和 UDP 443 都空闲。执行 `-letsencrypt` 表示接受 [Let's Encrypt 订户协议](https://letsencrypt.org/repository/)。域名会出现在公开证书日志中。

```sh
sudo sh deploy/install-relay.sh -letsencrypt phone.example.com
```

服务名为 `wt-scrcpy-auto.service`。首次启动通过 [TLS-ALPN-01](https://letsencrypt.org/docs/challenge-types/#tls-alpn-01) 在 TCP 443 验证域名。保持服务运行用于自动续签。用 `sudo journalctl -u wt-scrcpy-auto -f` 查看签发状态，保护好 `/var/lib/wt-scrcpy/acme` 中的账户和证书。

### 已有 Nginx 和证书

使用 [Nginx 1.25.1+ 和 HTTP/2 模块](https://nginx.org/en/docs/http/ngx_http_v2_module.html)。Nginx 只提供网页，浏览器和设备的媒体与控制都直接走 UDP 8443。

```text
Safari ─ TCP 443 ─► Nginx ─ HTTPS ─► 127.0.0.1:8787
   └─── UDP 8443 ──────────► 中继 ◄── UDP 8443 ─ 安卓或 USB 电脑
```

提供管理员控制的证书链和私钥的绝对路径。安装脚本会创建指向这两份文件的链接，并启动 `wt-scrcpy.service`。

```sh
sudo sh deploy/install-relay.sh -nginx phone.example.com \
  /etc/letsencrypt/live/phone.example.com/fullchain.pem \
  /etc/letsencrypt/live/phone.example.com/privkey.pem
```

脚本不会修改现有站点。检查 `/etc/wt-scrcpy/nginx.conf` 的域名、证书路径和系统 CA 包路径，在 Nginx 的 `http { ... }` 内引入一次，再检查配置并重载。

```nginx
include /etc/wt-scrcpy/nginx.conf;
```

```sh
sudo nginx -t && sudo systemctl reload nginx
```

让 TCP 8787 仅限本机。证书续签后执行 `sudo systemctl restart wt-scrcpy.service`，再测试并重载 Nginx。服务启动时会重新读取凭据，重启会断开当前会话。

## 2. 先检查网络，再分发配置

用将要远控的 iPhone 打开 `https://phone.example.com`，点 **使用指南 → 检查连接**。这个检查不需要密钥或手机在线，分别验证网页配置和通往 UDP 端口的 WebTransport 握手。也可单独检查网页路径。

```sh
curl --fail https://phone.example.com/config
```

预期有 `"relay":true`。Nginx 方案的 `endpoint` 应为 `https://phone.example.com:8443/control`，独占 443 时没有 `:8443`。网页成功、握手失败时检查 UDP、防火墙、证书链、域名解析和时间。TCP 测试无法证明 UDP 可达。

两份文件都是**明文凭据**。用加密文件传输分别交给对应的设备。保留安全的原件，删除下载目录、共享目录及聊天中的多余副本。不要把文件或内容放进网页目录、网址、日志或截图。

| 服务器上的文件 | 交给谁 | 作用 |
| --- | --- | --- |
| `/etc/wt-scrcpy/device.wt-device` | 家中电脑或安卓 App | 让被控设备上线，里面含实际 UDP 端口 |
| `/etc/wt-scrcpy/browser.wt-browser` | iPhone 等控制端 | 验证后查看屏幕、听声音并操作 |

### 普通账号通过 SFTP 领取配置

用平时登录 SFTP 的普通账号通过 SSH 登录服务器，在解压的 Linux 目录里一次只运行下面**一条**命令。脚本会调用 `sudo` 读取指定文件。

| 接收端 | 命令 |
| --- | --- |
| 浏览器 | `sh deploy/transfer.sh browser` |
| USB 电脑或安卓 App | `sh deploy/transfer.sh device` |

保持终端打开，在 SFTP 客户端下载终端显示的文件。下载完成后回到终端，按回车删除临时副本，再为另一端重复操作。服务器意外断电时请检查主目录有无遗留的 `wt-transfer.*` 文件夹。无需开放 root 登录，也无需改动 `/etc/wt-scrcpy` 的服务文件权限。

## 3. 在家里选一个设备端

### 长时间无人值守，推荐 USB 电脑

手机开启 USB 调试，用数据线接到电脑并授权。下载[该电脑的 ZIP](../README.zh-CN.md#下载) 并解压，把 `device.wt-device` 放在可执行文件旁。运行启动器，确认显示的域名后选 **2**。直接回车只在本机使用。若缺少 ADB，按[启动器提示](../README.zh-CN.md#在电脑上试用直连)安装。电脑保持唤醒，看到“已上线”即可。

也可以从解压目录运行命令。Windows 用 `.\wt-scrcpy.exe`。有多台设备时给两行都加 `-serial 序列号`。

```sh
./wt-scrcpy -connect device.wt-device -check
./wt-scrcpy -connect device.wt-device
```

第一行离线检查文件、ADB 授权和 JAR 校验值。第二行连接，临时掉线会自动重试。证书或凭据错误时请先修正，再手动启动。Ctrl+C 停止共享。

### 不留电脑，直接用 Android 11 及以上手机

1. 在 64 位 ARM 或 x86 安卓设备安装 [APK](https://github.com/LiuTangLei/wt-scrcpy/releases/download/v0.4.0/wt-scrcpy-v0.4.0-android.apk)，核对[签名指纹](../SECURITY.md#android-release-identity)。按 [Shizuku 指南](https://shizuku.rikka.app/zh-hans/guide/setup/)通过无线调试配对、启动。这里使用普通 shell 权限，不接受 root 模式。
2. 打开 [wt-scrcpy](android.zh-CN.png) 并授权，点 **导入配置** 选择 `device.wt-device`，也可复制其中的两行，点 **粘贴配置**。清除剪贴板里的副本，核对域名和端口。也可填入设备端地址和设备密钥。公网可信证书无需添加私有 CA。
3. 允许通知，点 **开始连接**。个人手机可选择在本机加密保存。设备密钥和可选私有 CA 用 Android Keystore 保护，地址仍可见。保存或下次解锁时需验证锁屏凭据或强生物识别。也可随时移除保存的副本。
4. 上线待命时，浏览器通过验证后才开始投屏。在 App 或通知中点 **停止远控** 可让手机离线。从最近任务移除也会停止。重启手机后需要再次启动 Shizuku 和共享。外出前先实测锁屏、切换网络、后台省电策略对连接的影响。

## 4. 从 iPhone 连接

设备上线后，安卓 App 和电脑启动器会显示浏览器应打开的网址。请与 `browser.wt-browser` 中的网址核对。以 Nginx 方案为例，Safari 打开 `https://phone.example.com`，设备配置里的 `:8443` 只用于 WebTransport。

需要独立全屏窗口时，先[添加到主屏幕](../README.zh-CN.md#让-iphone-全屏显示)，从新图标打开。点 **导入配置** 选 `browser.wt-browser`，或把文件全文粘贴到密钥框。若 iPhone 的“最近项目”为空，点“浏览”，打开保存配置的文件夹。电脑可拖入文件。也可只输入浏览器密钥。建议先选“流畅”和“自动”，有需要再打开音频。

连上后点侧边手柄，再点帧率可看两段往返时间、编码器和声音。个人设备如有 **更多 → 快速连接**，可通过通行密钥加密保存本地副本。浏览器和主屏幕 App 可能分别保存，清除数据后需要原件。详情见[安全说明](../SECURITY.md#中文安全提示)。

浏览器断开后，被控端可以继续待命。若看到“等待手机上线”，可在约 12 秒内启动设备端。持续离线时查看安卓 App 或电脑上的提示。修复网络后，安卓可点 **立即重试**。

| 设备端提示 | 接下来检查什么 |
| --- | --- |
| 无法解析中继域名 | 核对 `device.wt-device` 中的域名和家中网络的 DNS。 |
| 无法连接中继 | 检查家里能否发出 UDP、服务器能否收到。Nginx 示例中网页走 443，设备端走 UDP 8443。 |
| 中继已有设备 | 先停止另一台设备端。旧连接异常中断后可能需要几秒才释放。 |
| 证书或密钥错误 | 核对域名、证书链及设备配置文件。修正后重新启动连接。 |

## 不使用安装脚本

### 手动运行

已有受信任证书时，在空目录的上级创建新配置。下面用同一公网地址的 TCP 和 UDP 443。首行完成后将证书链和私钥复制到 `relay/fullchain.pem`、`relay/privkey.pem` 或给后两行都加 `-cert 路径 -key 路径`。使用有权绑定端口的受限账户。

```sh
./wt-scrcpy -init-relay ./relay -origin https://phone.example.com
./wt-scrcpy -relay ./relay -listen 0.0.0.0:443 -check
./wt-scrcpy -relay ./relay -listen 0.0.0.0:443
```

无自备证书且同意上述订户协议时，把后两行的 `-listen 0.0.0.0:443` 换成 `-letsencrypt`。保留可写的 `relay/acme`。`-check` 仅检查本地设置，不申请证书，不检查公网。自定义 HTTPS 端口时，给 `-origin` 加上端口并相应修改监听参数。

### Docker Compose 和 Nginx

这是独立的选择。使用与服务器匹配的 Linux ZIP，Nginx 仍在宿主机上。先生成分端口配置，并把证书链和私钥放入新目录，文件名同上。容器只挂载这个目录，请用真实文件，避免指向目录外的链接。

```sh
sudo ./wt-scrcpy -init-relay /etc/wt-scrcpy -origin https://phone.example.com -udp-port 8443
```

以下权限适用于常规 Linux Docker，先确认宿主机组 65532 只供这个服务使用。容器以 65532 运行。改用无根容器或用户映射时需对应调整。

```sh
sudo sh -ec '
  cd /etc/wt-scrcpy
  set -- browser.wt-browser device.wt-device fullchain.pem privkey.pem
  chown root:65532 . "$@"
  chmod 640 "$@"
  chmod 750 .
'
sudo docker compose -f deploy/compose.yaml up -d --build
```

按上面的 Nginx 步骤引入配置并检查两条路径。更新证书文件后运行 `sudo docker compose -f deploy/compose.yaml restart relay`，再检查并重载 Nginx。

## 升级、更换密钥和停用

- **从 0.3 升级**。先备份已有配置，在新目录用 `-init-relay` 生成两份新文件。保留原域名和端口方案，同时替换中继程序、服务定义、设备端、配套 JAR 和两端配置。可参照 [systemd 单元](../deploy/wt-scrcpy.service) 和 [Nginx 示例](../deploy/nginx-https.conf) 手动更新。更换单元后执行 `sudo systemctl daemon-reload` 并重启对应服务。设备端启动参数改成 `-connect device.wt-device`，浏览器重新打开页面或主屏幕 App。
- **吊销密钥**。在新的私有目录按同样的域名和端口重新生成配置。替换服务目录内需吊销的那一份文件，保持文件权限，重启中继，把新文件交给对应一端。若服务器失陷，在干净的环境中更换全部凭据。移除浏览器或安卓保存的本机副本后重新导入。
- **停用**。用 `sudo systemctl disable --now wt-scrcpy-auto.service` 或 `sudo systemctl disable --now wt-scrcpy.service`，容器部署用 `sudo docker compose -f deploy/compose.yaml down`。移除本服务的 Nginx 引用，验证并重载，关闭只为它开放的端口。保管或销毁专用密钥，不要删除其他站点共用的证书。
