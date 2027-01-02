# Remote access without a public IP at home

[Back to the guide](../README.md) · [简体中文](relay.zh-CN.md) · [Security](../SECURITY.md)

The Android app or a USB computer connects out over UDP, even behind CGNAT. No inbound ports are needed at home. One relay serves one phone and one operator at a time. It forwards compressed data and needs neither a GPU nor ADB.

**Bring your own HTTPS site.** Keep its certificate and key in Nginx, Caddy or another reverse proxy. wt-scrcpy serves the web client on a private HTTP listener and accepts WebTransport separately.

```text
Browser ── HTTPS ──→ your proxy ── HTTP ──→ 127.0.0.1:8787
   └──── WebTransport / UDP 8443 ────→ wt-scrcpy relay
Android or USB host ── WebTransport / UDP 8443 ──┘
```

Both WebTransport connections are encrypted. **The relay can read video, audio and input.** Trust both the relay and the site operator. A website login cannot replace the control keys. Keep debugging, pairing and ADB ports private.

## 1. Connect your HTTPS site

Use a dedicated site in place of `phone.example.com`. You can use a domain, an IPv4 address such as `192.0.2.10:9443` or an IPv6 address such as `[2001:db8::10]`. The example IPs are placeholders. The browser must trust the site's certificate for that exact name or IP. If you use a private CA, manage browser trust separately. Your UDP address can differ from the site.

### Install the relay

