# Release notes

## v0.6.14

[Downloads](README.md#downloads) · [中文下载](README.zh-CN.md#下载) · [Session summary](docs/design.md#usb-session-summary)

### 连续滑动与视频播放

- Android 10 及以上请求 120 FPS 时，支持当前分辨率和处理速率的 H.265 硬件编码器可以提前申请更多处理能力。保持原有帧率上限和分辨率，实际耗电和温度取决于设备。
- 连续滑动时，主机根据每帧数据量判断何时恢复画质。网络已经追上时，迟到的回执不会单独引发一次突发降码率。链路充足时，超清模式最快在稳定传输半秒后首次提升画质。
- 播放器根据网页刷新节奏安排 24、25、30、60 和 120 FPS 画面。最多暂存一帧，触摸会立即结束等待。松手后从 120 回落到 60 FPS 时能更快恢复均匀显示。
- 更新 USB 主机及配套采集文件，或更新独立 APK。使用中继时也请更新中继，再重新打开网页。无需重新配对。

### Continuous motion and video

- At 120 FPS on Android 10 or later, eligible HEVC hardware encoders request extra processing capacity for the current resolution. The capture limit and resolution stay the same. Power use and heat can vary by device.
- During swipes the host checks per-frame demand before restoring quality. A late acknowledgement alone no longer triggers a burst cut after the queue drains. Ultra can raise quality after half a second of stable delivery on a fast link.
- The player uses the page refresh clock to space 24, 25, 30, 60 and 120 FPS sources. It holds at most one frame and releases it on touch. It also detects the return to 60 FPS sooner after a fling.
- Update the USB host together with its capture server or install the updated standalone APK. Update any relay and reopen the page. Your pairing stays in place.

## v0.6.13

[Downloads](README.md#downloads) · [中文下载](README.zh-CN.md#下载) · [Session summary](docs/design.md#usb-session-summary)

### 滑动开始时的响应

- 有些画面平时以 60 FPS 播放，手指一滑就提速到 120 FPS。编码器来不及缩小每帧的数据量时，刚滑出的几帧会在网络里排队。
- 超清模式请求 120 FPS 时，主机先把按下事件发给安卓。只有在最近几帧的数据量显示提速可能占满链路时，才临时降低码率。分辨率和帧率上限保持不变。
- 200 毫秒后，送达情况良好且数据量回稳时，主机就可以提前恢复画质。固定帧率的视频不会因连续点击反复预留带宽。主机根据安卓画面时间戳判断是否真的提速，避免把 USB 集中到达的帧误认为高帧率。
- 更新 USB 主机或独立 APK。使用中继时也请更新中继并重新打开网页，以便在统计信息里查看调整原因。已保存的配对和偏好继续有效。

### Swipe response

- Some apps switch from 60 to 120 FPS on touch. The first frames can fill a network queue before the encoder adjusts its output per frame.
- In Ultra at 120 FPS, the host forwards the press first. It trims bitrate temporarily if recent frame sizes indicate the faster stream could fill the link. Resolution and the FPS ceiling stay unchanged.
- After 200 ms, healthy delivery and a settled encoder can restore quality early. Android frame timestamps have to confirm faster motion before another reservation. This keeps repeated taps on a fixed-rate video or a burst of delayed USB reads from triggering repeated cuts.
- Update the USB host or standalone APK. If you use a relay, update it and reopen the page to see the new adjustment reason. Saved pairing and preferences stay in place.

## v0.6.12

[Downloads](README.md#downloads) · [中文下载](README.zh-CN.md#下载) · [Session summary](docs/design.md#usb-session-summary)

### 连续画面和触控

- 在连续播放时，播放器根据网页刷新节奏安排绘制。视频和网页都接近 120 Hz 时也能平滑提前到达的帧。触控期间立即绘制，输入优先发送。
- 大帧可以边读边发。采集端请求按需关键帧，减少定时大帧带来的停顿。编码器仍可能自行发送关键帧。
- 发送端会在短暂等待期间复核网络抖动，减少误降码率和不必要的补帧。如果发送已经失败且画面持续落后，先降低补帧码率，避免反复发送大帧。
- 主机取消旧视频流时会通知中继，减少中继等待阻塞写入超时的时间。
- 连续六个音频包的波形都稳定且周期相同时，播放器可用剩余的音频缓冲弥补更长的间断。短促音效不会获得额外延长。
- 超清在带宽恢复后优先补回分辨率。请求 120 FPS 时，如果编码持续积压，主机可以先降低码率，让编码器在原分辨率下赶上。帧率上限不变。
- 修复调整分辨率时画面恢复请求被合并的问题。控制连接确认画面仍然缺失时，可以在原有断线时限内再请求一次重置。
- USB 主机可选的会话摘要分别统计接近 60 和 120 FPS 的时间段。可以对照主机时间戳、收帧、绘制、网页刷新和画面更新的长间隔。
- 请将 USB 主机和随附的采集 JAR 一起更新，或安装新版独立 APK。使用中继时也需更新中继。重新打开网页即可，已保存的配对和偏好继续有效。

### Continuous playback and touch

- The player uses page refresh timing to pace early frames, including when both the source and page run near 120 Hz. Touch bypasses pacing and input goes out before a pending draw.
- Large pictures can start streaming while the host is still reading from Android. Both hosts request key frames on demand to avoid periodic bursts. Encoders can still send keys independently.
- Before a sharp bitrate cut, the sender checks whether delayed acknowledgments have caught up. A large queue or fresh loss bypasses this check. If a write fails while delivery is falling behind, the host trims the bitrate before requesting a replacement key.
- A relay can interrupt a blocked write as soon as the host retires its video stream.
- Six sustained audio units with the same period can use the remaining concealment reserve during a longer gap. This adds no startup delay.
- Ultra restores pixels before spending extra bandwidth on a reduced picture. With a 120 FPS cap, sustained capture pressure can first lower the bitrate in place. The requested frame rate stays unchanged.
- A resize no longer blocks recovery for a full second. If the host confirms that the picture is still missing, the browser can retry one reset within the original disconnect deadline.
- Optional USB summaries separate playback near 60 and 120 draws per second. Compare gaps in host timestamps, frame arrivals, draws, page callbacks and estimated updates.
- Replace the complete USB host package with its matching capture JAR or install the updated standalone APK. Update any relay and reopen the page. Saved pairing and preferences stay in place.

## v0.6.11

[Downloads](README.md#downloads) · [中文下载](README.zh-CN.md#下载) · [Session summary](docs/design.md#usb-session-summary)

### 连续播放与帧率显示

- 顶部的 ≈ FPS 按网页刷新时的新画面估算。同一次刷新之前的多次绘制只计一次。点开视频详情可以比较接收、解码、绘制、更新间隔 P95 和最大值。
- 在接近 60 FPS 的连续画面中，播放器最多暂存一张提前到达的帧，计划等待不超过 12 毫秒。触控、刚操作过的画面和持续 120 FPS 的视频直接绘制。
- 减少周期性大关键帧。浏览器利用普通帧估算带宽，大帧传到一半遇到拥塞时也能反馈进度。如果补出的关键帧再次丢失，主机可以立即请求替换。
- 画面变化很小时，短暂的反馈延迟不会轻易打断码率恢复。出现丢包、关键帧堵塞或持续积压时仍会降档。
- 超清在网络降档后遇到首次轻度采集积压，且帧率仍接近上限时，最快 5 秒可尝试恢复一档。USB 主机的可选会话摘要新增 `near60`，涵盖没有触控的连续播放。
- 更新 USB 主机或独立版 APK 和所用的中继，重新打开网页即可。采集 JAR 与 v0.6.10 相同，无需重新配对。

### Playback and frame timing

- The ≈ FPS badge estimates page refreshes with a new frame. Several draws before the same refresh count once. Tap it for receive, decode and draw rates plus P95 and maximum update gaps.
- For playback near 60 FPS, the player can hold one early frame with a scheduled wait of up to 12 ms. Touch, recent input and sustained 120 FPS streams bypass pacing.
- Fewer periodic keys reduce delivery spikes. The browser measures ordinary video transfers and reports progress during a stalled frame. The host can replace a newly discarded repair key immediately.
- During light playback, brief feedback jitter is less likely to reverse bitrate recovery. Loss, queued keys and growing backlogs still trigger congestion control.
- When a network reduction precedes a mild capture backlog near the requested FPS, Ultra can retry one size step after five seconds. Optional USB summaries include `near60` windows during hands-off playback.
- Update the USB host or standalone APK and any relay, then reopen the page. The capture JAR is unchanged from v0.6.10. Saved pairing stays in place.

## v0.6.10

[Downloads](README.md#downloads) · [中文下载](README.zh-CN.md#下载) · [Session summary](docs/design.md#usb-session-summary)

### 弱网滑动与画质恢复

- 带宽骤降时，给安卓编码器留出应用新码率的时间，尽量复用即将到来的关键帧。若实际输出仍过大并持续积压，超清会在手指抬起后降低分辨率，保留所选帧率上限。
- 网络恢复后，超清根据最近三次关键帧的传输情况提高清晰度。码率稳定后，尽量一次回到之前的分辨率，减少滑动间隙的画面停顿。
- 中继为设备启动和首次浏览器探测预留时间。USB 主机的可选会话摘要可以区分设备出帧、浏览器首次反馈和首次绘制，并按分辨率统计操作时间。
- 请更新 USB 主机或独立版 APK。使用中继时请同时更新中继。采集 JAR 与 v0.6.9 相同，无需重新配对。

### Swiping and picture recovery on variable connections

- After a sharp rate cut, the host gives Android time to apply the new bitrate and can use an upcoming key frame. If the encoder still outruns the connection, Ultra can reduce resolution between gestures while keeping the chosen FPS limit.
- Three recent key transfers help Ultra rebuild its video budget. Once it holds, the host can restore the previous resolution with fewer capture restarts.
- The relay allows for device startup before the first browser probe. Optional USB session summaries separate the first encoded picture, arrival report and draw report, and show active time by capture size.
- Update the USB host or standalone APK and any relay you run. The capture JAR is unchanged from v0.6.9. Pairing stays in place.

## v0.6.9

[Downloads](README.md#downloads) · [中文下载](README.zh-CN.md#下载) · [Session summary](docs/design.md#usb-session-summary)

### 前台保持亮屏

- 投屏页面在前台时，即使停下来阅读，安卓也会保持亮屏。切到后台、页面挂起或连接中断后，安卓按原来的设置自动熄屏。无需修改系统超时或充电设置。
- 从后台返回时，如果需要恢复画面且主屏已休眠，设备端会尝试唤醒一次。普通心跳不会反复点亮手动关闭的屏幕，锁屏仍由安卓管理。
- USB 模式请同时更新程序和同包的采集 JAR。独立模式请更新 APK。无需重新配对或更换中继配置。

### Keep Android awake while viewing

- A live foreground page keeps Android awake while you read. Hiding the page, suspending the browser or disconnecting lets the normal screen timeout take effect. Screen timeout and charging settings stay unchanged.
- When a returning page needs a fresh picture, the host can wake a sleeping main display once. Ordinary keep-alive messages leave a manually switched-off display alone. Android still handles screen locking.
- USB users should update the executable and capture JAR together from the same ZIP. Standalone users can update the APK. Pairing and relay settings stay in place.

## v0.6.8

[Downloads](README.md#downloads) · [中文下载](README.zh-CN.md#下载) · [Session summary](docs/design.md#usb-session-summary)

### 分辨率切换后的画面恢复

- 旋转屏幕或调整分辨率时，Android 需要重建采集画面。设备端从新画面的首个关键帧开始计算积压，避免把重建耗时算进网络延迟，导致误降码率和连续跳帧。
- 同一分辨率下的常规关键帧不会重置积压计时。真实丢帧和持续积压仍会触发恢复。
- 更新 USB 设备端程序或独立运行的 APK 后重新连接即可。采集 JAR 与 v0.6.7 相同，保留现有密钥和偏好。

### Video after a resolution change

- After rotation or a resolution change, the host starts measuring the new queue from the first keyframe on the new capture surface. This prevents a slow Android restart from triggering an unnecessary bitrate cut and discarding the next sequence of frames.
- Routine keyframes on the same surface leave the queue estimate intact. Real loss and sustained backlog still trigger recovery.
- Update the USB host or standalone APK and reconnect. The capture JAR is unchanged from v0.6.7. Existing keys and preferences stay in place.

## v0.6.7

[Downloads](README.md#downloads) · [中文下载](README.zh-CN.md#下载) · [Session summary](docs/design.md#usb-session-summary)

### 停顿后的第一划

- 对 H.264、H.265 和 AV1，向 Android 编码器请求限制静止期间累计的单帧码率预算，减少恢复运动时的大帧积压。保留原始画面时间戳、音频时序和 60 / 120 FPS 上限。实际效果取决于设备和链路。
- 选择超清和 120 FPS 时，如果静止重复帧没有超出一帧的预算，实测传输速率又比当前目标高出至少 50%，保留当前码率，减少再次滑动时的细节损失。
- 修复停顿后遇到带宽突降时降码率过晚的问题。若上一帧在浏览器中已停留至少 150 毫秒，判断视频是否积压时会扣除这段时间。
- USB 设备端的可选 `-session-stats` 摘要单独列出连续拖动时的帧率、码率调整原因和调整尺寸的次数，并记录首次绘制反馈时间、最后一次反馈距断开的时间和结束信号。默认关闭，无需额外网络上报。
- 更新 USB 设备端程序或独立运行的 APK 后重新连接即可。采集 JAR 与 v0.6.6 相同，保留现有密钥和偏好。

### The first swipe after a pause

- Ask Android to limit how much extra data H.264, HEVC and AV1 can spend on a frame after a pause. This can reduce queueing as motion resumes. Original picture timestamps, audio timing and the 60 / 120 FPS ceilings stay intact. Results depend on the encoder and the network.
- Ultra at 120 FPS retains its bitrate when a repeated still picture fits a single frame budget and measured throughput is at least 50% above the current target. This protects fine detail as the next swipe begins.
- Respond sooner to a bandwidth drop after a pause. Exclude the browser’s previous hold time of 150 ms or more when measuring video progress through a growing queue.
- The optional USB `-session-stats` summary separates drag rates from holds and flings. It includes adjustment triggers, size changes, first draw report time, final report age and the termination signal. It stays off by default and sends no extra traffic.
- Update the USB host or standalone APK and reconnect. The capture JAR is unchanged from v0.6.6. Existing keys and preferences stay in place.

## v0.6.6

[Downloads](README.md#downloads) · [中文下载](README.zh-CN.md#下载) · [Session summary](docs/design.md#usb-session-summary)

### 超清模式下的连续滑动

- 如果连续滑动时画面越积越多，且编码器在降码率后仍持续超出预算，超清可在松手后暂时降低分辨率。无需等到画面静止，帧率上限保持不变。
- 修正 WebKit 在高帧率下对 AV1 解码能力的判断。连接时选择「超清」和「自动」编码，如果硬件条件相当，且浏览器接受硬件解码偏好并报告 AV1 播放流畅、省电，优先选择 AV1。手动指定编码的行为不变。
- 保留首帧解码的启动等待时间，避免测速探测过早触发断线。进入正常播放后的心跳超时仍为 2.8 秒。
- 请更新 USB 设备端程序或独立运行的 APK 以及使用中的中继。采集 JAR 与 v0.6.5 相同。重新连接即可，原有密钥和偏好会保留。

### Repeated swipes on Ultra

- If the encoder keeps exceeding a reduced bitrate while the video queue grows, Ultra can temporarily reduce resolution between gestures even when scrolling continues. The frame rate limit stays in place.
- Query WebKit with an AV1 level suited to the requested frame rate. When otherwise equal hardware encoders are available, Auto on Ultra prefers AV1 if the browser accepts a hardware preference and reports smooth, power-efficient decoding. Manual selections are unchanged.
- Keep the startup allowance through the initial timing probe so a slow first decode can complete. The foreground heartbeat timeout remains 2.8 seconds during playback.
- Update the USB host or standalone APK and any relay. The capture JAR is unchanged from v0.6.5. Reconnect with the existing key and preferences.

## v0.6.5

[Downloads](README.md#downloads) · [中文下载](README.zh-CN.md#下载) · [Session summary](docs/design.md#usb-session-summary)

### 慢网下的首轮滑动和连续操作

- 浏览器在解码前反馈首帧到达时间。首帧传输过慢时先调整码率，保留帧率上限。
- 超清会识别硬件编码器持续超出目标码率的情况。画面出现积压后，优先在滑动间隙调整分辨率。带宽恢复后可跳过中间档位。
- 静止时预留带宽不再阻碍下一次滑动的拥塞响应。收到延迟的重复帧时减少额外关键帧，真正丢帧时仍请求修复。
- 短暂断音后，连续到达的音频已满足缓冲和波形要求时，可提前恢复播放。正常播放的起始缓冲保持 24 毫秒。
- USB 设备端的 `-session-stats` 新增操作期间的采集长边范围和设备端 QUIC 往返耗时。默认关闭。
- 请更新设备端程序或 APK 和使用中的中继。采集 JAR 与 v0.6.4 相同。刷新网页或退出后重开主屏幕 App 即可沿用原有密钥和偏好。

### Starting and swiping on constrained links

- Report the first complete frame before decoding. A slow transfer can lower the opening bitrate while preserving the selected frame rate limit.
- Ultra checks whether the encoder continues to exceed its target under pressure. A pause between swipes gives it time to adjust the capture size. Faster key transfers can shorten the return to full resolution.
- Let a new swipe respond to congestion immediately after an idle bitrate change. Avoid sending another key for a delayed repeat unless the stream stalls or loses a frame.
- Resume audio sooner after a gap when a burst covers the learned lead and carries a sustained waveform with enough reserve. The initial buffer stays at 24 ms.
- The optional USB host flag `-session-stats` reports the range of captured long edges and the host’s QUIC round trip during interaction.
- Update the host or APK and any relay. The capture JAR is unchanged from v0.6.4. Reload the tab or reopen the Home Screen app. Saved credentials and preferences stay in place.

## v0.6.4

[Downloads](README.md#downloads) · [中文下载](README.zh-CN.md#下载) · [Session summary](docs/design.md#usb-session-summary)

### 超清连续滑动

- 上一帧已送达时，两次滑动之间的停顿不再算作网络积压。超清会根据实际编码量和传输延迟调整码率，保留帧率上限。
- 合并同一批丢包引发的降码率和临近的关键帧请求。解码队列持续繁忙时，画布继续更新。
- 浏览器改变可用高度时，只要画面的位置、大小和方向不变，就能继续滑动。
- 启用 `-session-stats` 后，USB 设备端在断开时分画质汇总操作期间的帧率和接收码率。默认关闭。
- 请更新设备端程序或 APK，使用中继时也请更新中继。采集 JAR 与 v0.6.3 相同。刷新网页或重开主屏幕 App 即可沿用已保存的密钥。

### Repeated swipes in Ultra

- Exclude time spent on a fully delivered still image from the next swipe’s backlog. Ultra checks actual encoder output and delivery pressure while preserving the requested FPS limit.
- Avoid repeated cuts for the same packet loss and merge repair requests with imminent key frames. Keep drawing while the decoder catches up.
- Keep a swipe active across viewport height changes when the picture stays in place at the same size and orientation.
- The optional USB host flag `-session-stats` reports interaction frame rates and received video bitrate by preset at disconnect.
- Update the device host or APK and any relay. The capture JAR is unchanged from v0.6.3. Reload the browser or reopen the Home Screen app to use your saved key.

## v0.6.3

[Downloads](README.md#downloads) · [中文下载](README.zh-CN.md#下载) · [Session summary](docs/design.md#usb-session-summary)

### 高刷新率与网络波动

- 当投屏帧率上限覆盖安卓屏幕的所有刷新率时，跳过编码器的重复限帧。手机系统设置保持不变。
- 区分本地采集积压和网络拥堵，减少画面恢复时不必要的降码率。带宽骤降时，及时停发过期帧，分批发送新的关键帧，触控与音频继续独立传输。
- USB 设备端新增可选参数 `-session-stats`，断开时在本机输出操作期间的帧率、往返耗时和采集排队统计。默认关闭。
- 使用电脑连接时请同时更新程序和包内的采集 JAR。独立运行的手机请更新 APK，使用中继时请同步更新中继。

### High refresh rates and changing bandwidth

- Avoid redundant encoder frame dropping when all Android display modes fit the requested FPS. Phone refresh and power settings stay unchanged.
- Distinguish local catch-up bursts from network congestion. A sharp rate cut retires stale video and spreads the replacement burst while input and audio stay independent.
- USB hosts can opt into a local end-of-session summary with `-session-stats`. It reports interaction frame rates, round trips and capture queueing.
- Update the USB host and bundled capture JAR together, or update the standalone Android APK. Update the relay if used.

## v0.6.2

[Downloads](README.md#downloads) · [中文下载](README.zh-CN.md#下载) · [Phone layout](docs/design.md#moving-input-and-media)

### iPhone 全屏显示

- 修复部分 iPhone 从主屏幕启动时，安卓底部导航键和网页工具栏超出屏幕的问题。画面仍然顶部对齐，按安卓原始比例放大。
- 从后台切回、收起键盘或重新打开网页时，应用会重新测量可见高度。可用空间变大时，画面也会相应放大。

**升级方法**　从 v0.6.1 升级时，更新提供网页的网关即可。刷新 Safari，或从 App 切换器划掉主屏幕网页 App 再打开。无需删除图标或重新输入已保存的密钥。从更早版本升级时，请同步更新中继和设备端。

### Full screen on iPhone

- Fixed a layout that could push Android navigation keys and the web toolbar below the visible screen in Home Screen apps. The picture stays top-aligned and keeps its original proportions.
- The app measures the visible area again on return to the foreground, keyboard dismissal and page restoration. The picture grows when the available space increases.

**Upgrading from v0.6.1** only requires updating the gateway that serves the web page. Reload Safari or quit and reopen the Home Screen app. Keep the icon and saved key. For earlier versions, update the relay and device host together.

## v0.6.1

[Downloads](README.md#downloads) · [中文下载](README.zh-CN.md#下载) · [Input timing](docs/design.md#moving-input-and-media)

### 修复左右短划偶尔不翻页

- 以前，安卓按网络包到达的间隔判断滑动速度。碰到抖动，原本连贯的动作可能在松手时被判定为停住。现在按浏览器采样时间还原触摸节奏。
- 移动和抬手时附带最近 48 毫秒内最多 6 个真实触点。漏收时按顺序补齐，已经处理的触点不会重放。无需等下一帧，也不会拉长滑动距离。
- 画面内的翻页和惯性滚动仍由安卓应用判断。如果浏览器只提供一个移动点，短划仍可能停在原页。
- 断开过程中立即刷新网页时，新页面会在原有的 6 秒握手时限内等待旧连接释放设备。可以随时取消，其他窗口仍无法挤掉正在操作的人。
- 安卓端的「回到主屏幕」现在会打开系统桌面，避免刚授权后又回到 Shizuku。
- 电脑快捷启动时，如果默认端口被占用，会先取得可用的 UDP 端口，再绑定同端口的 TCP，减少 Windows 上的启动失败。手动指定的端口保持不变。

**升级方法**　触控传输格式已更改。请同时更新中继和设备端。USB 用户使用压缩包内配套的程序与 JAR，手机直连用户更新 APK。刷新网页，或从 App 切换器划掉主屏幕网页 App 再打开。原地址、密钥和反代配置可继续使用。

### More reliable short swipes

- Android now gets the timing of the finger samples. Network jitter could previously make a continuous swipe look like a pause just before lift.
- Moves and lifts carry up to six real samples from the last 48 ms. The host fills missing positions in order, skipping duplicates. Input goes out immediately and the distance stays unchanged.
- Android apps decide whether to turn a page or start a fling. A short gesture with only one movement sample may still settle on the original page.
- A page refreshed during disconnect can wait for the previous session to finish within the existing six-second handshake deadline. You can cancel the wait. A refresh cannot evict another operator.
- The Android app’s **Return to home screen** button opens the launcher even when Shizuku was the previous app.
- If the default desktop port is busy, the shortcut reserves a UDP port before binding TCP there. This avoids Windows startup failures when a TCP port is unavailable for UDP. Explicit ports stay fixed.

**Upgrade the relay and device host together.** The touch packet format has changed. Use the USB executable with the JAR in the same download, or update the Android APK. Reload the page or quit and reopen the Home Screen app. Keep the existing address, keys and proxy settings.

## v0.6.0

[Downloads](README.md#downloads) · [中文下载](README.zh-CN.md#下载) · [Frame pacing](docs/design.md)

### 默认超清，优先保留原屏小字

- 默认使用「超清」，长边上限从 2160 提至 3200 像素。1080 × 2400 的手机可以直接传原尺寸。点 FPS → 视频 → 画面尺寸查看实际分辨率。
- 超清以最高 6 Mbps 起播。根据链路余量，60 FPS 目标最高 20 Mbps，120 FPS 最高 30 Mbps。流量有限时可以选「均衡」或「流畅」。
- 网络吃紧时先降码率，持续积压再降分辨率。滑动期间恢复到起播码率后，只有近期关键帧传输显示带宽充足才继续提码率。松手或滚轮操作后，自动提升分辨率会等 750 毫秒，减少惯性滚动中的停顿。带宽恢复时，超清可以跳过中间档位，直接恢复原屏。自动调节保留所选帧率上限，实际帧率取决于设备和网络。
- 超清在滑动停止时保留最后一帧，避免额外的大关键帧模糊小字。丢帧修复仍然生效。
- 快速起滑时，提前到达的移动点会在按下指令确认后生效。拖动时立即发送位置，9 毫秒内没有新位置且发送通道空闲时补发一次，过期或重复的位置不会再次触发移动。
- 请求 120 FPS 但采集和绘制持续在 60 FPS 左右时，「流畅度」会提示检查安卓的刷新率设置。
- 前台播放时，视频接收或绘制可在两次常规心跳之间补发一次心跳，减少 WebKit 短暂停顿导致的重连。
- 旧版本会自动保存默认画质。升级后首次打开统一选「超清」，之后记住手动选择。已保存的密钥、编码、帧率和全屏设置保持不变。

**升级方法**　USB 用户请一起更新电脑端和随包的服务器 JAR，手机直连用户请升级 APK。使用中继时也请更新中继，然后重新打开网页或主屏幕图标。地址、密钥和反代配置可以沿用。

### Ultra by default

- Ultra requests the native display up to a 3200 px long edge, previously 2160 px. A 1080 × 2400 phone can now send its full picture. Check the actual size under **FPS → Video**.
- Start or switch to Ultra at up to 6 Mbps. With enough capacity, the target can reach 20 Mbps at 60 FPS or 30 Mbps at 120 FPS. Choose Balanced or Fast to save data.
- Reduce bitrate first and resize after sustained pressure. During a drag or fling, only increase beyond the initial budget when recent key frames show enough headroom. After touch release or scrolling, wait 750 ms before raising resolution automatically. Ultra can skip intermediate sizes on a recovering link. The selected FPS cap stays in place. Actual frame rate depends on the devices and network.
- Ultra keeps the final picture after scrolling. Forcing a large key frame can soften small text. Recovery after missing video remains active.
- Apply an early movement as soon as its press arrives. While dragging, repeat the latest position once after 9 ms if the sender is free and no newer position has arrived. Expired or duplicate positions cannot move a finger again.
- Motion now suggests checking Android refresh settings when capture and drawing stay near 60 FPS on a 120 FPS request.
- During motion a video arrival or draw can send a heartbeat between regular samples. This reduces reconnects during short WebKit stalls.
- Older releases saved the default quality automatically. The first launch after this upgrade selects Ultra. Subsequent choices are remembered. Saved keys, codec, FPS and full screen settings stay in place.

**Upgrade** the USB host together with its bundled server JAR, or install the updated Android APK. Update any relay as well. Reopen the page or Home Screen app. Keep your address, keys and proxy settings.

## v0.5.2

[Downloads](README.md#downloads) · [中文下载](README.zh-CN.md#下载) · [Frame pacing](docs/design.md)

### 高清起播与弱网恢复

- 新建「高清」连接保留请求的分辨率，先用 6 Mbps 起播。链路通畅时，60 FPS 和 120 FPS 的目标码率上限仍是 12 和 18 Mbps。
- 网络拥堵时，调节码率前已经发出的旧画面不再连续触发降档。持续收不到新帧时会提前请求较小的画面，等待手指抬起再调整分辨率。
- 带宽恢复后，即使暂时跑不满所选档位，也能逐级恢复分辨率。自动调节始终保留所选的帧率上限。
- 浏览器按实际关键帧间隔估算可用带宽。前台解码卡住但新画面仍在到达时，接收线程可以补发心跳。锁屏或切后台时，系统仍可能暂停网页。

**升级方法**　更新连接安卓设备的电脑端或安卓 APK。使用中继时也请更新中继服务，然后重新打开网页或主屏幕图标。地址、密钥和反代配置可以沿用。

### Detail startup and recovery

- Detail starts at the requested resolution with a 6 Mbps budget. A healthy link can still reach the 12 Mbps ceiling at 60 FPS or 18 Mbps at 120 FPS.
- Late frames already in flight before a rate cut get time to drain. A confirmed freeze can trigger an earlier resize once all contacts are up.
- Reduced pictures can regain resolution in steps on a link that cannot sustain the preset ceiling. The selected FPS cap stays in place.
- The browser measures actual key frame spacing. A new frame can send an overdue foreground heartbeat even while the decoder is waiting. The OS can still suspend a background page.

**Upgrade** the USB host or Android APK and any relay you use. Reopen the page or Home Screen app. Keep your address, keys and proxy settings.

## v0.5.1

[Downloads](README.md#downloads) · [中文下载](README.zh-CN.md#下载) · [Key storage](SECURITY.md#saving-a-key-on-a-personal-device)

- **Full screen** keeps the original aspect ratio, aligns the picture to the top and colors unused space on phones. **To edges** uses the largest available viewport by default. Installed iPhone web apps request the space behind the status bar and match its color to the picture. iOS controls the system icons and can obscure the top edge. Choose **More → Full screen → Safe area** to keep the picture clear of system controls.
- **Remember key and auto-connect** is checked by default on HTTPS. After the first picture the browser saves an encrypted local copy. Returning to the same browser or Home Screen app starts one connection automatically. **Uncheck this on shared devices.** A person who can use this browser profile can also use the saved key.
- **Forget key** removes the automatic copy, leaving the active connection running. Disconnect alone keeps the copy. A rejected key returns to manual entry. Optional passkey verification replaces automatic sign-in. Local USB approvals remain temporary.

**Upgrade** the relay or direct gateway that serves the page, then reopen it. Keep the same address and key. Connect once in each window that uses separate website storage. No change to the capture protocol or reverse proxy is needed.

**中文**　全屏时画面顶部对齐，保持安卓原始比例，按可用宽度或高度放大。默认贴边显示，主屏幕网页会尽量用到 iPhone 顶栏背后的区域。若系统图标遮挡画面，可在「更多 → 全屏范围」选择「安全区域」。HTTPS 网页首次显示画面后会加密保存密钥，下次从同一浏览器或主屏幕图标打开会自动连接。共用设备请取消勾选。可在「更多」里忘记密钥，或设置通行密钥改为每次验证。更新提供网页的中继或直连网关即可，原地址和密钥继续有效。

## v0.5.0

[Downloads](README.md#downloads) · [中文下载](README.zh-CN.md#下载) · [Relay setup](docs/relay.md) · [中继部署](docs/relay.zh-CN.md)

**Keep your HTTPS site and certificate manager.** Proxy the site to `http://127.0.0.1:8787` and route UDP 8443 separately. The relay and USB gateway work with Nginx, Caddy or your preferred HTTPS front end. The proxy keeps the website key. Direct HTTPS is available with your own `-cert` and `-key`.

- Use a domain, IPv4 or IPv6 address for the site. Advertise a separate media domain, IP or port with `-media`. Change the local UDP listener independently with `-udp-listen`.
- Install the Linux backend with `sudo sh deploy/install-relay.sh phone.example.com`. It leaves the site, certificates and firewall alone. The [guide](docs/relay.md) includes proxy, manual and Docker examples.
- Identify the actual UDP destination in **Guide → Run test** before entering a key. The browser checks the endpoint and trust mode against the page. A process restart during setup can refresh changed transport pins before authentication.
- Pair the Android app or desktop USB host with the complete `device.wt-device` file. The device uses the paired relay identity for this connection only. The operator imports `browser.wt-browser`. The signing file `transport.key` stays on the relay.
- Reduce the APK size by leaving the desktop launcher, relay server and web interface out of both Android native libraries.
- Cancel a slow file import or paste a key while waiting. A late file read cannot replace a manual entry.
- Keep the last picture, open toolbar and video draft through a picture refresh or a foreground reconnect. You can keep editing local settings. Device commands and Apply stay disabled until a fresh frame arrives. Disconnect clears the picture.
- Recognize handle taps when Safari delays pointer release or skips the click. Preserve zoom and pan when a late tap crosses the long-press threshold.
- Send a pending heartbeat on a new frame if the browser delays timers during playback.
- Move Disconnect away from the center during recovery. Enter and Space no longer end the session when the screen locks for a refresh.
- If a recovered picture drops again, use the remaining reconnect attempt immediately while online. Keep the delay after a failed attempt.
- Show the confirmed capture limit as soon as the device replies after a return to the app or a quality adjustment.
- Send live movement in datagrams and confirm the final point once on the reliable input stream after a 32 ms pause. A video frame can trigger the confirmation if the browser delays timers.
- Recover faster when a proxy briefly loses its upstream. Reuse the unlocked audio output and its worklet when the transport closes just after the sound stream.
- Restore detail after congestion even when capture slows to 10–24 FPS. A short gap between pictures no longer restarts the bitrate recovery timer.
- Keep the audio lead that just absorbed a late packet until delivery settles. Regular playback still starts with a 24 ms lead.

**Deployment changes** — This version removes built-in ACME and the old installer options. Use [the upgrade instructions](docs/relay.md#upgrades-rotation-and-shutdown) before replacing a running relay. Moving to proxy mode requires fresh files, a private HTTP upstream and updated clients. Back up your configuration first. With direct HTTPS, specify both certificate paths explicitly. Local USB startup is unchanged.

[Previous release](https://github.com/LiuTangLei/wt-scrcpy/releases/tag/v0.4.0)

## v0.4.0

[Downloads and setup](README.md#downloads) · [中文说明](README.zh-CN.md) · [Remote access](docs/relay.md) · [家宽中继](docs/relay.zh-CN.md)

**Upgrading a relay from 0.3 requires new setup files and the `/device/v5` host and relay.** Back up the old configuration, run `-init-relay` in a new private directory and [upgrade both ends together](docs/relay.md#upgrades-rotation-and-shutdown). Start the relay with `-relay DIR` and the USB host with `-connect device.wt-device`. Reopen the browser or Home Screen app and import `browser.wt-browser`. The relay can read the screen, sound and controls. Keep the two files private.

- **Start on a computer.** Extract the ZIP and run `Start.cmd`, `Start.command` or `./start.sh`. The launcher finds ADB or offers to install verified Platform Tools from Google after you accept the terms. It waits for USB authorization and lets you choose a phone. Local access uses a six-digit comparison with the terminal. Sharing through a relay requires an explicit choice.
- **Connect from home.** Install a Linux service with automatic TLS on dedicated TCP and UDP 443, or keep Nginx on TCP 443 and send WebTransport directly to UDP 8443. The phone or USB host connects out and shows the browser address, including the correct HTTPS port. The browser can wait for the phone to come online. The device can try the other IP family and recover a lost idle connection.
- **Use an iPhone one-handed.** Launch from the Home Screen. Hold the side handle in portrait to bring the top closer. In landscape, hold to open local zoom. Pan with the overview, leaving two-finger gestures available to Android. The browser and Android app follow the system color scheme.
- **Spend fewer taps reconnecting.** Import or paste a complete setup. On personal devices, opt in to an encrypted local copy using a supported browser passkey or Android Keystore. Android can retry when its default network changes. On desktop, preview pasted text before sending it to Android. Brief video stalls preserve local zoom, unsent text and touch test results. If a paste expires in transit, review your draft and decide whether to send it again.
- **Keep scrolling responsive.** The controller reacts to congestion on either relay leg and to sustained encoding delays. It keeps the requested FPS limit as it adjusts bitrate and image size. Input deadlines start at the original event. A stalled page can no longer keep extending a held gesture. The connection panel shows recent audio activity. The APK adds a test tone and the browser can locate the longest gap in a motion sample.

Includes a modified scrcpy 5.2 capture server and a [signed APK](SECURITY.md#android-release-identity) for Android 11+ on arm64-v8a or x86_64. Desktop downloads have no Apple notarization or Windows Authenticode signature. Check `SHA256SUMS`. The 120 FPS setting is a ceiling. [Performance and hardware use](docs/design.md#validation-boundary) depend on your devices, browser and connection.

## v0.3.0

Control an Android phone from Safari or Chrome with WebTransport. For an iPhone, add the page to the Home Screen and start with Fast, Auto codec and Auto FPS. [English guide](README.md) · [中文说明](README.zh-CN.md)

- **Connect from home.** Use a USB computer, or run the Android 11+ APK with Shizuku. Both can dial out to a [trusted relay](docs/relay.md) behind a domain you control. No inbound port is needed at home. The relay can read media and input. Keep ADB private.
- **Keep motion smooth.** Auto prefers hardware encoders and decoders. It can select H.265, AV1 or H.264. Congestion lowers bitrate first and can reduce resolution while retaining the FPS limit. Auto now handles the first picture arriving before the codec list. Manual selections stay fixed.
- **Operate with one hand.** Use multi-touch, side-handle gestures, rotation, a movable view and keyboard input. Optional 48 kHz stereo AAC carries Android audio to the browser.
- **Measure on your setup.** Inspect both network legs, record a 30-second motion sample or measure touch response with the APK. A 120 FPS request depends on source motion, encoder, network, browser and display. A browser draw count alone cannot establish a physical refresh rate.

Choose a ZIP for macOS, Windows or Linux on ARM64 or x64. Keep the included modified scrcpy 5.2 JAR beside the executable. The Android APK supports arm64-v8a and x86_64. Check [the signing certificate](SECURITY.md#android-release-identity) and `SHA256SUMS`. The desktop builds lack Apple notarization and Windows Authenticode signatures. This is an independent project.

For a previous test build, update the USB host or APK, relay and web page together. Close any pinned Home Screen window and reopen it.

## v0.3.0-rc.2

Update the APK or USB host and relay together for the new `/device/v4` protocol. The capture JAR still uses scrcpy 5.2, with a new [patch](capture/scrcpy-5.2.patch) and digest. Reopen any pinned Home Screen window after upgrading.

- **Release builds.** Packaging checks the signed APK's build input digest, including the Go sources shared with the desktop host. Rebuild the APK when updating this release.
- **Launch.** Safari can reuse versioned scripts and styles when reopening the Home Screen app. The entry page and connection settings still load from the gateway. If you paste a key and press Go while video support is still being checked, the page shows a cancellable request and connects once ready. The Guide can check configuration and WebTransport connectivity before you enter a key or bring the device online.
- **Phone controls.** A software keyboard can cover the Connect button on an iPhone. In portrait the button moves next to the key. The keyboard Go action can start sound directly. Landscape controls fit beside a portrait image when space allows. The browser remembers working video choices. Returning to an app checks the current picture before accepting touch. Movements use 24-byte datagrams. A held finger repeats its final position once to cover packet loss. Taps and drags can cross a capture resize while the display stays in the same orientation.
- **Video.** Codec menus mark formats the browser cannot decode before you enter the key. Auto can move to another mutually supported codec on a video startup failure. Manual choices stay fixed. The USB host unlinks the loaded JAR, selects an encoder and starts it in one Android process. Android hardware performance points inform encoder selection at the requested resolution and FPS. A dedicated worker handles WebTransport, WebCodecs and drawing. After a retransmission the worker gives the decoder up to 6 ms to free a slot before discarding a group. Live feedback and rising round-trip times can lower the bitrate before a video backlog builds. The controller protects ongoing gestures and keeps the FPS ceiling. It recognizes a second bandwidth drop during recovery. QUIC loss and a contracting send window on either hop can trigger a bitrate reduction before a queue builds. During recovery the browser measures three key frames to help restore detail without extra test traffic. Both FPS limits can use a 550 kbps video target when necessary. After a fast scroll the host can request a single key frame to clear residual compression artifacts without restarting capture. A confirmed still page can regain resolution after the encoder has cooled down. Local controls postpone this change until the page has been idle for 2.5 seconds. Changing presets can skip a capture restart when the display or a rejected encoder size already limits the picture.
- **Capture delays.** Motion reports show estimated queue growth before transmission. Blue ticks on the completed chart identify quality adjustments and their triggers. A burst during a new capture stall can keep the current bitrate when delivery is healthy. Arm a 30-second test, start it with a real touch, and compare the saved result with live data. A sustained backlog can lower resolution independently of bitrate. When the encoder falls far behind, the host can skip an intermediate resize. Changing presets preserves active bandwidth and capture limits. The settings panel and motion chart distinguish the long-edge target from the actual picture. Android can reuse the virtual display across size changes and skip a restart when the encoder already uses the requested limit. If the first frame after a change never arrives, the browser requests a fresh capture. On supported Android software encoders, the lowest tier replaces stale input before encoding.
- **Touch under packet loss.** On both relay legs, taps and lifts use a reliable input stream independent of periodic probes. One delayed copy of each press and lift can fill the next missing command before a retransmission arrives. Cumulative playback feedback and time-limited contact confirmations use datagrams. The [input test](CONTRIBUTING.md#measure-input-during-packet-loss) drops outgoing browser traffic around a heartbeat and checks the final position of each drag.
- **Network changes.** An authenticated page can replace its own lost connection. Another window cannot take over. The host expires delayed input. An interrupted press, an expired lift or a silent path triggers one Android `ACTION_CANCEL` for the whole gesture. Sound can recover across a gap without another tap when the browser keeps audio unlocked.
- **App switching.** A hidden page pauses video uploads after 1.5 seconds. On return, the host requests a fresh image if frames were skipped. Audio can continue while the connection stays open.
- **Sound.** Android gets a real-time priority request for AAC encoding. AAC decoding feeds an AudioWorklet with a bounded stereo buffer. Short waveform crossfades handle timing changes and smooth over a burst of discarded audio. Diagnostics separate startup overflow from later drops. Nearby gaps share a reserve. A sustained stereo waveform can cover up to one additional AAC unit when the buffer is about to run out. Redundant copies cannot crowd out distinct packets while the decoder starts. Local reports distinguish interruptions, discarded units by cause, recovered units and time added or removed.
- **Measurement.** Open a completed run with a tap. Jump to the longest gap or drag the motion chart to compare the same two frames at the host, on arrival and at draw time. View first-frame timing, separate input queueing, touch-to-draw time and page readback, and distinguish a current but idle display from a stalled stream. The [browser tests](CONTRIBUTING.md#measure-the-video-path) cover UI stalls, bandwidth changes on either relay leg and added propagation delay.

120 FPS depends on the source, encoder, browser and display. Remote control still requires an authorized phone and a trusted gateway or relay with UDP access. See [setup](README.md) or [中文使用说明](README.zh-CN.md).

## v0.3.0-rc.1

Update the relay, host and web client together. Device connections use `/device/v2`. The matching `wt-server-v5.2.jar` is built from verified scrcpy sources and a [published patch](capture/scrcpy-5.2.patch). USB hosts now load the JAR locally. See the [build instructions](README.md#build-from-source) for source builds.

- Keep the FPS limit through congestion. Adjust the Android encoder bitrate in response to delivery feedback, defer size changes during touch, and restore quality up to the size Android delivered. Reproduce a bandwidth drop with the [loopback test](CONTRIBUTING.md#measure-a-bandwidth-drop).
- Switch quality while keeping control and audio alive. Change codec and FPS during a session with a short restart. Request a fresh picture and suspend input if video falls behind a working control channel.
- Hold the side handle to reach the top of the display with one thumb. The web app and Android host both use the name wt-scrcpy.
- Check frame pacing, control round trips and playback buffering. Run a 30-second motion test or measure touch response with the Android app. Export a local report without images, keys, addresses or device names.
- Send AAC over low-latency datagrams with single-packet loss recovery when frames fit. Bound the playback queue and adjust scheduling after underruns.

## v0.2.0-rc.1

Reach a phone behind home NAT or CGNAT from a domain you control. A trusted server accepts outbound WebTransport from the device and the browser. Start with the [relay guide](docs/relay.md) or [中文部署指南](docs/relay.zh-CN.md).

- Use the USB host for unattended operation, or install the standalone Android 11+ APK and authorize Shizuku over wireless debugging. The app has a visible stop action and needs a manual restart after reboot.
- Share a server with existing HTTPS sites using Nginx on TCP 443 and wt-scrcpy on UDP 8443. Templates also cover a dedicated TCP/UDP entry point, systemd and Compose.
- Generate independent browser and device keys. Export the device configuration for import from the Android document picker. Only an authenticated operator starts capture.
- Inspect both network legs from the iPhone status bar. Change the requested frame rate or quality while keeping the audio output, mute setting and immersive view. A deliberate device stop ends browser authorization.
- Packages include six desktop/server builds, Android for arm64-v8a and x86_64 in one APK, and source. The supported server is scrcpy 5.2.

The relay can read media and input. Both clients need outbound UDP. One phone and one operator can use a relay at a time. Hardware acceleration and 120 FPS depend on the endpoints. Physical device performance and Internet latency require measurement in the intended environment.

## v0.1.0-rc.2

Control Android from Safari or Chrome. Use the ZIP matching the computer that runs ADB. Keep the included scrcpy server beside the executable. Install Android SDK Platform Tools separately, authorize the device, then run `./wt-scrcpy -check` and `./wt-scrcpy`. On that computer, open `http://127.0.0.1:8787`. For an iPhone, configure a trusted HTTPS origin as described in the included guide.

### What changed on phones

- Launch from the iPhone Home Screen to hide Safari’s address bar. The default view protects the cutout and home indicator. The edge option fills more of the window.
- Move the handle to either side. Tap for controls, swipe inward for Back, angle up for Home or down for Recents. Slide back to cancel.
- Turn the picture locally when portrait lock gets in the way. Android keeps its own orientation and taps follow the picture.
- Type above the iOS keyboard, zoom in on the last touch and move the visible section with a slider. Sending is explicit. Separate buttons send Backspace and Enter to Android.
- Change quality and FPS from **More**. Capture restarts in place with the current mute and full-screen choices. A lost connection also recovers in place, with a cancel button and up to two retries.

### Included

- Official scrcpy 5.2 server with a pinned SHA-256 and direct compressed video forwarding over WebTransport.
- Hardware-aware H.265, AV1 and H.264 selection, three quality presets, and automatic, 60 or 120 FPS limits.
- Multi-touch input, mouse, keyboard, explicit text paste, device controls, rotation, draggable full-screen controls and a screen wake lock when available.
- Optional 48 kHz stereo AAC playback with mute, bounded buffering and independent audio failure handling.
- English and Simplified Chinese UI, live stream details and limited reconnects.
- Local ephemeral credentials and a separate HTTPS deployment mode with private key files, exact origin checks and one active operator.
- ZIPs for macOS, Linux and Windows on amd64 and arm64, source ZIP, checksums and bundled dependency notices.

### Limits

- Remote access needs trusted HTTPS and a working UDP path for HTTP/3. ADB requires authorization on the phone.
- Browser codec support and hardware acceleration vary. 120 FPS is a requested limit. Actual frame rate and physical input latency depend on both devices and the network.
- Audio forwarding requires Android 11 or later and browser AAC support. Some content cannot be captured. Browser microphone forwarding is outside this release.
- Simulator and local browser testing cover the main flows. High-refresh physical devices and public Internet paths still need field validation. These builds have no Apple notarization or Windows publisher signature.

### 中文摘要

本次重点改进 iPhone 全屏操作。通过 Safari 添加到主屏幕后，可以在独立窗口里用侧边手柄返回、回到主屏或打开最近任务。「更多」里能换手、切换安全区、侧转画面、调整画质和帧率。键盘上方可放大刚才点过的输入位置。切换画质时会短暂重启投屏，保留全屏与静音选择。网络中断时可原地重连两次，也可随时取消。

支持硬件优先的 H.265、AV1 和 H.264、最高 120 FPS 的请求上限、多点触控、AAC 声音及中文输入。请选择运行 ADB 的电脑所对应的压缩包。解压后保留随附的 scrcpy 服务端，按中文说明完成 USB 调试授权和密钥配置。

跨设备访问需要可信 HTTPS 和畅通的 UDP。实际帧率取决于设备和网络。实体高刷手机、公网手感、Apple 公证和 Windows 发布者签名仍待核验或办理。
