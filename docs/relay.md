# Remote access without a public IP at home

[Back to the guide](../README.md) · [简体中文](relay.zh-CN.md) · [Security](../SECURITY.md)

Use a server you control with a public address and working UDP. The Android app or a computer with a USB cable connects out from home, even behind CGNAT. There is no need for port forwarding or dynamic DNS at home. One relay accepts one device and one operator at a time.

```text
Safari ─── TCP 443 ───► Nginx ─── HTTPS ───► 127.0.0.1:8787 on the relay
       └── UDP 8443 ──► wt-scrcpy relay ◄── UDP 8443 ─── Android app or USB host
```

HTTPS serves the page. Both endpoints initiate WebTransport sessions for video, audio and input. The relay forwards compressed media without a GPU. **The two connections are separately encrypted. The relay can read the screen, audio and controls.** Trust its administrator and protect the host, reverse proxy and keys. Keep ADB, wireless debugging and pairing ports private.

## 1. Choose the public entry points

| Server | Browser address | Device address | Setup |
| --- | --- | --- | --- |
| Existing websites on TCP 443 | `https://phone.example.com` | `https://phone.example.com:8443` | Split ports, described below |
| Dedicated address with TCP and UDP 443 available | `https://phone.example.com` | `https://phone.example.com` | See the final section |

Replace `phone.example.com` throughout. Point its A record directly to the server. The examples bind IPv4. Publish AAAA only when both ports also work over IPv6. Use a full certificate chain for this name trusted by both clients.

Allow **TCP 443 and UDP 8443** in the cloud security group and host firewall. Restrict sources where possible. Keep TCP 8787 on loopback. HTTP reverse proxies, TCP-only tunnels and web login pages do not carry or protect the UDP session. Use DNS without an HTTP-only CDN proxy. Both clients must be able to send outbound UDP. For networks that permit UDP 443 only, see the dedicated option below.

## 2. Configure the relay

Verify `SHA256SUMS` and extract the Linux release for the server architecture. Run the following from that directory with permission to manage a dedicated configuration directory. Install your certificate chain and its private key as `/etc/wt-scrcpy/fullchain.pem` and `/etc/wt-scrcpy/privkey.pem`. Keep the native service files accessible only to the administrator. The relay has no ADB dependency.

```sh
umask 077
install -d -m 700 /etc/wt-scrcpy
./wt-scrcpy -generate-token /etc/wt-scrcpy/browser.key
./wt-scrcpy -generate-token /etc/wt-scrcpy/device.key
```

Give the contents of `browser.key` privately to the operator. Give only `device.key` to the Android app or USB host. They must be different. Keep both out of URLs, command lines, screenshots and repositories. Key generation refuses to overwrite a file.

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

Use the exact lower-case page origin without a path, trailing slash or default `:443`. The `-udp-listen` port is advertised to both clients. Expose that same UDP port publicly. The offline check validates local settings, certificate name and validity dates, and the distinct keys. To configure the Android app in one step, export a private file with just its endpoint and device key.

```sh
run_relay -export-device "$HOME/Android.wt-device"
```

## 3. Start the relay and add Nginx

Choose one service option. For a foreground test you can also invoke `run_relay` with access to the files and use Ctrl+C to stop.

**systemd**. Replace the hostname in the [unit](../deploy/wt-scrcpy.service). A dynamic service user receives the four files through `LoadCredential`.

```sh
install -m 755 wt-scrcpy /usr/local/bin/wt-scrcpy
install -m 644 deploy/wt-scrcpy.service /etc/systemd/system/wt-scrcpy.service
systemctl daemon-reload
systemctl enable --now wt-scrcpy
systemctl status wt-scrcpy --no-pager
```

**Docker Compose**. Run from the extracted Linux directory with Nginx on the host. The [container](../deploy/compose.yaml) runs read-only as UID and GID 65532. Mount only the four files above. Use real files without links outside the mount. Grant read access to a dedicated group, for example `root:65532` with `0750` on the directory and `0640` on the files. Account for any user namespace mapping.

```sh
export WT_HOST=phone.example.com
docker compose -p wt-scrcpy -f deploy/compose.yaml build
docker compose -p wt-scrcpy -f deploy/compose.yaml run --rm --no-deps relay -check
docker compose -p wt-scrcpy -f deploy/compose.yaml up -d
```

**Nginx**. Include the [HTTPS configuration](../deploy/nginx-https.conf) inside `http {}`. Change both `server_name` and `proxy_ssl_name`, check the certificate paths and locate your system CA bundle. Preserve the original Host, upstream SNI and upstream certificate verification. Keep `/config` uncached. Test with `nginx -t`, then reload. Public UDP 8443 goes straight to wt-scrcpy.

