# wt-scrcpy

[English](README.md) · **简体中文** · [技术设计](docs/design.md) · [安全说明](SECURITY.md) · [版本记录](CHANGELOG.md)

用 iPhone 上的 Safari 或电脑上的浏览器操控 Android 手机。wt-scrcpy 用基于 [scrcpy 5.2](https://github.com/Genymobile/scrcpy/releases/tag/v5.2) 的[定制采集端](capture/scrcpy-5.2.patch)采集画面和可选的系统声音，经 WebTransport 传输。**家里没有公网 IP 也能用。** 可以让安卓手机自己连接中继，也可以把手机用 USB 接在一台常开的电脑上。

[**按系统下载**](#下载) · [v0.6.8](https://github.com/LiuTangLei/wt-scrcpy/releases/tag/v0.6.8) · [安卓 APK](https://github.com/LiuTangLei/wt-scrcpy/releases/download/v0.6.8/wt-scrcpy-v0.6.8-android.apk) · [签名证书指纹](SECURITY.md#android-release-identity) · [文件校验值](https://github.com/LiuTangLei/wt-scrcpy/releases/download/v0.6.8/SHA256SUMS)

每台中继同时服务一部手机、一位操作者。自动选择时优先硬件编解码，支持 H.265、AV1、H.264，最高可请求 120 FPS，支持 AAC、多点触控和手机沉浸模式。

<p align="center">
  <img src="docs/connect.zh-CN.png" width="31%" alt="记住密钥并自动连接、选择画质、编码、帧率、声音和连接后全屏">
  <img src="docs/controls.zh-CN.png" width="31%" alt="全屏中的侧边手柄、实时状态和导航控制栏">
  <img src="docs/sheet.zh-CN.png" width="31%" alt="设备控制、贴边显示、安全区域、画面侧转和忘记密钥">
</p>

预览使用合成视频流，图中读数仅反映演示场景。[单手操作](docs/reach.zh-CN.png) · [局部放大](docs/zoom.zh-CN.png) · [桌面界面](docs/desktop.zh-CN.png) · [iPhone 全屏与手势](#让-iphone-全屏显示)

## 选一条连接方式

- **就在电脑上用**。接上 USB 线，[启动并核对六位数字](#在电脑上试用直连)。
- **远控家里的手机，有常开的电脑**。手机用 USB 接电脑，从家里主动连接[自己的云中继](docs/relay.zh-CN.md)，适合长期无人值守。
- **不留电脑**。Android 11 及以上可以[用 APK 和 Shizuku](docs/relay.zh-CN.md#不留电脑直接用-android-11-及以上手机)直接连接中继。重启手机后需要在手机上重新开启共享。
- **同一私网或 VPN 内**。通过 HTTPS [直连电脑](#在私网直连电脑)。

iPhone 只需浏览器。**已有 HTTPS 网站就能复用。** [部署自己的中继](docs/relay.zh-CN.md)时，域名、IPv4 或 IPv6 都可以。Nginx、Caddy 等反代管理网站和证书，远控另走 UDP 8443。家里只需能向外建立 UDP 连接。两段加密连接都终止于中继，管理员能读取画面、声音和操作，请只用可信的中继和网站。

## 下载

| 系统 | 下载 | 如何启动 |
| --- | --- | --- |
| Windows | [Intel / AMD x64](https://github.com/LiuTangLei/wt-scrcpy/releases/download/v0.6.8/wt-scrcpy-v0.6.8-windows-amd64.zip) · [ARM64](https://github.com/LiuTangLei/wt-scrcpy/releases/download/v0.6.8/wt-scrcpy-v0.6.8-windows-arm64.zip) | `Start.cmd` |
| macOS | [Apple silicon](https://github.com/LiuTangLei/wt-scrcpy/releases/download/v0.6.8/wt-scrcpy-v0.6.8-darwin-arm64.zip) · [Intel](https://github.com/LiuTangLei/wt-scrcpy/releases/download/v0.6.8/wt-scrcpy-v0.6.8-darwin-amd64.zip) | `Start.command` |
| Linux | [Intel / AMD x64](https://github.com/LiuTangLei/wt-scrcpy/releases/download/v0.6.8/wt-scrcpy-v0.6.8-linux-amd64.zip) · [ARM64](https://github.com/LiuTangLei/wt-scrcpy/releases/download/v0.6.8/wt-scrcpy-v0.6.8-linux-arm64.zip) | `./start.sh` |
| Android 11+ | [APK · arm64-v8a / x86_64](https://github.com/LiuTangLei/wt-scrcpy/releases/download/v0.6.8/wt-scrcpy-v0.6.8-android.apk) | 被控手机安装 |

ZIP 按运行 wt-scrcpy 的电脑或服务器选。对照 [SHA256SUMS](https://github.com/LiuTangLei/wt-scrcpy/releases/download/v0.6.8/SHA256SUMS) 核验文件。Windows 版未做代码签名，macOS 版未办理公证，也可以[从源码构建](#从源码构建)。APK 授权前请核对[签名证书指纹](SECURITY.md#android-release-identity)。USB 接入时无需安装 APK，想测触控、声音或流畅度时再装。

**升级到 v0.6.8**　这版减少了旋转屏幕或切换分辨率后连续跳帧的情况。更新 USB 设备端程序或独立运行的 APK，重新连接即可。采集 JAR 与 v0.6.7 相同。中继协议、已保存的密钥和显示设置不变。

## 在电脑上试用直连

1. 完整解压 ZIP，保留可执行文件旁的 `wt-server-v5.2.jar`。在自己的手机上开启 [USB 调试](https://developer.android.com/tools/adb#Enabling)，用数据线接入电脑。
2. 双击上表中的 Windows 或 macOS 启动器，Linux 在终端执行 `./start.sh`。若提示缺少 ADB，阅读 [Android SDK 许可协议](https://developer.android.com/studio/terms)。同意后输入 `INSTALL` 并回车即可安装，支持 Windows、macOS 和 Linux x64。Linux ARM64 请用系统包管理器安装 `adb`。
3. 解锁手机，核对并允许电脑调试。连接多台时按提示选设备序号。如果目录中已有 `device.wt-device`，直接回车仅在本机使用。明确选择 **2** 才会向显示的中继共享。
4. 在本机自动打开的网页点**连接设备**。核对网页与启动窗口的六位数字，确认一致才在启动窗口按回车。输入 `N` 再回车可拒绝。点**断开**结束控制，按 Ctrl+C 停止服务。

**安装 ADB**　启动器优先使用已有 ADB。`INSTALL` 从 Google 下载[平台工具](https://developer.android.com/tools/releases/platform-tools) 37.0.3，校验 ZIP 后安装到窗口显示的个人缓存目录。系统 PATH 和现有 SDK 保持不变。想手动下载，可输入 `D` 并回车，解压后把 `platform-tools` 文件夹放在程序旁，再按回车检查。`-check` 只做离线检查。

启动器运行 `./wt-scrcpy -open`，只在 `127.0.0.1` 监听。8787 被占用时会自动寻找可用端口。网页没有弹出时，在本机浏览器打开启动窗口显示的完整地址。这个本机 HTTP 页面会固定 WebTransport 临时证书。

如需手动启动，运行 `./wt-scrcpy -check` 检查后执行 `./wt-scrcpy`。Windows 使用 `.\wt-scrcpy.exe`，多台设备时两条命令都加 `-serial 序列号`。手动模式下在本机访问 [http://127.0.0.1:8787](http://127.0.0.1:8787)，粘贴终端打印的临时密钥，重启程序会更换密钥。

## 从 iPhone 或其他设备访问

建议使用 [Safari 26.4 或更新版本](https://webkit.org/blog/17862/webkit-features-for-safari-26-4/)，或 [Chrome 159 或更新版本](https://chromestatus.com/release-notes/159)。浏览器需要支持 HTTP/3 上的 [WebTransport](https://www.w3.org/TR/webtransport/)、[数据报写入接口](https://developer.mozilla.org/en-US/docs/Web/API/WebTransportDatagramDuplexStream/createWritable)，以及在独立线程运行的 WebCodecs 和 OffscreenCanvas。声音还需要 AAC 解码和 AudioWorklet。可用编解码格式取决于操作系统和硬件。

已部署[云端中继](docs/relay.zh-CN.md)时，先核对网站地址，再点**导入配置**选 `browser.wt-browser`，也可以拖入文件或将全文粘贴到密钥框。`device.wt-device` 只交给被控端。验证通过后，网页可等手机上线约 12 秒。

**[从 0.4 升级中继](docs/relay.zh-CN.md#升级更换密钥和停用)**　先备份配置。切到反代模式时，把网站证书交给自己的 HTTPS 服务管理，设备端和浏览器分别导入新配置。自备证书直连时显式指定 `-cert` 和 `-key`。

### 在私网直连电脑

USB 电脑也能直接给 iPhone 提供服务，无需额外中继。选择一个浏览器信任的 HTTPS 站点，可用域名或有匹配证书的 IP。先在解压目录生成一次浏览器密钥，妥善保管 `access.key`。已有文件不会被覆盖。

```sh
./wt-scrcpy -generate-token access.key
```

**已有反代**　把 `phone.example.com` 换成网站地址，在 USB 电脑上运行。

```sh
./wt-scrcpy -origin phone.example.com -proxy -token-file access.key
```

按[反代示例](docs/relay.zh-CN.md#接入反代选一种即可)把整站转到本机 `http://127.0.0.1:8787`，保留原 Host。让 UDP 8443 能直达 USB 电脑。公网 UDP 地址不同可加 `-media media.example.com:9443`，本机仍监听 UDP 8443。反代模式无需向程序提供网站证书。

**自己提供证书直连**　也可用下面这条命令代替上面的启动命令。示例监听所有网卡的 TCP 和 UDP 9443，证书必须匹配访问地址。

```sh
./wt-scrcpy -listen :9443 -origin 192.0.2.10:9443 \
  -cert /path/to/fullchain.pem -key /path/to/private.key \
  -token-file access.key
```

Safari 打开启动窗口显示的 HTTPS 网页地址，粘贴 `access.key` 里的密钥。请检查 IPv4 和 IPv6 防火墙规则，限制能访问的客户端。不要开放 ADB 或反代的 HTTP 后端。[安全说明](SECURITY.md#中文安全提示)

### 让 iPhone 全屏显示

小屏触控设备默认选「超清、自动帧率、连接后全屏」。在 Safari 菜单中点「共享」，选择「添加到主屏幕」。如果没看到，先点「查看更多」。开启「作为网页 App 打开」，点「添加」。从主屏幕图标启动，连接后就能用独立窗口操作。这样可以去掉 Safari 地址栏，iOS 仍可能保留系统状态栏和底部手势条。[Apple 图文说明](https://support.apple.com/zh-cn/guide/iphone/iphea86e5236/ios)

HTTPS 网页默认勾选**记住密钥并自动连接**。请在常用的浏览器或主屏幕 App 里连一次。看到手机画面后，密钥会加密保存在本机。下次从同一入口打开即可自动连接。Safari 与主屏幕 App 可能需要各连一次。请保留原始配置。

共用设备请在连接前取消勾选。从**更多 → 忘记密钥**可删除本地副本，当前连接会保留。仅点「断开连接」会停在连接页，下次打开仍会自动连接。需要每次验证身份时，在支持的 HTTPS 域名上选择**更多 → 快速连接**并创建通行密钥。[密钥与安全](SECURITY.md#中文安全提示)

轻点侧边手柄打开控制栏。手柄上的滑动只在松手时执行一次，画面内的手势直接交给 Android。

| 从手柄开始 | 松手后的效果 |
| --- | --- |
| 向屏幕内侧滑 | 返回 |
| 斜向内上方滑 | 主屏幕 |
| 斜向内下方滑 | 最近任务 |
| 滑回手柄 | 取消本次选择 |
| 垂直拖动 | 移动手柄。可在「更多」中换到另一侧。 |

全屏时，画面顶部对齐、左右居中，按安卓原始比例放大，直到宽度或高度占满可用区域。默认「贴边显示」按网页当前能显示的范围缩放。切回前台时会重新测量高度，画面和工具栏会一起调整。从主屏幕启动时，应用会尝试把画面延伸到 iPhone 顶栏背后。若时间、灵动岛或底部手势条挡住了安卓内容，打开「更多 → 全屏范围 → 安全区域」。

iOS 决定能否在系统图标后面显示网页。更新后请先完全退出主屏幕 App，再从图标启动。若旧图标仍然保留顶栏空白，可从 Safari 重新添加，确认新图标能连接后再移除旧图标。[网页无法强制隐藏状态栏](https://bugs.webkit.org/show_bug.cgi?id=317153#c2)。游戏时需要锁定当前 App，可开启[引导式访问](https://support.apple.com/zh-cn/111795)。

iPhone 锁定竖屏而 Android 播放横屏视频时，可开启「横竖不同时侧转画面」。它只改变浏览器中的显示和触点映射，关闭后立即恢复。横屏看竖屏手机时，如果左右留白够宽，按键和状态会分列两侧，避免挡住画面。

## 操作

| 需要做什么 | 操作方式 |
| --- | --- |
| 点按、长按、拖动、双指缩放 | 直接触摸画面。拖动时立即发送位置。丢包时可补回最近 48 毫秒内最多 6 个触点。9 毫秒内没有新位置且发送通道空闲时，补发一次当前坐标。停住 32 毫秒仍按住时，浏览器通过可靠输入流再发一次最后坐标，避免丢包后指尖停错位置。编码分辨率变化时，只要画面比例和方向保持一致，就能继续拖动。鼠标支持点击、拖动和滚轮。 |
| 返回、主屏幕、最近任务 | 点控制栏，或使用 Esc、Home、End。鼠标右键也可返回。部分按键可能由浏览器接管。 |
| 局部放大 | 点「更多 → 局部放大」，横屏也可长按手柄。拖动小地图里的取景框平移，点倍数可切换 2×、3×、1.5×。双指捏合画面仍交给 Android。轻点手柄可重新显示小地图。 |
| 从电脑粘贴 | 焦点在画面上时按 ⌘/Ctrl + V，核对草稿后点「发送」。 |
| 输入文字 | 选中 Android 输入框，点「键盘」，输入或粘贴文字，点「发送」或按 ⌘/Ctrl + Enter。发送会覆盖 Android 剪贴板并粘贴。关闭输入栏或重新连接会清空草稿。 |
| 输入时看清小字 | 先点手机画面里的输入位置，再打开「键盘」。当画面被键盘压窄时，点放大镜把该区域放大到窗口宽度，沿右侧滑块上下移动，再点一次恢复。 |
| 退格和回车 | 输入栏下方的两个按键直接操作 Android。按 Esc 可收起输入栏。外接键盘可直接使用方向键和可打印 ASCII 字符。 |
| 旋转设备、通知栏、音量、电源 | 点「更多」进入设备控制。点空白处或下拉面板标题可关闭。 |
| 单手点到屏幕顶部 | 竖屏全屏时长按侧边手柄，画面会缩到同侧下方。轻点空白处或再次长按即可还原。 |
| 连接中换挡 | 在「更多 → 画质」中对照实收尺寸与当前长边上限。只换画质，控制和声音保持连接。网络或编码器承压时，调高档位后会等画面稳定再逐级恢复。切换编码或帧率上限会短暂重连，保留全屏和静音选择。 |
| 隐藏控制栏 | 轻点手柄。直接操作画面也会收起工具。 |
| 断开连接 | 全屏时点「更多 → 断开连接」。普通模式也可点页顶的「断开」。系统中断手势或连接超时时，会向 Android 发送取消手势，避免把中断当成抬手点击。网页卡住时会取消按住的手指，过期的点击、滚动和按键会被丢弃。原窗口保留全屏和声音选择，最多重连两次。浏览器报告离线时先等网络恢复，最多等 20 秒，可随时取消。 |
| 查看实时状态 | 点设备名、FPS 或全屏顶部状态条，查看首帧就绪时间、编解码、各环节帧率、控制往返时间、两段中继耗时、声音缓冲和间断。 |
| 移动键盘焦点 | 用 Tab 或 Shift+Tab 切换网页控件。全屏时选中侧边手柄，按回车或空格展开。 |
| 切换语言 | 在连接前点 EN 或中文，也可以在页面地址后加 `?lang=zh` 或 `?lang=en`。 |

连接成功后，浏览器会记住画质、编码、帧率和是否连接后全屏，也会保留手柄位置、侧转和安全区设置。密钥、输入草稿和声音开关不会写入这些偏好。浏览器报告页面转入后台后，设备端保留 1.5 秒视频，方便快速切回，随后暂停视频上行。连接存续期间，Android 仍在采集，已开启的声音继续传输。切回时，先确认画面是最新的再恢复触控。

**画面短暂卡住时**，仍可以编辑文字、移动手柄位置或调整画质选项。「更多」和「画质」会保留当前选择。等新画面到达后，再操作设备、发送文字或应用画质。如果文字在途中已过期，网页保留草稿并提示，是否重发由你决定。草稿清空表示设备端已将命令写入 scrcpy，仍需看画面确认目标应用是否接受。

**同步声音**默认关闭。开启后将 Android 系统声音以 48 kHz 双声道 AAC 单向转到浏览器。[Android 11](https://github.com/Genymobile/scrcpy/blob/v5.2/doc/audio.md) 连接时需解锁，旧版系统不支持采集。部分应用会限制采集，手机本机也可能停止外放。静音只控制浏览器播放。要结束采集，请断开后关闭「同步声音」再连接。此版本不回传浏览器麦克风。

音频数据报在大小允许时会附带上一帧，单次丢包时可以及时补音。开声音时每段链路需为音频预留约 0.26 Mbps，另计网络协议开销。界面的 Mbps 读数只统计视频。

## 如何降低延迟

| 画质 | 长边上限 | 60 FPS 目标码率 | 120 FPS 目标码率 |
| --- | ---: | ---: | ---: |
| 流畅 | 1024 像素 | 2 Mbps | 3 Mbps |
| 均衡 | 1600 像素 | 4 Mbps | 6 Mbps |
| 超清（默认） | 3200 像素 | 20 Mbps | 30 Mbps |

**超清**优先使用手机原始分辨率，长边最高 3200 像素。比如 1080 × 2400 的手机可以原尺寸传输，较小的屏幕不会放大。点 **FPS → 视频** 查看实际分辨率。想节省流量可以选「均衡」或「流畅」。

从 v0.6.0 起，默认画质为「超清」。手动切换后会记住你的选择。更新到 v0.6.8 不会重置画质、密钥、编码、帧率或全屏设置。

建议编码选「自动」。网关会结合 Android 编码器和浏览器解码能力选择格式。Android 10 及以上还会参考厂商提供的[性能点](https://developer.android.com/media/optimize/performance/codec)，优先选能覆盖当前画面尺寸和目标帧率的硬件编码器。硬件条件相当时，如果浏览器接受硬件解码偏好且报告可流畅、低功耗地解码 AV1，「超清」会优先选 AV1。其余并列情况依次优先 H.265、AV1、H.264。只有软件编码可用时，通常 H.264 更省处理器资源。也可以手动指定格式。连接前会标出本浏览器无法解码的格式。具体分辨率和手机端编码能力在连接时确认。

自动编码下，如果手机列出的编码器启动失败，或浏览器无法解码实际视频，页面会在首帧前尝试双方都支持的其他格式。每种格式最多试一次。手选编码只使用指定格式。界面显示实际采用的格式，首帧时间包含切换耗时。

选择「流畅 + 120 FPS」时，为了减少编码排队，软件 H.265 的长边上限是 512 像素，软件 AV1 是 640 像素。想看清小字可试试 H.264，或选择「均衡」。

自动帧率会在 Android 上报硬件编码器，且浏览器接受硬解偏好或报告流畅、节能解码时请求 120 FPS，其他情况请求 60 FPS。[浏览器最终自行决定是否使用硬解](https://www.w3.org/TR/webcodecs/#hardware-acceleration)。120 FPS 是请求上限，实际帧率还受画面变化、采集、编码、带宽、解码、屏幕刷新率和省电设置影响。

滑动不顺时，连续滑动几秒，再点 **FPS → 流畅度**。已请求 120 FPS，但采集和绘制都在 60 FPS 左右时，先检查安卓的高刷新率设置、省电模式和应用帧率上限。如果采集快、绘制慢，再看接收、解码和画面更新估计，尝试「均衡」或「流畅」。静止时帧率降低是正常现象。控制往返时间测到设备端进程为止，中继模式会分别显示两段耗时。手指触碰到屏幕实际变化还要加上采集、编解码和显示时间。详见[技术设计和验证边界](docs/design.md)。

如果请求的帧率已经覆盖手机屏幕支持的所有刷新率，采集端会跳过编码器的重复限帧。软件不会修改手机的刷新率和省电设置。要体验 120 FPS，请在安卓开启高刷新率，同时确认正在使用的应用也支持高帧率。

给 **USB 设备端**加上 `-session-stats`，每次投屏结束后可在本机查看一条[统计摘要](docs/design.md#usb-session-summary)。`drag` 单独统计连续拖动时的采集、接收和绘制帧率，方便和包括按住、松手后惯性滚动在内的 `active_fps` 对比。还可查看各画质的实收码率、调整原因、尺寸调整次数和会话结束时的状态。摘要不记录画面、坐标、输入内容或密钥。

### 帧率优先与实测

按下、抬起和文字走独立的可靠流。网络丢了心跳时，下一次触摸无需等待心跳重传。按下和抬起在约 18 毫秒后各补发一次，只有刚好缺少的下一条指令才能提前生效，同一次触摸只处理一遍。移动轨迹和画面反馈走数据报。长按期间，每隔 50 毫秒确认一次触点，连续 400 毫秒没有有效确认就取消整个手势。可以在本机[模拟触摸前或触摸时短暂断网](CONTRIBUTING.md#measure-input-during-packet-loss)，检查反应时间和拖动落点。

上表列的是目标码率上限。使用或切换到「超清」时，初始预算最高为 6 Mbps。链路通畅时，60 FPS 可升到 20 Mbps，120 FPS 可升到 30 Mbps。浏览器把接收、解码和绘制放在独立线程，减少页面交互的影响。画面变化时，每秒最多反馈 20 次收到的帧、字节数和时间戳。任意一段中继链路上，QUIC 往返时间快速上升，或丢包后发送窗口收缩，都能提前触发调节。网络跟不上时先请求 Android 降码率，持续吃紧时等手指抬起再降分辨率，保留原来的帧率上限。两种帧率都可把视频目标降到 550 kbps，此时文字会变糊。链路好转后，浏览器用连续三个关键帧的传输耗时估算带宽。松手或滚轮操作后的 750 毫秒内，码率可以提高，分辨率暂不上调。带宽够用时，「超清」可以跳过中间档位，直接恢复原屏。编码器可能超出目标码率，也可能只支持较低分辨率。

浏览器收到首帧后立即反馈传输耗时。首帧传输过慢时，设备端会先调低码率。带宽很窄且静止时的重复帧仍然偏大，设备端可以在第一次滑动前降低分辨率。

连续滑动时，「超清」会比较实际编码量和目标码率。部分硬件编码器即使收到很低的目标码率，仍会输出每秒几兆比特的数据。如果画面因此积压，设备端可以在画面静止时暂时降低分辨率，维持帧率上限。带宽恢复后再提高画质。

快速滑动停止后，「超清」保留最后一帧，避免强制补发大关键帧导致小字变糊或下次操作延迟。「均衡」和「流畅」仍可在 Android 重复最后一帧、链路充足时请求一次关键帧。如果之前因编码积压降低了分辨率，等 45 秒保护期结束且传输稳定后，停在当前页阅读也能逐级恢复清晰度。操作工具栏和键盘也会推迟这次恢复，停止操作至少 2.5 秒后才会尝试。

即使网速足够，画面也可能在编码时排队。「采集排队估计」显示的是画面送上网络前，相对近期最快状态多等了多久。持续积压会单独触发降分辨率。降到最低档（长边 512 像素）时，支持的软编码器只保留最新一张待送画面。小字可能变糊，建议先用「自动」让手机优先选择硬件编码器。

1. 点 FPS →「流畅度」，滑动手机，对照采集、接收、解码、绘制四个阶段的帧率和最近约 30 秒的曲线。「链路」还能查看往返耗时和从设备端拿到编码帧到画布绘制的估计时间。
2. 在 Android 版打开「触控响应测试」。用 USB 网关时也能单独打开这个页面，无需启动 Shizuku。在浏览器点「更多 → 测手感」，按提示轻点中央圆点 10 次。若设备端丢弃过期触摸，按提示再点一次即可，已有样本会保留。柱子的三种颜色分别表示浏览器事件排队、处理触控到绘制变色画面、绘制到页面读出新颜色。总时间不含触控硬件和屏幕实际出光。
3. 要测一段完整的操作，在浏览器点 FPS →「流畅度」→「测 30 秒」。第一次触碰或滚动画面时开始计时。可以操作任意应用，或用这次触碰点安卓版的「30 秒流畅度测试」。顶部小计时器不拦截触摸。请保持页面在前台。
4. 计时结束后轻点顶部的「测量完成 · 查看结果」。提示收起后，也可以从 FPS →「流畅度」打开。点**「定位最长间隔」**，或在曲线上拖动。蓝色短线标出浏览器收到画质调整的时段，选中后可以对照当时的长边上限、实收长边和本段最后一次调整的原因。橙点标出绘制间隔超过 100 ms 的时段。选中一秒后，对照同一对画面在设备端交帧、浏览器收齐和绘制时分别相隔多久。三个数不能相加。比如设备端相隔 8 ms，接收时拉长到 110 ms，绘制时是 113 ms，可以先看链路。画面本身静止时也会出现长间隔。
5. 点「回到均值」查看全程。开声音时还会显示间断次数和最长间断。「看实时」与「看结果」可以来回切换。改设置或断开前点「导出指标」，本地 JSON 会保留各时段的画面间隔、音频丢弃和补回数量，以及整个连接的音频丢弃原因。丢弃不一定造成声音间断。文件不含画面、密钥、域名或设备名称。

没有手机也可以[测量浏览器处理能力](CONTRIBUTING.md#measure-the-video-path)。脚本生成 60 或 120 FPS 的 H.264、H.265 或 AV1 动态画面和 AAC 测试音，分别统计解码、绘制和刷新回调中的画面更新。[弱网测试](CONTRIBUTING.md#measure-a-bandwidth-drop)会在本机模拟带宽骤降或随机丢包，记录最长停顿、限速段绘制帧率和恢复过程。[换网测试](CONTRIBUTING.md#test-network-changes)还能分别切断浏览器和手机的旧路径，验证触点释放和音频恢复。

## 常见问题

| 现象 | 优先检查 |
| --- | --- |
| 无设备、未授权或离线 | 解锁手机、确认 USB 调试授权，运行 `-check`。若 ADB 在系统 PATH 中，也可运行 `adb devices` 查看状态。 |
| Linux 显示 `no permissions` 或 Windows 识别不到手机 | Linux 检查当前用户组的 USB 权限和设备的 udev 规则。Windows 检查厂商提供的 ADB 驱动。详见 [Android USB 配置指南](https://developer.android.com/studio/run/device?hl=zh-cn)。 |
| macOS 阻止打开启动器 | 核对下载文件后，参考 [Apple 的说明](https://support.apple.com/zh-cn/guide/mac-help/open-a-mac-app-from-an-unknown-developer-mh40616/mac)。也可自行从源码构建。 |
| 中继已连接，设备端离线 | 查看 APK 或电脑端提示，核对域名、UDP 端口及中继占用情况。详见[排查步骤](docs/relay.zh-CN.md#4-从-iphone-连接)。 |
| 能打开网页，连接失败 | 填写密钥前先点**使用指南 → 检查连接**。检查访问地址与 `-origin` 是否一致、证书链是否受信任、显示的 UDP 地址和端口是否可达。反代需保留原 Host 且不得缓存 `/config`。 |
| 设备已被占用 | 在另一窗口断开。每个网关同时只允许一位操作者。 |
| 编码不支持或黑屏 | 试试「自动」或「H.264 + 流畅」。受保护的内容可能无法采集。 |
| 没有声音 | 连接前打开「同步声音」并解锁手机。点 FPS 看最近 5 秒的信号。如果接近静音，试试安卓版「触控响应测试 → 播放测试音」。有信号时检查浏览器播放、本机音量和蓝牙输出。 |
| 服务端文件校验失败 | 从对应版本的发布包重新取出文件，或用 `-server 路径` 指定经过核验的副本。 |

## 从源码构建

以下命令构建电脑端和云端共用的程序。APK 的 SDK、Gradle 与签名步骤见 [Android 构建说明](docs/android.md)。

使用 [go.mod](go.mod) 指定的 Go 版本，前端已嵌入程序。构建 USB 或 APK 所需的采集端还需 Python 3.9+、Git、JDK 21、[Android SDK](docs/android.md#build) 平台 37.0 和构建工具 37.0.0，并设置 `ANDROID_HOME`。只运行云中继可跳过采集端构建。

```sh
python3 scripts/build_server.py
go build -trimpath -o wt-scrcpy .
./wt-scrcpy -version
./wt-scrcpy -check
```

USB 模式会校验 scrcpy 服务端文件的 SHA-256。请将配套的 JAR 和程序放在一起。构建脚本会校验上游源码包，应用补丁，再校验产物。离线构建时可给脚本传入 `--source /path/to/scrcpy-5.2.tar.gz`。`-check` 在 USB 模式检查本机配置、ADB 设备和服务端文件，在纯中继模式检查域名、证书和两把密钥。实际编码能力与跨网链路需要在连接时验证。

[参与开发](CONTRIBUTING.md) · [打包和发布](docs/releasing.md) · [Apache-2.0 许可证](LICENSE) · [第三方声明](NOTICE) · [scrcpy 许可证](licenses/scrcpy.txt)

wt-scrcpy 是独立项目，与 Genymobile 无官方关联。感谢 [scrcpy](https://github.com/Genymobile/scrcpy)、[quic-go](https://github.com/quic-go/quic-go) 和 [webtransport-go](https://github.com/quic-go/webtransport-go) 的贡献者。
