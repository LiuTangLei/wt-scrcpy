# Security

[English guide](README.md) · [中文使用说明](README.zh-CN.md)

## Trust boundaries

Use wt-scrcpy only with an Android device you own or have permission to administer. Treat access to an unlocked screen as access to the apps, notifications and logged-in accounts on that device. There is one operator per gateway process. Anyone who knows the access key and can reach the gateway can become that operator. There are no read-only roles, individual accounts or per-action approval prompts.

Trust the gateway host, its local users, its ADB installation, the Android device and the browser profile. The gateway terminates TLS, sees encoded screen and audio data, and translates control events into scrcpy messages. USB debugging grants the host significant privileges. Keep [ADB](https://developer.android.com/tools/adb) and its pairing ports off the public network. Disable USB debugging or revoke debugging authorizations when no longer needed.

## Trusting a reverse relay

- A [relay](docs/relay.md) terminates two TLS sessions and serves the controlling JavaScript. Its administrator and anyone able to change the page or server can access the session. This design has no end-to-end encryption between the browser and the phone. Use a server you control.
- A browser key grants control. A device key lets its holder impersonate a phone, receive the operator's text and actions, or occupy the relay. Generate independent random keys. The relay authenticates the browser before pairing, and removes its key before forwarding settings to the device. Keep authorization headers out of logs.
- Treat `.wt-device` files as credentials. Transfer them privately and remove copies from downloads, shared storage and backups. Verify the destination domain before connecting. A custom CA changes trust for the outbound connection. Use only a CA you control.
- Terminating the device process cuts off that device. Disconnecting a browser leaves the device available to another holder of the key. Revoke a compromised key by replacing its file and restarting the relay. Replace any exported copies. Rotate both keys after compromise of the relay.
- The Android APK requires shell-level control through [Shizuku](https://shizuku.rikka.app/guide/setup/). Verify the APK signer before authorizing it. The app uses a visible service and keeps credentials in memory. Use Stop on the device to end sharing. Revoke Shizuku permission and turn off wireless debugging when finished. Treat the OS, keyboard, clipboard and file provider as trusted components.

## Deploy a private gateway

- Prefer the loopback default or a private network with access controls. For remote browsers use a dedicated HTTPS origin with a trusted certificate and a firewall allowing only intended clients. Route TCP and UDP to the same gateway or relay. An HTTPS proxy can share TCP 443 with other sites when UDP reaches the relay separately. Apply network controls to both ports. A login page in front of TCP traffic does not cover QUIC. Avoid hosting unrelated scripts or services on that origin.
- Place the executable, ADB and TLS material in trusted locations. Run as an unprivileged account. Use `-serial` to select the intended Android device when several are present.
- Use `-generate-token` and keep the file private. It requests mode `0600` on Unix. On Windows use a directory with a restricted ACL. The gateway reads the file at startup. To revoke a key, stop the process and restart with a new key file. Stopping the process also ends active control.
- The loopback mode prints a temporary key that remains usable for the life of that process. Keep terminal history, screen shares, service logs and crash dumps private. Never put keys in a URL, issue, screenshot or command-line argument.
- The HTTPS page and `/config` are accessible before authentication. The optional network test reads that configuration, opens a WebTransport session and closes it without sending an access key or opening a control stream. The gateway checks Host and Origin, requires TLS 1.3 at its own remote listeners, and validates the key on the control stream before starting scrcpy. It caps pending sessions. Use upstream network access controls for traffic filtering and denial-of-service protection.
- Verify the release checksum against a trusted copy and, if available, the [GitHub build attestation](https://docs.github.com/en/actions/how-tos/secure-your-work/use-artifact-attestations/use-artifact-attestations). The gateway checks its pinned scrcpy SHA-256 even for an explicit `-server` file.

## Data handling

The bundled client loads assets from the page origin and keeps the access key in page memory while connected or reconnecting. The browser can cache versioned JavaScript, CSS and SVGs. These files contain no session data. The HTML entry point and `/config` use `no-store`. Each manual connection creates a fresh random page identifier. After a network change, replacing the old path requires both the access key and the matching identifier. The relay sends neither value to the device. The page clears the input on submission and discards both values on disconnection. The browser, extensions, OS and password manager remain outside the application's control.

The only preference record written by the client is `wt-scrcpy.view` in local storage. It contains handle placement, safe area, rotation, video preset, codec, FPS limit and the full-screen startup choice. Video choices persist once a picture arrives or the operator switches presets live. The client never writes keys, device identifiers, drafts, audio choices or media to this record. Clearing site data resets the view. When storage is unavailable, view settings last until the page is closed or reloaded.

The optional touch test samples five color points locally from the remote canvas. The Android test page needs no screen-control permission. The page checks the target before each test tap and the media worker checks arriving frames during the test. The checks prevent accidental taps on most unrelated screens. They are a visual aid and cannot authenticate an app. Exported metrics contain timing and media statistics, including a UTC timestamp, dimensions and codec. The client creates a local file and does not upload it. Review it before sharing.

Audio is opt-in and goes from Android to the browser. Muting controls playback. End the session to stop capturing. Explicit paste writes the supplied text to the Android clipboard. Automatic clipboard sync is disabled. The gateway does not store recordings or forward clipboard updates from the phone. Disconnect before leaving the computer unattended. Hiding a tab releases active touches but may leave the session connected.

## Android release identity

The APK distributed by [LiuTangLei/wt-scrcpy](https://github.com/LiuTangLei/wt-scrcpy/releases) uses the package `dev.wt.scrcpy`. Its signing certificate has this SHA-256 fingerprint.

```text
b10e79784e386f0bb6c03e8cd69799565a616bc6509eb7cb7eecb98da6db793b
```

Run `apksigner verify --verbose --print-certs FILE.apk` and check the signer certificate before granting Shizuku access. The per-file SHA-256 in `SHA256SUMS` changes with each build.

## Report a security issue

Use **Security → Report a vulnerability** on the GitHub repository when [private vulnerability reporting](https://docs.github.com/en/code-security/how-tos/report-and-fix-vulnerabilities/report-a-vulnerability/privately-reporting-a-security-vulnerability) is available. If the option is unavailable, request a private contact channel from the maintainer without posting details publicly. Include the version, platform, impact and a minimal reproduction with synthetic data. Remove access keys, certificates, serial numbers, hostnames, device images and personal information.

Security fixes target the latest stable release and the main branch.

## 中文安全提示

只连接你有权管理的设备。拿到浏览器密钥且能访问网关的人可以操作手机，包括已登录的应用。设备密钥泄露可能导致他人冒充手机、接收输入内容或占用中继。使用 `-generate-token` 分别生成两把密钥，限制文件读取权限。把 `.wt-device` 当作密钥保管，导入后清除传输副本。

[中继模式](docs/relay.zh-CN.md)分段加密，云服务器可读取画面、声音和操作，务必信任中继和网页服务的管理者。网页反代的访问控制不会自动保护 UDP。切勿向公网开放 ADB、无线调试或配对端口。怀疑泄露时停止服务、替换对应密钥并重启。如果服务器失陷，需更换两把密钥。

安卓独立模式会获得 Shizuku 提供的 shell 控制权限。授权前应核对发布的 APK 和[固定的签名证书指纹](#android-release-identity)。切到后台可能仍保持连接。浏览器断开后设备端可以继续待命，如需停止共享请在手机或电脑上结束设备端服务。

浏览器仅在本地保存手柄位置、安全区、侧转、画质、编码、帧率上限和连接后全屏偏好。连接密钥、输入内容和声音开关不写入这些偏好。切回前台时，会等设备端确认当前画面再恢复操作。

浏览器静音时手机仍可能采集声音。主动发送文字会更新 Android 剪贴板。报告安全问题请使用仓库 Security 页的私密漏洞报告功能。入口不可用时，只公开询问私下联系方式。请勿公开复现细节、密钥、证书、主机信息、手机序列号和真实屏幕内容。