```sh
curl --fail --silent --show-error https://phone.example.com/config
```

Look for `"relay":true` and `"endpoint":"https://phone.example.com:8443/control"`. This public response contains no keys and checks only the page path.

Open the page on the network you will use for control. Choose **Guide → Run test** to time the configuration request and the WebTransport handshake to the advertised UDP port. The test uses no key and works with the phone offline. If configuration fails, check the HTTP proxy. If the handshake fails, check UDP, the certificate and the page origin. Finish by connecting both endpoints and exercising input from another network.

## 4. Connect a device from home

### USB computer for unattended use

Install [Android Platform Tools](https://developer.android.com/tools/releases/platform-tools). Enable USB debugging on your phone and authorize the computer. Extract its release ZIP, transfer the device key privately, then run these commands from the extracted directory. On Windows use `.\wt-scrcpy.exe`. Add `-serial SERIAL` to both commands when several devices are available.

```sh
adb devices
./wt-scrcpy -connect https://phone.example.com:8443 -device-key-file device.key -check
./wt-scrcpy -connect https://phone.example.com:8443 -device-key-file device.key
```

Keep the computer awake. The offline check covers configuration, ADB and scrcpy integrity. The second command opens the outbound session. Network failures trigger retries with backoff. Correct invalid certificates and rejected credentials before starting again. Press Ctrl+C to stop.

### Android 11 or later without a computer

<img src="android.png" width="285" alt="Android app authorization, setup import and start controls">

1. Install the verified APK for arm64-v8a or x86_64 on a device you administer. Follow [Shizuku's guide](https://shizuku.rikka.app/guide/setup/) to pair and start Shizuku over wireless debugging. The app accepts a shell-privileged service only. Root mode is refused.
2. Open wt-scrcpy, authorize it and use **Import setup** to select `Android.wt-device`. Check the host and port. Delete transfer copies afterwards. Alternatively enter `phone.example.com:8443` and the device key. Public certificates need no custom CA.
3. Allow notifications, select **Start connection** and wait for **Online and ready**. Return to the Home Screen. Capture begins when a browser authenticates. Use **Stop remote control** in the app or notification to end sharing. Removing the app from Recents also stops sharing.
4. The app keeps credentials in memory. After a reboot, start Shizuku again, provide the setup and reconnect. Power management may interrupt the foreground service. Test sleep, lock and network changes before leaving the phone. Prefer USB if nobody can restart sharing locally.

## 5. Connect from iPhone

Open `https://phone.example.com` in Safari. For a standalone window, add it to the Home Screen first. Enter the **browser key** and start with Fast and Auto. Enable Audio and Full screen as desired. On Android 11, unlock the phone first. Tap the handle, then the status bar to see both round trips, codecs, frame counters and the audio queue. See [gestures and full screen](../README.md#full-screen-on-iphone).

Disconnecting the browser ends capture and leaves the device available. Stop the Android app or USB host to withdraw access. To revoke a key, replace its file and restart the relay, then distribute the new key privately. After certificate renewal, update the full chain and private key, restart the relay and reload Nginx.

## Dedicated port 443 and troubleshooting

- **Single port**. On a dedicated address, include the [layer 4 configuration](../deploy/nginx-stream.conf) in the top-level `stream {}` block. Point both TCP and UDP 443 to `127.0.0.1:8787`, keep `-listen 127.0.0.1:8787` and remove `-udp-listen`. Alternatively bind the relay directly with `-listen 0.0.0.0:443` and grant only the low-port binding permission. Regenerate the device setup for the new endpoint. Avoid conflicting HTTPS and HTTP/3 listeners on that address.
- **The page loads but the session fails**. Check `/config`, DNS, the full certificate chain, time and UDP reachability. With split ports only the device address includes `:8443`. A TCP probe cannot check WebTransport.
- **Offline or busy**. Check that one device is connecting, the previous session has ended, the PC is awake and Android permissions and the notification remain active. After a hard disconnect, allow the old session to time out.
- **Private CA**. The browser must trust it. On the USB host pass `-ca-file ca.pem` or select the private CA in the Android app for this relay. Configure Nginx upstream trust as well. Keep certificate verification enabled.
- **Slow responses**. Choose a relay with low loss and short round trips to both endpoints. Check home upload and server bandwidth. Try Fast at 60 FPS. Control RTT excludes display, encoding and decoding.
- **Bandwidth**. A relay receives one copy of the video and sends one copy. Each sustained 1 Mbps of video adds about 0.45 GB of egress per hour. At 6 Mbps that is 2.7 GB, at 18 Mbps it is 8.1 GB. Add audio, retransmissions and protocol overhead. A static screen often lowers the average bitrate.
