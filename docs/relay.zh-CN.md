# 家里没有公网 IP，怎样远控手机

[返回使用说明](../README.zh-CN.md) · [English](relay.md) · [安全说明](../SECURITY.md#中文安全提示)

家里只需能发出 UDP。安卓 App 或 USB 电脑主动连接你的中继，家宽在 CGNAT 后也不用映射端口。每个中继同时接一台安卓和一个控制端。服务器转发压缩数据，无需显卡或 ADB。

**已有 Nginx、Caddy 或其他 HTTPS 入口，可以照常使用。** 网站证书和私钥留在你自己的反代。wt-scrcpy 只接收内网网页请求和独立的 WebTransport 连接。

```text
iPhone 浏览器 ─── HTTPS ──→ 你的反代 ── HTTP ──→ 127.0.0.1:8787
       └──── WebTransport / UDP 8443 ────→ wt-scrcpy 中继
家里的手机或电脑 ── WebTransport / UDP 8443 ────────┘
```

两个 WebTransport 连接分别加密，**中继能读取画面、声音和操作**。只用你信任的中继和网站。网页的登录保护不能替代远控密钥。调试、配对和 ADB 端口都留在家中。

## 1. 接入自己的 HTTPS 网站

以下以 `phone.example.com` 为例。换成你自己的**专用站点**，也可用 `192.0.2.10:9443`、`[2001:db8::10]` 等格式。示例 IP 仅用于说明。浏览器必须信任网站证书，直接访问 IP 时证书须覆盖该 IP。使用私有 CA 时，按自己的信任策略配置浏览器。网站和 UDP 入口可以使用不同的地址。

### 安装中继

首次使用 Linux 和 [systemd 247+](https://www.freedesktop.org/software/systemd/man/latest/systemd.exec.html#LoadCredential=) 时，下载匹配服务器架构的 [Linux ZIP](../README.zh-CN.md#下载)，核对校验值，完整解压，在解压目录执行一条命令。

```sh
sudo sh deploy/install-relay.sh phone.example.com
```

脚本安装 `wt-scrcpy.service`，生成私有配置并设置开机启动。它不会改动网站、证书或防火墙，遇到已有安装会停止。[升级已有中继](#升级更换密钥和停用) · [手动运行或使用 Docker](#其他部署方式)

| 用户访问的地址 | 应转到哪里 |
| --- | --- |
| `https://phone.example.com` | 网站反代整站到 `http://127.0.0.1:8787`，保留原 Host 和端口 |
| `phone.example.com` 的 UDP 8443 | 直接到中继的 UDP 8443，或做四层 UDP 转发 |
| TCP 8787 | 仅限反代访问，禁止公网直连 |

### 接入反代，选一种即可

**Caddy**　将[这个站点](../deploy/Caddyfile)合入你自己的 Caddyfile。已有站点只需加入 `reverse_proxy`，证书策略由 Caddy 配置决定。

```caddyfile
phone.example.com {
    reverse_proxy 127.0.0.1:8787
}
```

**Nginx**　在对应的 HTTPS `server` 内加入[这段配置](../deploy/nginx-https.conf)。`$http_host` 能保留非默认网页端口。

```nginx
location / {
    proxy_pass http://127.0.0.1:8787;
    proxy_set_header Host $http_host;
    proxy_cache off;
}
```

**其他反代**　保持根路径和原 Host，将 `/`、`/config`、`/ui/`、图标和清单转到同一个实例。不要给 `/config` 缓存、改写或添加重定向。反代跨主机时，用隔离的安全网络连接 HTTP 后端，仅允许反代访问。按原有方式检查和重载站点。网站续证不需要重启 wt-scrcpy。

### 配好 UDP

两端都要能连接公网 UDP 地址。检查云安全组、主机防火墙、DNS 和实际可达的 IPv4/IPv6 路由。**普通 HTTP 反代、CDN 或 TCP 隧道只解决网页访问。** 默认让 UDP 8443 直达中继，网站可以继续在 UDP 443 上用 HTTP/3。

需要单独的媒体域名、IP 或公网端口时，首次安装给脚本加第二个参数。以下各行是独立示例，选符合部署的一行即可。

| 安装参数示例 | 需要提供的公网入口 |
| --- | --- |
| `phone.example.com :9443` | 网页走 443，UDP 9443 映射到中继 UDP 8443 |
| `phone.example.com media.example.com:8443` | 网页走原站点，媒体域名指向可直达的 UDP 入口 |
| `192.0.2.10:9443 :443` | 网页用该 IP 的 9443，UDP 443 映射到中继 UDP 8443，确保没有端口冲突 |
| `phone.example.com '[2001:db8::20]:8443'` | 网页使用域名，媒体走指定 IPv6 地址，两端都需 IPv6 |

第二个参数只改变对外公布的地址。地址带主机名但省略端口时使用 443。需要改变本机监听端口时见[手动运行](#手动运行)。如用 [Nginx stream 转发 UDP](../deploy/nginx-stream.conf)，建议独立运行该转发进程。与网页共用进程时，重载 Nginx 可能丢失现有 UDP 映射，导致正在操作的手机重连。

## 2. 先检查网络，再分发配置

从将要操作的 iPhone 打开 `https://phone.example.com`，点 **使用指南 → 检查连接**。不用先输入密钥，手机也可以离线。先看网页配置，再看界面上显示的 UDP 主机、端口和握手结果。

| 现象 | 先检查 |
| --- | --- |
| HTTPS 报警或无法打开 | 网站地址、证书是否匹配，浏览器是否信任完整证书链 |
| HTTP 421 | 反代是否保留初始 Host 及非默认端口，是否和安装地址一致 |
| 配置读取失败 | `curl --fail https://phone.example.com/config` 应返回当前 `endpoint`、`"relay":true` 和反代模式的 `pins` 数组。检查是否误转、缓存或重定向 |
| 网页正常，握手失败 | 核对自检里的实际 UDP 入口、端口转发、双栈路由和系统时间。TCP 可用不能证明 UDP 可达 |
| 握手成功，设备仍离线 | 看设备端提示和 `sudo journalctl -u wt-scrcpy.service -f`，检查家中网络能否连到相同的 UDP 入口 |

只把前两份文件经加密渠道分别交给对应设备。它们都是明文凭据。清除下载目录、共享目录和剪贴板中的多余副本。不要把文件放进网站目录、网址、日志或截图。

| 服务器上的文件 | 交给谁 | 用途 |
| --- | --- | --- |
| `/etc/wt-scrcpy/browser.wt-browser` | iPhone 等控制端 | 验证网站地址，授权查看、听声音和操作 |
| `/etc/wt-scrcpy/device.wt-device` | 家中 USB 电脑或安卓 App | 设备上线，内含网页地址、UDP 入口、设备密钥和中继身份 |
| `/etc/wt-scrcpy/transport.key` | **只留在中继** | 验证远控通道，与网站私钥独立 |

### 普通账号通过 SFTP 领取配置

用平时登录 SFTP 的普通账号通过 SSH 登录服务器，在解压的 Linux 目录里一次只运行下面**一条**命令。脚本会调用 `sudo` 读取指定文件。

| 接收端 | 命令 |
| --- | --- |
| 浏览器 | `sh deploy/transfer.sh browser` |
| USB 电脑或安卓 App | `sh deploy/transfer.sh device` |

保持终端打开，在 SFTP 客户端下载终端显示的文件。下载完成后回到终端，按回车删除临时副本，再为另一端重复操作。服务器意外断电时请检查主目录有无遗留的 `wt-transfer.*` 文件夹。无需开放 root 登录，也无需改动 `/etc/wt-scrcpy` 的服务文件权限。

## 3. 在家里选一个设备端

### 长时间无人值守，推荐 USB 电脑

手机开启 USB 调试，用数据线接到电脑并授权。下载[该电脑的 ZIP](../README.zh-CN.md#下载) 并解压，把 `device.wt-device` 放在可执行文件旁。运行启动器，核对显示的地址后选 **2**。直接回车只在本机使用。若缺少 ADB，按[启动器提示](../README.zh-CN.md#在电脑上试用直连)安装。电脑保持唤醒，看到“已上线”即可。

也可以从解压目录运行命令。Windows 用 `.\wt-scrcpy.exe`。有多台设备时给两行都加 `-serial 序列号`。

```sh
./wt-scrcpy -connect device.wt-device -check
./wt-scrcpy -connect device.wt-device
```

第一行离线检查文件、ADB 授权和 JAR 校验值。第二行连接，临时掉线会自动重试。证书或凭据错误时请先修正，再手动启动。Ctrl+C 停止共享。

### 不留电脑，直接用 Android 11 及以上手机

1. 在 64 位 ARM 或 x86 安卓设备安装 [APK](https://github.com/LiuTangLei/wt-scrcpy/releases/download/v0.6.10/wt-scrcpy-v0.6.10-android.apk)，核对[签名指纹](../SECURITY.md#android-release-identity)。按 [Shizuku 指南](https://shizuku.rikka.app/zh-hans/guide/setup/)通过无线调试配对、启动。这里使用普通 shell 权限，不接受 root 模式。
2. 打开 [wt-scrcpy](android.zh-CN.png) 并授权，点 **导入配置** 选择 `device.wt-device`，也可复制完整文件内容，点 **粘贴配置**。清除剪贴板里的副本，核对网页和设备端地址。反代部署必须使用完整配置，仅填地址和密钥不足以验证中继。
3. 允许通知，点 **开始连接**。个人手机可选择在本机加密保存。设备密钥和配对信息或私有 CA 用 Android Keystore 保护，地址仍可见。保存或下次解锁时需验证锁屏凭据或强生物识别。也可随时移除保存的副本。
4. 上线待命时，浏览器通过验证后才开始投屏。在 App 或通知中点 **停止远控** 可让手机离线。从最近任务移除也会停止。重启手机后需要再次启动 Shizuku 和共享。外出前先实测锁屏、切换网络、后台省电策略对连接的影响。

## 4. 从 iPhone 连接

设备上线后，安卓 App 和电脑启动器会显示浏览器应打开的网址。请与 `browser.wt-browser` 中的网址核对。以默认部署为例，Safari 打开 `https://phone.example.com`，设备配置里的 `:8443` 只用于 WebTransport。

需要独立全屏窗口时，先[添加到主屏幕](../README.zh-CN.md#让-iphone-全屏显示)，从新图标打开。点 **导入配置** 选 `browser.wt-browser`，或把文件全文粘贴到密钥框。若 iPhone 的“最近项目”为空，点“浏览”，打开保存配置的文件夹。电脑可拖入文件。也可只输入浏览器密钥。默认画质为「超清」，编码为「自动」。需要声音时再打开音频。

连上后点侧边手柄，再点帧率可看两段往返时间、编码器和声音。HTTPS 网页默认记住密钥，下次打开自动连接。共用设备请在连接前取消勾选。点**更多 → 忘记密钥**可删除本地副本。支持通行密钥时，可在**更多 → 快速连接**改成每次验证身份。浏览器和主屏幕 App 可能分别保存，清除数据后需要原件。详情见[安全说明](../SECURITY.md#中文安全提示)。

浏览器断开后，被控端可以继续待命。若看到“等待手机上线”，可在约 12 秒内启动设备端。持续离线时查看安卓 App 或电脑上的提示。修复网络后，安卓可点 **立即重试**。

| 设备端提示 | 接下来检查什么 |
| --- | --- |
| 无法解析中继域名 | 核对 `device.wt-device` 中的域名和家中网络的 DNS。 |
| 无法连接中继 | 检查家里能否发出 UDP、服务器能否收到。默认部署中网页走 443，设备端走 UDP 8443。 |
| 中继已有设备 | 先停止另一台设备端。旧连接异常中断后可能需要几秒才释放。 |
| 证书或密钥错误 | 核对设备配置是否完整、中继身份是否匹配及系统时间。修正后重新启动连接。 |

## 其他部署方式

### 手动运行

不使用安装脚本时，以下命令可在普通用户权限下运行。第一行只执行一次。`-check` 在本地校验配置和密钥，不会向外连接。运行时从配置目录读取部署方式和公网地址。

```sh
./wt-scrcpy -init-relay ./relay -origin phone.example.com -proxy
./wt-scrcpy -relay ./relay -check
./wt-scrcpy -relay ./relay
```

和安装脚本一样，反代转到 `127.0.0.1:8787`，UDP 默认监听 `:8443`。修改公网地址和本机监听可以分开进行。例如把 `media.example.com` 的公网 UDP 9443 转到本机 UDP 9001，网页由本机反代转到 TCP 9000。

```sh
./wt-scrcpy -init-relay ./custom -origin phone.example.com -proxy -media media.example.com:9443
./wt-scrcpy -relay ./custom -listen 127.0.0.1:9000 -udp-listen :9001
```

### 不使用反代，直接提供 HTTPS

已有浏览器和设备端信任的证书时，启动时显式传入证书链和私钥。以下示例让 TCP、UDP 同用 9443，证书必须覆盖该 IP。也可以换成域名。不要将网站证书放入反代模式的配置目录。

```sh
./wt-scrcpy -init-relay ./direct -origin 192.0.2.10:9443
./wt-scrcpy -relay ./direct -listen :9443 -cert fullchain.pem -key privkey.pem
```

直连时网页和媒体使用同一主机。不同端口可在初始化时加 `-media :端口`。如需自定义设备端信任链，电脑连接时加 `-ca-file ca.pem`，安卓使用私有 CA 入口。浏览器仍须独立信任网站。自行管理续证，换证后重启直连服务。

### Docker Compose

使用与 Docker 主机架构匹配的 Linux ZIP。在宿主机运行自己的 HTTPS 反代。容器只需读取三份中继文件。以下适用于常规 Linux Docker，先确认组 65532 只供此服务使用。使用无根 Docker 或用户映射时，根据实际映射调整文件权限。

```sh
sudo ./wt-scrcpy -init-relay /etc/wt-scrcpy -origin phone.example.com -proxy
sudo sh -ec '
  cd /etc/wt-scrcpy
  set -- browser.wt-browser device.wt-device transport.key
  chown root:65532 . "$@"
  chmod 640 "$@"
  chmod 750 .
'
sudo docker compose -f deploy/compose.yaml up -d --build
```

按第 1 步接入网站并开放 UDP。容器内 HTTP 监听所有接口，宿主机只发布在 `127.0.0.1:8787`。不要将不受信任的容器加入这个网络。

## 升级、更换密钥和停用

- **从 0.6.0 升级**　触控报文有变化。结束当前投屏后，一起升级中继与手机 APK 或 USB 版程序及其 JAR。保留现有配置和密钥，重新打开网页或主屏幕 App。
- **从 0.4 升到反代模式**　先备份旧配置和服务定义。在新私有目录中用 `-init-relay … -proxy` 配好公网地址，运行 `-relay … -check`。原来由中继占用 443 或自动签发证书时，安排维护窗口，把网站和续签交给自己的 HTTPS 服务。停止旧单元，保留原有证书和备份。安装新版程序、[服务定义](../deploy/wt-scrcpy.service)和整套三份文件。执行 `sudo systemctl daemon-reload` 以及 `sudo systemctl enable --now wt-scrcpy.service`。反代上游改为 HTTP。更新安卓 App 或电脑程序和配套 JAR，两端分别重新导入配置。已有安装请勿重复执行首装脚本。
- **继续自行提供证书直连**　使用上面的直连启动命令，显式指定 `-cert` 和 `-key`。地址和密钥未变的直连配置可继续使用。升级各端后重新打开网页或主屏幕 App。
- **从 0.3 升级**　用 `-init-relay` 同时生成设备和浏览器配置。使用反代时加上 `-proxy`，将 `transport.key` 留在服务器。一起更新中继、手机端或 USB 网关和配套采集端。电脑端使用 `-connect device.wt-device`。重新打开网页或主屏幕 App，导入浏览器配置。
- **网站换证**　只更新网站。反代模式下，浏览器使用当前网页下发的短期 WebTransport 证书指纹，设备端只在本连接信任配对的中继身份，无需在系统里安装它。短期证书自动轮换。中继身份有效期为 10 年，期满前请更新 `device.wt-device` 与 `transport.key`。
- **吊销凭据**　用原地址在新目录生成配置，保持文件权限。仅浏览器密钥泄露时换 `browser.wt-browser`。更换反代模式的设备配置时，`device.wt-device` 与 `transport.key` 成对替换。重启服务，清除对应端保存的副本后重新导入。服务器失陷时请在干净的环境重新生成整套文件。
- **停用**　执行 `sudo systemctl disable --now wt-scrcpy.service`，或 `sudo docker compose -f deploy/compose.yaml down`。移除本服务的反代规则，关闭专用端口，妥善处理凭据。保留其他网站使用的证书。