For a first installation on a Linux host running [systemd 247+](https://www.freedesktop.org/software/systemd/man/latest/systemd.exec.html#LoadCredential=), verify and extract the [Linux ZIP](../README.md#downloads) for your architecture. Run this command inside it.

```sh
sudo sh deploy/install-relay.sh phone.example.com
```

The script installs `wt-scrcpy.service`, creates the private files and enables startup at boot. It leaves your site, certificates and firewall alone and refuses to overwrite an existing installation. [Upgrade an existing relay](#upgrades-rotation-and-shutdown) · [Manual and Docker alternatives](#alternatives-to-the-installer)

| Public entry | Destination |
| --- | --- |
| `https://phone.example.com` | Proxy the entire site to `http://127.0.0.1:8787`, preserving the public Host and port |
| UDP 8443 on `phone.example.com` | Relay UDP 8443 directly or through a layer 4 UDP forwarder |
| TCP 8787 | Private backend for the web proxy only. Keep it off the public Internet |

### Choose your web proxy

**Caddy** — Merge [this site](../deploy/Caddyfile) into your Caddyfile. Add just the `reverse_proxy` line to an existing site. Caddy's settings determine how it obtains the website certificate.

```caddyfile
phone.example.com {
    reverse_proxy 127.0.0.1:8787
}
```

**Nginx** — Include [this location](../deploy/nginx-https.conf) in the corresponding HTTPS `server`. `$http_host` preserves a non-default web port.

```nginx
location / {
    proxy_pass http://127.0.0.1:8787;
    proxy_set_header Host $http_host;
    proxy_cache off;
}
```

**Other proxies** — Preserve the root path and original Host. Send `/`, `/config`, `/ui/`, icons and manifests to the same instance. Do not cache, rewrite or redirect `/config`. When the proxy runs on another host, use an isolated secure network and allow only the proxy to reach the HTTP backend. Validate and reload your proxy as usual. Website renewals require no wt-scrcpy restart.

### Route UDP separately

Both clients need outbound access to the advertised UDP address. Check cloud ingress rules, host firewalls, DNS and available IPv4/IPv6 routes. **An HTTP-only proxy, CDN or TCP tunnel can carry the page alone.** The default uses direct UDP 8443, leaving UDP 443 available for your site's HTTP/3.

For a separate media address or port, supply a second argument at installation. Pick one of these examples in place of `phone.example.com` in the install command.

| Installer arguments | Public routing |
| --- | --- |
| `phone.example.com :9443` | Web on 443, UDP 9443 forwarded to relay UDP 8443 |
| `phone.example.com media.example.com:8443` | Keep the website, point the media DNS record directly at the UDP endpoint |
| `192.0.2.10:9443 :443` | Web on the IP at 9443, UDP 443 forwarded to relay UDP 8443 if the port is free |
| `phone.example.com '[2001:db8::20]:8443'` | Website on a domain, media on a specific IPv6 address reachable by both peers |

The second argument only changes the advertised endpoint. A host without a port means 443. To change the local listener, see [manual setup](#manual-process). If using [Nginx stream for UDP](../deploy/nginx-stream.conf), prefer a separate process. Reloading a shared Nginx instance can discard live UDP mappings and force a reconnect.

## 2. Check connectivity before transferring keys

Open `https://phone.example.com` from the intended iPhone. Choose **Guide → Run test**. No key or online Android device is required. Check the web configuration first, then the displayed UDP host, port and handshake.

| Symptom | First check |
| --- | --- |
| HTTPS warning or unreachable site | Site address, certificate name or IP and browser trust in the full chain |
| HTTP 421 | Preserve the public Host with its non-default port and match the address used at setup |
| Configuration fails | `curl --fail https://phone.example.com/config` should return the current `endpoint`, `"relay":true` and a `pins` array in proxy mode. Check routing, caches and redirects |
| Page works, handshake fails | Check the actual UDP destination, forwarding, IPv4/IPv6 routing and clock settings. A TCP test cannot establish UDP reachability |
| Handshake works, device offline | Read the device status and `sudo journalctl -u wt-scrcpy.service -f`. Check outbound UDP from home |

Send only the first two files over a secure channel to their respective recipients. Both are plaintext credentials. Remove extra copies from downloads, shared folders and the clipboard. Keep the files out of web roots, URLs, logs and screenshots.

| On the server | Recipient | Purpose |
| --- | --- | --- |
| `/etc/wt-scrcpy/browser.wt-browser` | Operator's iPhone or other browser | Confirms the site and grants viewing, listening and control |
| `/etc/wt-scrcpy/device.wt-device` | USB computer or Android app | Connects the device using the site, UDP endpoint, device key and relay identity |
| `/etc/wt-scrcpy/transport.key` | **Relay only** | Authenticates WebTransport independently of the website key |

### Download a file without signing in as root

If you use SFTP with a regular account, sign in to the server with the same account over SSH. In the extracted Linux ZIP, run **one** of these commands. The script asks `sudo` to read the selected file.

| Download for | Command |
| --- | --- |
| Browser | `sh deploy/transfer.sh browser` |
| USB computer or Android app | `sh deploy/transfer.sh device` |

Leave the terminal open. In your SFTP client download the file from the displayed path in your home directory. Press Enter in the terminal to remove the temporary copy. Repeat for the other device. If the server crashes, check your home directory for leftover `wt-transfer.*` folders. Keep the service files under `/etc/wt-scrcpy` private.

## 3. Choose one device host at home

### USB computer for unattended operation

Enable USB debugging on Android, connect a data cable and authorize this computer. Extract [the computer's ZIP](../README.md#downloads), put `device.wt-device` beside the executable and start the launcher. Check the endpoint and select **2**. Enter alone keeps access local. If ADB is missing, follow the [launcher instructions](../README.md#try-a-direct-connection-on-a-computer) to install it. Keep the computer awake and look for **Online**.

Alternatively run these commands in the extracted folder. On Windows use `.\wt-scrcpy.exe`. For multiple devices append `-serial SERIAL` to both.

```sh
./wt-scrcpy -connect device.wt-device -check
./wt-scrcpy -connect device.wt-device
```

The first command checks the file, ADB authorization and JAR integrity offline. The second connects and retries transient failures. Correct invalid certificates or credentials before restarting. Press Ctrl+C to stop sharing.

### Android 11 or later without a computer

1. Install the [APK](https://github.com/LiuTangLei/wt-scrcpy/releases/download/v0.6.13/wt-scrcpy-v0.6.13-android.apk) on a 64-bit ARM or x86 device and verify its [signer](../SECURITY.md#android-release-identity). Follow [Shizuku's guide](https://shizuku.rikka.app/guide/setup/) to pair and start it with wireless debugging. The app requires Android shell privileges and refuses root mode.
2. Open [wt-scrcpy](android.png) and authorize it. Choose **Import setup** and select `device.wt-device`, or copy the entire file and tap **Paste setup**. Clear the clipboard copy and verify the website and media addresses. Proxy setups require the full file to authenticate the relay.
3. Allow notifications and tap **Start connection**. On a personal phone you can enable local encryption. Android Keystore protects the device key and relay identity or private CA. The address remains visible. Saving and unlocking require a strong biometric or device credential. Use **Remove** to delete the copy.
4. Capture starts only after an operator authenticates. Stop from the app or notification to take the phone offline. Removing the app from Recents also stops sharing. After a reboot, start Shizuku and sharing again. Check sleep, lock, network changes and battery restrictions before leaving the phone.

## 4. Connect from iPhone

Once online, the Android app and desktop launcher show the web address to open. Check it against the address in `browser.wt-browser`. With the default setup, open `https://phone.example.com` in Safari. The `:8443` in the device setup is for WebTransport only.

For a standalone window, [add it to the Home Screen](../README.md#full-screen-on-iphone) and launch it there. Choose **Import setup** and select `browser.wt-browser` or paste the whole file into the key field. If **Recents** is empty on iPhone, tap **Browse** and open the folder where you saved the file. You can drop the file on desktop or enter just the browser key. The defaults are **Ultra** quality and **Auto** codec. Enable audio if wanted.

Tap the handle, then the FPS readout to see both round trips, codecs and sound. On HTTPS, the browser remembers the key and connects on the next visit by default. Uncheck this option on a shared device. **More → Forget key** deletes the local copy. Where available, **More → Quick connect** replaces auto-connect with passkey verification. The Home Screen app and browser may have separate storage. Keep the original file for use after clearing site data. See [security](../SECURITY.md#saving-a-key-on-a-personal-device).

Disconnecting the browser leaves the device available. If the page says **Waiting for the phone**, you have about 12 seconds to start the device host. If it stays offline, check the status on Android or the computer. On Android you can tap **Retry now** after fixing connectivity.

| Device status | Next check |
| --- | --- |
| Cannot resolve relay name | Check the domain in `device.wt-device` and DNS on the home network. |
| Cannot reach the relay | Check outbound UDP at home and inbound UDP at the server. By default the device uses UDP 8443 even when the web page uses 443. |
| Relay already in use | Stop the other device host first. A broken connection may take a few seconds to expire. |
| Certificate or key rejected | Check the complete device setup, relay identity and system clocks. Stop and reconnect with the corrected setup. |

## Alternatives to the installer

### Manual process

Run as an ordinary account. Initialize the directory once. `-check` validates the local files and settings offline. The server reads the deployment mode and advertised addresses from the directory.

```sh
./wt-scrcpy -init-relay ./relay -origin phone.example.com -proxy
./wt-scrcpy -relay ./relay -check
./wt-scrcpy -relay ./relay
```

The web backend defaults to `127.0.0.1:8787` and UDP to `:8443`. You can choose the local listeners independently. This example forwards public UDP port 9443 on `media.example.com` to UDP 9001 and puts the web backend on TCP 9000 for the local proxy.

```sh
./wt-scrcpy -init-relay ./custom -origin phone.example.com -proxy -media media.example.com:9443
./wt-scrcpy -relay ./custom -listen 127.0.0.1:9000 -udp-listen :9001
```

### Serve HTTPS directly

To run without a proxy, supply your own certificate chain and private key explicitly. Both peers must trust it. The example listens on TCP and UDP 9443 with a certificate for this IP. A domain works too. Keep site keys out of proxy-mode setup directories.

```sh
./wt-scrcpy -init-relay ./direct -origin 192.0.2.10:9443
./wt-scrcpy -relay ./direct -listen :9443 -cert fullchain.pem -key privkey.pem
```

In this mode the website and media use the same host. Add `-media :PORT` at initialization for a different media port. For a private CA, the desktop device can use `-ca-file ca.pem` and the Android app can import the CA. Configure browser trust separately. Manage renewal yourself and restart the direct service after replacing the files.

### Docker Compose

Use the Linux ZIP for your Docker host architecture. Run the HTTPS proxy on the host. The container reads only the three relay files. The example assumes standard Linux Docker and a host group 65532 dedicated to this service. Adjust permissions for rootless containers or user mappings.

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

Follow step 1 for HTTPS and UDP. The container listens on all internal interfaces for HTTP, published only on `127.0.0.1:8787` on the host. Keep untrusted containers off this network.

## Upgrades, rotation and shutdown

- **From 0.6.0** — The touch packet format changed. End the current session and update the relay along with the Android APK or the USB executable and its JAR. Keep the configuration and keys. Reload the page or quit and reopen the Home Screen app.
- **Move from 0.4 to proxy mode** — Back up the service definition and private directory. Run `-init-relay … -proxy` in a fresh private directory with your public endpoints and validate it with `-relay … -check`. If the previous relay owned 443 or handled issuance, schedule the handover of the site and certificate renewal to your HTTPS provider. Stop the previous unit and keep the certificates and backups. Install the new binary, [service unit](../deploy/wt-scrcpy.service) and all three files together. Run `sudo systemctl daemon-reload` and `sudo systemctl enable --now wt-scrcpy.service`. Switch the proxy upstream to HTTP. Upgrade the APK or desktop host with its JAR and reimport both setups. The installer is for new deployments only.
- **Continue with direct TLS** — Specify `-cert` and `-key` explicitly as above. Existing direct setup files with unchanged addresses and keys remain valid. Upgrade both ends and reopen the browser or Home Screen app.
- **Upgrading from 0.3** — Generate the device and browser files together with `-init-relay`. For proxy mode add `-proxy` and keep `transport.key` on the server. Install the matching release at each end. Use `-connect device.wt-device` on a USB host. Reopen the page or Home Screen app and import the browser file.
- **Website renewal** — Update only the website. In proxy mode the browser gets short-lived WebTransport certificate hashes from the trusted site. The paired device trusts only its relay identity for this connection. No system installation is required. Short-lived leaves rotate automatically. Replace `device.wt-device` and `transport.key` together before the relay identity expires in ten years.
- **Revoke credentials** — Generate fresh files with the same addresses in a new directory. Preserve permissions. To revoke browser access, replace `browser.wt-browser`. When replacing a proxy device setup, rotate `device.wt-device` and `transport.key` together. Restart the service, remove affected local copies and reimport. If the server was compromised, generate a complete new set on a clean system.
- **Shut down** — Use `sudo systemctl disable --now wt-scrcpy.service` or `sudo docker compose -f deploy/compose.yaml down`. Remove only the dedicated proxy rules and close dedicated ports. Secure or destroy private files. Leave certificates used by other sites in place.
