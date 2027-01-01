# Security

[English guide](README.md) · [中文使用说明](README.zh-CN.md)

## Trust boundaries

Use wt-scrcpy only with an Android device you own or have permission to administer. Treat access to an unlocked screen as access to the apps, notifications and logged-in accounts on that device. There is one operator per gateway process. Anyone who knows the access key and can reach the gateway can become that operator. There are no read-only roles, individual accounts or per-action approval prompts.

Trust the gateway host, its local users, its ADB installation, the Android device and the browser profile. The gateway terminates TLS, sees encoded screen and audio data, and translates control events into scrcpy messages. USB debugging grants the host significant privileges. Keep [ADB](https://developer.android.com/tools/adb) and its pairing ports off the public network. Disable USB debugging or revoke debugging authorizations when no longer needed.

## Trusting a reverse relay

- A [relay](docs/relay.md) terminates two TLS sessions and serves the controlling JavaScript. Its administrator and anyone able to change the page or server can access the session. This design has no end-to-end encryption between the browser and the phone. Use a server you control.
- A browser key grants control. A device key lets its holder impersonate a phone, receive the operator's text and actions, or occupy the relay. Use `-init-relay` in a new directory. It generates two independent random keys. The relay authenticates the browser before pairing, and removes its key before forwarding settings to the device. Keep authorization headers out of logs.
- Treat both `browser.wt-browser` and `device.wt-device` as plaintext credentials. Give each file only to its intended recipient. Transfer them privately and remove copies from downloads, shared storage and backups. Verify the public page and media addresses before connecting. In direct mode a custom CA replaces system roots for this connection only.
- Terminating the device process cuts off that device. Disconnecting a browser leaves the device available to another holder of the key. Follow the [rotation procedure](docs/relay.md#upgrades-rotation-and-shutdown). In proxy mode replace the device file and `transport.key` as a pair. Replace all files after compromise of the relay.
- The Android APK requires shell-level control through [Shizuku](https://shizuku.rikka.app/guide/setup/). Verify the APK signer before authorizing it. The app uses a foreground service and keeps credentials in memory by default. Use Stop on the device to end sharing. Revoke Shizuku permission and turn off wireless debugging when finished. Treat the OS, keyboard, clipboard and file provider as trusted components. **Paste setup** reads a single text item only when tapped. Clear sensitive copies from your clipboard and its history.

## Deploy a private gateway

- Prefer loopback or a private network with access controls. Use a dedicated, trusted HTTPS origin. Avoid unrelated scripts and services on it. Apply network controls to both the website and UDP. A website login does not protect QUIC.
- **Proxy mode** keeps the website's private key with your proxy. Limit the private HTTP listener to that proxy, preserve the original Host including the port and disable caching of `/config`. Anyone able to alter HTML, scripts or configuration on either side of the proxy can compromise the session. The browser authenticates short-lived WebTransport certificates with [hashes](https://www.w3.org/TR/webtransport/#dom-webtransportoptions-servercertificatehashes) from this site.
- Keep `transport.key` on the relay and out of the web root. The device file carries the corresponding public trust anchor, scoped to the configured media host and this app. Never install it as a system CA. In direct mode, provide your own certificate and protect its private key.
- The optional desktop `INSTALL` prompt requests [Google Platform Tools](https://developer.android.com/tools/releases/platform-tools) directly from `dl.google.com` only after you accept the [Android SDK terms](https://developer.android.com/studio/terms). The launcher verifies the ZIP against a pinned SHA-256 before extraction. Protect the installed cache like any other executable directory. Existing ADB installations, including one on PATH, take precedence and are outside this check.
- Place the executable, ADB and TLS material in trusted locations. Run as an unprivileged account. Use `-serial` to select the intended Android device when several are present.
- For direct HTTPS use `-generate-token` and keep the file private. It requests mode `0600` on Unix. On Windows use a directory with a restricted ACL. The gateway reads the file at startup. To revoke a key, stop the process and restart with a new key file. Stopping the process also ends active control.
- With `-open`, check the six digits on your own page and at the console before pressing Enter. Enter `N` to deny a request. The digits identify the request. The browser generates a random key, submits its digest over loopback HTTP and sends the key through pinned WebTransport. Stop the launcher to revoke access. Starting without `-open` or a key file prints a temporary key that remains usable for the life of that process. Keep terminal history, screen shares, service logs and crash dumps private. Never put keys in a URL, issue, screenshot or command-line argument.
- The HTTPS page and `/config` are accessible before authentication. The optional network test reads that configuration, opens a WebTransport session and closes it without sending an access key or opening a control stream. The gateway checks Host and Origin, requires TLS 1.3 for WebTransport and direct HTTPS, and validates the key on the control stream before starting scrcpy. It caps pending sessions. Use upstream network access controls for traffic filtering and denial-of-service protection.
- Verify the release checksum against a trusted copy and, if available, the [GitHub build attestation](https://docs.github.com/en/actions/how-tos/secure-your-work/use-artifact-attestations/use-artifact-attestations). The gateway checks its pinned scrcpy SHA-256 even for an explicit `-server` file.

## Saving a key on a personal device

Saving is optional. Keep the original files in a secure location. Deleting a saved copy has no effect on other copies, an active session or the relay. For revocation replace the key on the server and restart the service.

- **Browser auto-connect** is on by default on HTTPS when site storage is available. After the first frame, `wt-scrcpy.remember` holds an origin-bound AES-GCM ciphertext and IV in local storage. A non-extractable Web Crypto key in IndexedDB permits decryption without a prompt. Anyone with access to this browser profile or scripts running on the origin can use it. On shared devices, uncheck **Remember key and auto-connect** before connecting. **Forget key** removes this copy and turns off auto-connect. Disconnect separately to end the current session. Local desktop approvals are never saved.
- **Passkey verification** replaces auto-connect and deletes the automatic copy. On supported HTTPS domains, Quick connect uses a platform passkey with user verification and the [WebAuthn PRF extension](https://www.w3.org/TR/webauthn-3/#prf-extension) to protect a local copy. The `wt-scrcpy.unlock` entry holds the credential ID, random salt, IV and AES-GCM ciphertext bound to this origin. Clearing website data removes it. Deleting a local copy leaves the passkey in your credential manager, where it may be synced. A passkey alone cannot restore the file. The server still accepts the browser key directly. The page can read it after unlock, so this feature depends on a trusted server and browser.
- **Android**. When selected, the app stores the relay address in readable form and seals the device key and paired relay identity or optional CA with AES-GCM, binding them to the address. The [Android Keystore](https://developer.android.com/privacy-and-security/keystore) key requires a strong biometric or device credential to save or unlock. Once started, the service can reconnect while running. Stopping ends sharing. Use Remove to delete the saved setup. Losing the lock credential or clearing app data may require the original file.

## Data handling

The bundled client loads assets from the page origin and keeps the access key in page memory while connected or reconnecting. The browser can cache versioned JavaScript, CSS and SVGs. These files contain no session data. The HTML entry point and `/config` use `no-store`. Each new login creates a fresh random page identifier. After a network change, replacing the old path requires both the access key and the matching identifier. The relay sends neither value to the device. The page clears the input on submission and drops the in-memory session credentials on disconnection. The encrypted local copy survives disconnection. The browser, extensions, OS and password manager remain outside the application's control.

The browser saves preferences in `wt-scrcpy.view` in local storage. It contains handle placement, safe area, rotation, video preset, codec, FPS limit and the full-screen startup choice. Video choices persist once a picture arrives or the operator switches presets live. The client never writes keys, device identifiers, drafts, audio choices or media to this record. Clearing site data resets the view. When storage is unavailable, view settings last until the page is closed or reloaded.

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

只连接你有权管理的设备。拿到浏览器密钥且能访问网关的人可以操作手机，包括已登录的应用。设备密钥泄露可能导致他人冒充手机、接收输入内容或占用中继。用 `-init-relay` 创建两份独立的明文凭据。`browser.wt-browser` 只给控制端，`device.wt-device` 只给被控端。导入后清除传输副本，原件单独妥善保管。反代模式下，网站私钥留在反代。仅授权反代访问 HTTP 后端，保留原 Host，禁用 `/config` 缓存。网站向浏览器提供远控证书指纹。`transport.key` 仅留在中继，配对身份只用于该设备端的中继连接，切勿导入系统信任库。

[中继模式](docs/relay.zh-CN.md)分段加密，云服务器可读取画面、声音和操作，务必信任中继和网页服务的管理者。网页反代的访问控制不会自动保护 UDP。切勿向公网开放 ADB、无线调试或配对端口。怀疑泄露时按[轮换步骤](docs/relay.zh-CN.md#升级更换密钥和停用)更换对应凭据并重启。反代模式的设备文件须与 `transport.key` 一起更换。服务器失陷时重新生成全部文件。

启动器提示缺少 ADB 时，输入 `INSTALL` 代表同意 Android SDK 许可协议并下载。程序从 Google 获取工具包，先核对固定的 SHA-256 再解压。请保护好个人缓存目录。若系统已有 ADB，程序优先使用它，此下载校验不适用于已有文件。

安卓独立模式会获得 Shizuku 提供的 shell 控制权限。授权前应核对发布的 APK 和[固定的签名证书指纹](#android-release-identity)。切到后台可能仍保持连接。浏览器断开后设备端可以继续待命，如需停止共享请在手机或电脑上结束设备端服务。

本机启动器会提示核对六位数字。请在自己发起连接、网页与启动窗口数字一致时才按回车。输入 N 再回车可拒绝，按 Ctrl+C 停止服务。切回前台时，网页会等设备端确认当前画面再恢复操作。

HTTPS 网页默认在显示第一帧后加密保存连接密钥，下次打开自动连接。能使用这个浏览器配置的人和同源脚本都可以使用该副本。共用设备请在连接前取消“记住密钥并自动连接”。点“忘记密钥”会移除本地副本并关闭自动连接，仍需单独断开当前会话。仅点“断开连接”会保留本地副本。本机 USB 数字确认不会被保存。个人设备可选择“快速连接”，用通行密钥验证替代自动连接。网页在解锁后能读取密钥，服务端仍接受原密钥。清除网站数据会删除本机副本，密码管理器中的通行密钥需单独移除。仅凭通行密钥无法恢复配置。

安卓的 **粘贴配置** 仅在点击时读取剪贴板中的单条文字。粘贴后请清理剪贴板及历史中的副本。可选择将设备密钥及私有 CA 用系统密钥库加密保存，中继地址仍可见。保存或解锁配置时需通过强生物识别或锁屏凭据验证。服务运行期间可自动重连。移除本机副本不会让其他副本失效，吊销访问需更换中继配置并重启服务。

浏览器静音时手机仍可能采集声音。主动发送文字会更新 Android 剪贴板。报告安全问题请使用仓库 Security 页的私密漏洞报告功能。入口不可用时，只公开询问私下联系方式。请勿公开复现细节、密钥、证书、主机信息、手机序列号和真实屏幕内容。
