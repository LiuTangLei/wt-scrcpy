# Remote access without a public IP at home

[Back to the guide](../README.md) · [简体中文](relay.zh-CN.md) · [Security](../SECURITY.md)

Use a domain and a public server with UDP connectivity. The Android app or a computer with USB connects out from home, including behind CGNAT. No port forwarding is needed at home. One relay serves one phone and one operator at a time. The relay forwards compressed media and needs no GPU.

**Use a server you trust.** The browser and device each have an encrypted connection to the relay. Its administrator can read video, audio and controls and change the web client. Keep ADB, pairing and debugging ports private.

## 1. Choose one deployment

| Server | Cloud inbound ports | Browser URL | Device endpoint |
| --- | --- | --- | --- |
| [Dedicated 443 with automatic TLS](#dedicated-443-with-automatic-tls) | TCP 443, UDP 443 | `https://phone.example.com` | Same address |
| [Existing Nginx and certificate](#existing-nginx-and-certificate) | TCP 443, UDP 8443 | `https://phone.example.com` | `https://phone.example.com:8443` |

Replace `phone.example.com` with your dedicated lowercase hostname. Point its A record directly at the server. Allow the listed ports in both the cloud security group and host firewall. Check firewall rules for both IPv4 and IPv6. Publish an AAAA record only when the page and WebTransport both work over IPv6. An HTTP-only CDN, login page or TCP tunnel cannot carry or protect WebTransport. Both clients need outbound UDP.

For a first installation on Linux with a running [systemd 247+](https://www.freedesktop.org/software/systemd/man/latest/systemd.exec.html#LoadCredential=), download the [Linux ZIP](../README.md#downloads) matching the server architecture, verify its checksum, extract the entire folder and run the commands inside it. No ADB installation is needed on the server. The script enables startup at boot and refuses to replace an existing installation. See [upgrades](#upgrades-rotation-and-shutdown) for an existing service.

### Dedicated 443 with automatic TLS

Use a server with public TCP and UDP 443 free. Passing `-letsencrypt` accepts the [Let's Encrypt subscriber agreement](https://letsencrypt.org/repository/). Choose a name suitable for public certificate logs.

```sh
sudo sh deploy/install-relay.sh -letsencrypt phone.example.com
```

The `wt-scrcpy-auto.service` unit obtains the first certificate using [TLS-ALPN-01](https://letsencrypt.org/docs/challenge-types/#tls-alpn-01) on TCP 443. Keep it running for automatic renewal. Follow issuance with `sudo journalctl -u wt-scrcpy-auto -f`. Protect the account and certificate keys in `/var/lib/wt-scrcpy/acme`.

### Existing Nginx and certificate

Use [Nginx 1.25.1+ with HTTP/2](https://nginx.org/en/docs/http/ngx_http_v2_module.html). Nginx serves the web client. Both peers use UDP 8443 directly for media and input.

```text
Safari ─ TCP 443 ─► Nginx ─ HTTPS ─► 127.0.0.1:8787
   └─── UDP 8443 ──────────► relay ◄── UDP 8443 ─ Android app or USB host
```

Supply absolute paths to an administrator-controlled certificate chain and private key. The installer links to these files and starts `wt-scrcpy.service`.

```sh
sudo sh deploy/install-relay.sh -nginx phone.example.com \
  /etc/letsencrypt/live/phone.example.com/fullchain.pem \
  /etc/letsencrypt/live/phone.example.com/privkey.pem
```

The script leaves existing sites untouched. Check the hostname, certificate paths and CA bundle path in `/etc/wt-scrcpy/nginx.conf`. Include it once inside the Nginx `http { ... }` block, then test and reload.

```nginx
include /etc/wt-scrcpy/nginx.conf;
```

```sh
sudo nginx -t && sudo systemctl reload nginx
```

Keep TCP 8787 on loopback. After certificate renewal run `sudo systemctl restart wt-scrcpy.service`, then test and reload Nginx. The service reads the credentials on startup. Restarting interrupts active sessions.

## 2. Test the network and distribute the setup files

On the network you plan to use, open `https://phone.example.com`. Choose **Guide → Run test**. This checks the page configuration and WebTransport handshake separately, without an access key or an online phone. You can also check just the HTTP path.

```sh
curl --fail https://phone.example.com/config
```

Expect `"relay":true` and, for Nginx, an `endpoint` of `https://phone.example.com:8443/control`. With dedicated 443 the endpoint omits `:8443`. If the page loads but the handshake fails, check UDP, firewalls, the certificate chain, DNS and the clock. A TCP probe cannot verify UDP.

Each file is a **plaintext credential**. Transfer it privately over an encrypted channel to its intended recipient. Keep the originals secure and remove extra copies from downloads and shared storage. Keep both files and their contents out of web roots, URLs, logs and screenshots.

| On the server | Recipient | Purpose |
| --- | --- | --- |
| `/etc/wt-scrcpy/device.wt-device` | USB computer or Android app | Registers the phone and includes the UDP port |
| `/etc/wt-scrcpy/browser.wt-browser` | Operator's iPhone or other browser | Authorizes viewing, listening and control |

### Download a file without signing in as root

If you use SFTP with a regular account, sign in to the server with the same account over SSH. In the extracted Linux ZIP, run **one** of these commands. The script asks `sudo` to read the selected file.

| Download for | Command |
| --- | --- |
| Browser | `sh deploy/transfer.sh browser` |
| USB computer or Android app | `sh deploy/transfer.sh device` |

Leave the terminal open. In your SFTP client download the file from the displayed path in your home directory. Press Enter in the terminal to remove the temporary copy. Repeat for the other device. If the server crashes, check your home directory for leftover `wt-transfer.*` folders. Keep the service files under `/etc/wt-scrcpy` private.

## 3. Choose one device host at home

### USB computer for unattended operation

Enable USB debugging on Android, connect a data cable and authorize this computer. Extract [the computer's ZIP](../README.md#downloads), put `device.wt-device` beside the executable and start the launcher. Check the domain and select **2**. Enter alone keeps access local. If ADB is missing, follow the [launcher instructions](../README.md#try-a-direct-connection-on-a-computer) to install it. Keep the computer awake and look for **Online**.

Alternatively run these commands in the extracted folder. On Windows use `.\wt-scrcpy.exe`. For multiple devices append `-serial SERIAL` to both.

```sh
./wt-scrcpy -connect device.wt-device -check
./wt-scrcpy -connect device.wt-device
```

The first command checks the file, ADB authorization and JAR integrity offline. The second connects and retries transient failures. Correct invalid certificates or credentials before restarting. Press Ctrl+C to stop sharing.

### Android 11 or later without a computer

1. Install the [APK](https://github.com/LiuTangLei/wt-scrcpy/releases/download/v0.4.0/wt-scrcpy-v0.4.0-android.apk) on a 64-bit ARM or x86 device and verify its [signer](../SECURITY.md#android-release-identity). Follow [Shizuku's guide](https://shizuku.rikka.app/guide/setup/) to pair and start it with wireless debugging. The app requires Android shell privileges and refuses root mode.
2. Open [wt-scrcpy](android.png) and authorize it. Choose **Import setup** and select `device.wt-device`, or copy both lines and tap **Paste setup**. Clear the clipboard copy and verify the host and port. You can also enter the device endpoint and device key. A publicly trusted certificate needs no custom CA.
3. Allow notifications and tap **Start connection**. On a personal phone you can enable local encryption. Android Keystore protects the device key and optional CA. The address remains visible. Saving and unlocking require a strong biometric or device credential. Use **Remove** to delete the copy.
4. Capture starts only after an operator authenticates. Stop from the app or notification to take the phone offline. Removing the app from Recents also stops sharing. After a reboot, start Shizuku and sharing again. Check sleep, lock, network changes and battery restrictions before leaving the phone.

## 4. Connect from iPhone

Once online, the Android app and desktop launcher show the web address to open. Check it against the address in `browser.wt-browser`. With the Nginx example, open `https://phone.example.com` in Safari. The `:8443` in the device setup is for WebTransport only.

For a standalone window, [add it to the Home Screen](../README.md#full-screen-on-iphone) and launch it there. Choose **Import setup** and select `browser.wt-browser` or paste the whole file into the key field. If **Recents** is empty on iPhone, tap **Browse** and open the folder where you saved the file. You can drop the file on desktop or enter just the browser key. Start with **Fast** and **Auto**. Enable audio if wanted.

Tap the handle, then the FPS readout to see both round trips, codecs and sound. On personal devices that offer **More → Quick connect**, a passkey can protect a local copy. The Home Screen app and browser may have separate storage. Keep the original file for use after clearing site data. See [security](../SECURITY.md#saving-a-key-on-a-personal-device).

Disconnecting the browser leaves the device available. If the page says **Waiting for the phone**, you have about 12 seconds to start the device host. If it stays offline, check the status on Android or the computer. On Android you can tap **Retry now** after fixing connectivity.

| Device status | Next check |
| --- | --- |
| Cannot resolve relay name | Check the domain in `device.wt-device` and DNS on the home network. |
| Cannot reach the relay | Check outbound UDP at home and inbound UDP at the server. With Nginx the device uses UDP 8443 even when the web page uses 443. |
| Relay already in use | Stop the other device host first. A broken connection may take a few seconds to expire. |
| Certificate or key rejected | Check the hostname, certificate chain and device file. Stop and reconnect with the corrected setup. |

## Alternatives to the installer

### Manual process

With a trusted certificate, create a new directory using the first command below. This example uses TCP and UDP 443 on one public address. Before the last two commands, install the certificate chain and key as `relay/fullchain.pem` and `relay/privkey.pem`, or pass `-cert PATH -key PATH` to both. Use a restricted account allowed to bind the port.

```sh
./wt-scrcpy -init-relay ./relay -origin https://phone.example.com
./wt-scrcpy -relay ./relay -listen 0.0.0.0:443 -check
./wt-scrcpy -relay ./relay -listen 0.0.0.0:443
```

For automatic certificates, if you accept the agreement above, replace `-listen 0.0.0.0:443` in both commands with `-letsencrypt`. Keep `relay/acme` writable and persistent. The offline `-check` inspects local settings only. It requests no certificate and cannot check public connectivity. For a custom HTTPS port with your own certificate include it in `-origin` and adjust the listening port.

### Docker Compose with Nginx

This is a separate deployment. Use the Linux ZIP matching the host. Keep Nginx on the host. Initialize the split ports and put the certificate chain and private key in this new directory using the names above. Use real files here. Links outside the directory are inaccessible to the container.

```sh
sudo ./wt-scrcpy -init-relay /etc/wt-scrcpy -origin https://phone.example.com -udp-port 8443
```

The following permissions assume regular Linux Docker with group 65532 reserved for this service. The container runs as 65532. Adjust for rootless Docker or user namespace mappings.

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

Follow the Nginx include and network checks above. After replacing the certificate files run `sudo docker compose -f deploy/compose.yaml restart relay`, then test and reload Nginx.

## Upgrades, rotation and shutdown

- **From 0.3**. Back up your configuration. Use `-init-relay` in a new directory to generate both setup files with the intended host and ports. Update the relay binary, service definition, device host, matching JAR and both setup files together. Check the [systemd unit](../deploy/wt-scrcpy.service) and [Nginx example](../deploy/nginx-https.conf) when updating manually. After changing the unit, run `sudo systemctl daemon-reload` and restart the service. Change the device command to `-connect device.wt-device` and reopen the page or Home Screen app.
- **Revoke access**. Generate a new pair in a separate private directory with the same host and ports. Replace the affected role file in the service directory, preserve permissions and restart the relay. Distribute the replacement privately. After a server compromise replace all credentials on a clean host. Remove affected saved copies in the browser or Android app before importing again.
- **Stop permanently**. Use `sudo systemctl disable --now wt-scrcpy-auto.service` or `sudo systemctl disable --now wt-scrcpy.service`. For Compose use `sudo docker compose -f deploy/compose.yaml down`. Remove this site's Nginx include, test and reload, then close ports dedicated to it. Secure or dispose of private files. Keep shared site certificates intact.
