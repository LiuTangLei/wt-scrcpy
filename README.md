# wt-scrcpy

**English** · [简体中文](README.zh-CN.md) · [Design](docs/design.md) · [Security](SECURITY.md) · [Changes](CHANGELOG.md)

Control your Android phone from Safari or Chrome. A [modified capture server](capture/scrcpy-5.2.patch) based on [scrcpy 5.2](https://github.com/Genymobile/scrcpy/releases/tag/v5.2) captures the screen and optional device audio. WebTransport carries media and input. **No public IP at home is required.** Have the phone connect to your relay on its own, or connect to an always-on computer over USB or [LAN ADB](#lan-adb).

[**Choose a download**](#downloads) · [v0.6.14](https://github.com/LiuTangLei/wt-scrcpy/releases/tag/v0.6.14) · [Android APK](https://github.com/LiuTangLei/wt-scrcpy/releases/download/v0.6.14/wt-scrcpy-v0.6.14-android.apk) · [APK signer](SECURITY.md#android-release-identity) · [Checksums](https://github.com/LiuTangLei/wt-scrcpy/releases/download/v0.6.14/SHA256SUMS)

Each relay handles one Android phone and one operator at a time. Automatic mode prefers hardware codecs. H.265, AV1 and H.264, capture limits up to 120 FPS, AAC playback, multi-touch and an immersive phone interface are supported.

<p align="center">
  <img src="docs/connect.png" width="31%" alt="Choose automatic connection, quality, codec, FPS, audio and full screen">
  <img src="docs/controls.png" width="31%" alt="Full-screen view with the handle, live counters and navigation controls">
  <img src="docs/sheet.png" width="31%" alt="Choose edge-to-edge or safe area, rotate the picture or forget a saved key">
</p>

The mobile preview uses a synthetic video stream. Its counters reflect the demo. [One hand](docs/reach.png) · [Local zoom](docs/zoom.png) · [Desktop view](docs/desktop.png) · [iPhone setup and gestures](#full-screen-on-iphone)

## Choose how to connect

- **On the same computer** with a USB cable. [Open the launcher](#try-a-direct-connection-on-a-computer) and confirm six digits.
- **From anywhere, with a computer at home**. Plug Android into an always-on computer. Use [your own relay](docs/relay.md) for unattended access behind NAT.
- **Without a computer at home**. Use the [APK with Shizuku](docs/relay.md#android-11-or-later-without-a-computer) on Android 11+. After reboot someone must restart sharing on the phone.
- **On a private network or VPN**. [Open the gateway directly](#connect-directly-on-a-private-network) over HTTPS.

The iPhone needs only a browser. **Keep your existing HTTPS site.** [Set up a relay](docs/relay.md) with a domain, IPv4 or IPv6. Your Nginx, Caddy or other web proxy manages the site and certificates. Remote control uses UDP 8443 separately. Only outbound UDP is needed at home during a relay session. Both encrypted connections end at the relay, so trust the site and relay operators with screen, audio and controls.

## Downloads

| System | Download | Start |
| --- | --- | --- |
| Windows | [Intel / AMD x64](https://github.com/LiuTangLei/wt-scrcpy/releases/download/v0.6.14/wt-scrcpy-v0.6.14-windows-amd64.zip) · [ARM64](https://github.com/LiuTangLei/wt-scrcpy/releases/download/v0.6.14/wt-scrcpy-v0.6.14-windows-arm64.zip) | `Start.cmd` |
| macOS | [Apple silicon](https://github.com/LiuTangLei/wt-scrcpy/releases/download/v0.6.14/wt-scrcpy-v0.6.14-darwin-arm64.zip) · [Intel](https://github.com/LiuTangLei/wt-scrcpy/releases/download/v0.6.14/wt-scrcpy-v0.6.14-darwin-amd64.zip) | `Start.command` |
| Linux | [Intel / AMD x64](https://github.com/LiuTangLei/wt-scrcpy/releases/download/v0.6.14/wt-scrcpy-v0.6.14-linux-amd64.zip) · [ARM64](https://github.com/LiuTangLei/wt-scrcpy/releases/download/v0.6.14/wt-scrcpy-v0.6.14-linux-arm64.zip) | `./start.sh` |
| Android 11+ | [APK · arm64-v8a / x86_64](https://github.com/LiuTangLei/wt-scrcpy/releases/download/v0.6.14/wt-scrcpy-v0.6.14-android.apk) | Install on the phone being controlled |

Download the ZIP matching the computer or server running wt-scrcpy. Compare the SHA-256 with [SHA256SUMS](https://github.com/LiuTangLei/wt-scrcpy/releases/download/v0.6.14/SHA256SUMS). Windows builds are unsigned and macOS builds are unnotarized. You can [build from source](#build-from-source). Verify the [APK signer](SECURITY.md#android-release-identity) before granting access. The APK is optional for USB, where it provides touch, sound and motion tests.

**Upgrading to v0.6.14** improves continuous swipes and video pacing. Update the USB host with its included capture server or install the new standalone APK and any relay you use, then reopen the page. Saved pairing stays in place.

## Try a direct connection on a computer

1. Extract the entire ZIP, keeping `wt-server-v5.2.jar` beside the executable. Enable [USB debugging](https://developer.android.com/tools/adb#Enabling) on your Android device and connect a data cable.
2. Double-click the Windows or macOS launcher above, or run `./start.sh` in a Linux terminal. If prompted for ADB, review the [Android SDK license](https://developer.android.com/studio/terms). If you agree, type `INSTALL` and press Enter (Windows, macOS or Linux x64). Linux ARM64 users should install their distribution’s `adb` package.
3. Unlock Android and authorize this computer. Choose the phone by number if asked. If `device.wt-device` is present, press Enter to keep access local. Choosing **2** shares via the displayed relay.
4. Click **Connect** on the page that opens on this computer. Check the six digits against the launcher. Press Enter in the launcher only if they match, or type `N` and press Enter to decline. **Disconnect** ends control. Ctrl+C stops the gateway.

**ADB setup.** The launcher uses an existing ADB first. `INSTALL` downloads [Google’s Platform Tools](https://developer.android.com/tools/releases/platform-tools) 37.0.3, verifies the ZIP and installs it in the displayed user cache. It leaves your PATH and SDK unchanged. For a manual download, type `D` and press Enter. Extract the `platform-tools` folder beside the executable and press Enter to recheck. `-check` never downloads anything.

The launcher runs `./wt-scrcpy -open`. It listens only on `127.0.0.1` and can pick a free port if 8787 is busy. Open the exact URL in the terminal if needed. The HTTP page pins a temporary WebTransport certificate.

For a noninteractive start, run `./wt-scrcpy -check` and then `./wt-scrcpy`. On Windows use `.\wt-scrcpy.exe`. For multiple devices add `-serial SERIAL` to both commands. The default manual URL is [http://127.0.0.1:8787](http://127.0.0.1:8787). Paste the temporary key printed in the terminal. It changes on restart.

### LAN ADB

The phone can reach the computer over Ethernet or Wi-Fi. The browser and relay setup stays the same. Prefer Android 11+ [wireless debugging](https://developer.android.com/tools/adb#wireless). Run `adb pair IP:PAIRING_PORT`, enter the code locally, then use `adb connect IP:CONNECTION_PORT` for an encrypted connection. The ports differ. Android may require Wi-Fi to stay connected.

**Ethernet only** is possible on a trusted, isolated LAN. Classic [ADB over TCP](https://android.googlesource.com/platform/packages/modules/adb/+/refs/heads/main/docs/dev/adb_wifi.md) is unencrypted and may listen on other interfaces. Avoid shared networks. Never forward the debugging port to the Internet or the relay.

1. Authorize the phone over USB and run `adb -d tcpip 5555`. Switch to the Ethernet adapter and wait for a LAN address.
2. Substitute the phone’s Ethernet IP below. Verify the device in `adb devices -l` and use the same `-serial` for both commands. For a relay, replace `-open` with `-connect device.wt-device`.

```sh
adb connect 192.168.1.50:5555
adb devices -l
./wt-scrcpy -serial 192.168.1.50:5555 -check
./wt-scrcpy -serial 192.168.1.50:5555 -open
```

You may need USB again after the phone restarts. To stop listening on TCP, run `adb -s 192.168.1.50:5555 usb` while connected. Running `adb disconnect` alone leaves the listener enabled.

## Use Safari on another device

Use a browser that implements [WebTransport](https://www.w3.org/TR/webtransport/) over HTTP/3, [datagram writers](https://developer.mozilla.org/en-US/docs/Web/API/WebTransportDatagramDuplexStream/createWritable), WebCodecs and an OffscreenCanvas in a dedicated worker. Audio also needs AAC decoding and AudioWorklet. Start with [Safari 26.4 or later](https://webkit.org/blog/17862/webkit-features-for-safari-26-4/) or [Chrome 159 or later](https://chromestatus.com/release-notes/159). Capabilities vary with the OS and hardware.

With a [cloud relay](docs/relay.md), check the website address and choose **Import setup** for `browser.wt-browser`. You can also drop the file on the page or paste its contents into the key field. Keep `device.wt-device` on the device side. If the phone is still starting, the authenticated page waits up to 12 seconds for it.

**[Upgrading a 0.4 relay](docs/relay.md#upgrades-rotation-and-shutdown)** — Back up your configuration first. For proxy mode, let your HTTPS server manage the website certificate and import the new device and browser files. For direct HTTPS, pass `-cert` and `-key` explicitly.

### Connect directly on a private network

Your USB computer can serve an iPhone without a separate relay. Choose a trusted HTTPS site on a domain or IP with a matching certificate. Generate the browser key once in the extracted folder. Keep `access.key` private. The command refuses to overwrite it.

```sh
./wt-scrcpy -generate-token access.key
```

**With your own proxy** — Replace `phone.example.com` with the public web address and run this on the USB host.

```sh
./wt-scrcpy -origin phone.example.com -proxy -token-file access.key
```

Use the [proxy examples](docs/relay.md#choose-your-web-proxy) to send the site to `http://127.0.0.1:8787` on the same computer, preserving Host. Allow UDP 8443 to the computer separately. Add `-media media.example.com:9443` to advertise another public endpoint. The local UDP port stays 8443. The proxy keeps the website key.

**With your own certificate** — To serve HTTPS directly, use this startup command instead. This example listens on all interfaces on TCP and UDP 9443. The certificate must cover the address.

```sh
./wt-scrcpy -listen :9443 -origin 192.0.2.10:9443 \
  -cert /path/to/fullchain.pem -key /path/to/private.key \
  -token-file access.key
```

Open the displayed HTTPS site in Safari and paste the key from `access.key`. Restrict access on both IPv4 and IPv6. Keep ADB and the private HTTP backend off the Internet. Read the [security model](SECURITY.md).

### Full screen on iPhone

Small touchscreens default to Ultra, automatic FPS and full screen. In Safari, tap **Share**. Expand the list if needed and choose **Add to Home Screen**. Enable **Open as Web App**, tap **Add**, then launch from the Home Screen and connect. This removes Safari’s address bar. iOS may keep its status bar and home indicator visible. [Apple's illustrated instructions](https://support.apple.com/guide/iphone/iphea86e5236/ios)

On HTTPS, **Remember key and auto-connect** starts checked. Connect once in the browser or Home Screen app you plan to use. After the first picture, the browser saves an encrypted copy and connects automatically on the next visit. Safari and the Home Screen app may need separate first connections. Keep the original setup file.

On shared devices, uncheck this option before connecting. **More → Forget key** removes the local copy and leaves the current session running. Disconnect alone leaves you on the connection page and keeps the copy for next time. To require verification on every visit, set up a passkey in **More → Quick connect** on a supported HTTPS domain. [Key storage and removal](SECURITY.md#saving-a-key-on-a-personal-device).

Tap the handle for controls. Start a swipe on the handle and release to navigate. Gestures that start on the picture go directly to Android.

| Handle gesture | Result |
| --- | --- |
| Swipe inward | Back |
| Swipe diagonally inward and up | Home |
| Swipe diagonally inward and down | Recent apps |
| Slide back to the handle | Cancel the selection |
| Hold | One-handed mode in portrait, local zoom in landscape |
| Drag vertically | Move the handle. Use **More** to switch sides. |

Full screen places the picture at the top center and scales it uniformly until it reaches the available width or height. **To edges** is the default. The picture and toolbar share the visible window height, including space behind the status bar where iOS allows it. Returning to the app refreshes that measurement. If system icons, a camera cutout or the Home indicator obscure part of Android, choose **More → Full screen → Safe area**.

After an upgrade, quit the Home Screen app and reopen it. If an older icon still reserves space at the top, try adding a new icon from Safari. Confirm the new one connects before removing the old one. A Home Screen web app [cannot force the status bar to hide](https://bugs.webkit.org/show_bug.cgi?id=317153#c2). To keep a game in the foreground, consider [Guided Access](https://support.apple.com/111795).

If portrait lock makes a landscape video too small, enable **Turn video to match screen**. This turns the local image and maps touches back to Android without rotating the phone. When a portrait video leaves enough room in landscape, the controls and status move into the empty margins.

## Controls

| Action | Gesture or shortcut |
| --- | --- |
| Tap, hold, drag, pinch | Use one or more fingers directly on the screen. While dragging, positions travel in datagrams with up to six recent touch samples for loss recovery. If no newer point arrives in 9 ms and the sender is free, the browser repeats the latest point once. Pause for 32 ms with your finger down and the browser confirms the last point once on the reliable input stream. A drag can continue across a resolution change when the picture keeps its shape. A mouse supports click, drag and wheel scrolling. |
| Back, Home, Recents | Toolbar, or Esc / Home / End when the browser passes the key through. Right-click also goes back. |
| Enlarge part of the display | **More → Zoom in**. Drag the frame on the small map to pan. Tap the scale for 2×, 3× or 1.5×. A pinch on the picture still goes to Android. Tap the handle to bring the map back. |
| Paste from a computer | With focus on the picture press ⌘/Ctrl + V. Review the draft, then choose **Send**. |
| Send text | Focus an Android field, tap **Type**, enter text and tap **Send** or use ⌘/Ctrl + Enter. Sending replaces the Android clipboard and pastes. Closing the bar or reconnecting clears the draft. |
| Read small text while typing | Tap the Android input field before opening **Type**. If the keyboard shrinks the picture, tap the magnifier to fill the width around your last touch. Move the side slider to see other rows. Tap the magnifier again to fit the picture. |
| Reach the top with one thumb | Hold the side handle in portrait full screen to bring the image down to that side. Tap the empty area or hold again to restore. |
| Adjust a live session | **More → Quality** shows the current resolution and long-edge limit. Changing presets keeps control and audio connected. Under network or encoder pressure, higher settings take effect gradually as delivery stabilizes. Changing the codec or FPS limit restarts capture and retains full screen and mute settings. |
| Backspace and Enter | The buttons below the input send these keys to Android. Esc closes the input bar. A hardware keyboard also supports arrows and printable ASCII. |
| Rotate Android, open notifications, change volume or power | Open **More**. Tap outside or drag down on the title to dismiss. |
| Move keyboard focus | Tab and Shift+Tab navigate the browser controls. Use Enter or Space to open the handle in full screen. |
| Hide controls | Tap the handle or interact with the picture. |
| End a session | Use **More → Disconnect** or the header button outside full screen. An interrupted gesture or a lost connection cancels the touch on Android to avoid committing a tap. The same page can reconnect twice, keeping the sound and display choices. When the browser reports it is offline, automatic retries wait up to 20 seconds for the network. You can cancel at any time. |
| Inspect playback | Tap the device name, FPS or immersive status bar for first-frame time, codecs, frame counters, both relay legs, audio buffering and interruptions. |
| Switch language | Choose English or 中文 before connecting. `?lang=en` and `?lang=zh` also work. |

After a successful connection, this browser remembers video choices and whether to start in full screen. The side handle, rotation and safe-area settings also stay on this browser. The browser keeps the key separate from display preferences. Drafts stay in memory. When the browser reports that the page is hidden, the host keeps sending video for 1.5 seconds to cover brief app switches, then pauses video uploads. Android capture and any enabled audio continue while the session is active. Touch resumes once the device confirms the picture is current.

**Android screen timeout**. A visible live page keeps Android awake even when you are just reading. Hiding the page or disconnecting lets the normal timeout take effect. To switch the screen off immediately, use More → Power. Returning after a long absence can wake the display. Android still handles unlocking.

**If video stalls briefly**, you can keep typing or adjust local settings. More and Video settings stay open with your selections intact. Wait for the fresh picture before controlling Android, sending text or applying video changes. An expired paste leaves the draft in place so you can decide whether to try again. The browser clears unchanged text after the host writes the command to scrcpy. Check the picture to see if the Android app accepted it.

**Audio** is opt-in. It forwards Android output to the browser as stereo AAC at 48 kHz. On [Android 11](https://github.com/Genymobile/scrcpy/blob/v5.2/doc/audio.md) unlock the phone before connecting. Earlier releases lack audio capture. Some apps restrict capture and the phone may stop playing locally. The mute button affects browser playback. Disconnect and reconnect with Audio off to stop capture. Microphone input is outside this release.

For single-packet loss protection, each audio datagram repeats the preceding frame when it fits. Allow about 0.26 Mbit/s for sound on each network leg plus transport overhead. The on-screen Mbps counter covers video only.

## Tune responsiveness

| Preset | Maximum long edge | 60 FPS target | 120 FPS target |
| --- | ---: | ---: | ---: |
| Fast | 1024 px | 2 Mbps | 3 Mbps |
| Balanced | 1600 px | 4 Mbps | 6 Mbps |
| Ultra (default) | 3200 px | 20 Mbps | 30 Mbps |

**Ultra** requests the phone’s native resolution up to a 3200 px long edge. A 1080 × 2400 display can stream at 1080 × 2400. Smaller displays stay at their original size. Check **FPS → Video** for the dimensions in use. On a metered connection, **Balanced** or **Fast** can save data.

Since v0.6.0, the default is **Ultra**. The browser remembers any preset you select. Updating to v0.6.14 keeps your preset, key, codec, frame rate and full screen preferences.

Use **Auto** to pick a codec. Both video menus flag formats the browser cannot decode before you connect. The actual size and Android encoder are checked during connection. The gateway ranks encoders reported by Android and the browser's supported codecs. On Android 10 and later, a hardware encoder gets priority when its [performance points](https://developer.android.com/media/optimize/performance/codec) cover the requested size and FPS. When hardware paths are tied, Ultra prefers AV1 if the browser accepts a hardware preference and reports smooth, power-efficient decoding. Other ties favor HEVC, then AV1, then AVC. If Android only offers software encoders, AVC usually costs less CPU. You can explicitly select a codec.

Before the first picture, Auto can try another mutually supported format if Android fails to start the selected encoder or the browser cannot decode its output. Each format gets one attempt. A manual choice stays fixed. The session shows the active format and includes the time spent on failed attempts in the first-frame reading.

At 120 FPS, **Fast** caps software H.265 at 512 pixels and software AV1 at 640 pixels on the long edge to keep the encoder queue short. Try H.264 for more pixels on these phones, or use Balanced for small text.

**Tap FPS to check video pacing.** The ≈ FPS badge estimates how often the page refreshes with a newly drawn frame. Two draws before the same refresh count once. Evenly spaced 60 FPS frames are about 16.7 ms apart. P95 is the gap that 95% of updates stay within. The maximum exposes occasional long pauses. The page cannot measure physical scanout or detect duplicate content in the source.

Automatic FPS requests 120 only when Android reports a hardware encoder and the browser accepts a hardware preference or reports smooth, power-efficient playback. Otherwise it requests 60. [WebCodecs hardware preferences](https://www.w3.org/TR/webcodecs/#hardware-acceleration) are hints. A 120 FPS setting caps the requested rate. Actual output depends on motion, capture, encoding, network capacity, decoding, refresh rate and power settings.

If scrolling feels uneven, scroll for a few seconds and open **FPS → Motion**. When you request 120 FPS and both capture and drawing stay near 60 FPS, check Android’s refresh rate, Battery Saver and any app frame limit. If capture is faster than drawing, compare **In / Decode / Draw** and **Refresh estimate** and try Balanced or Fast. A static phone produces fewer frames. Control RTT measures a round trip to the device host. Relayed sessions also show each leg. Physical touch-to-display latency includes capture, encoding, decoding and display time. See [design and limitations](docs/design.md).

When the requested limit covers every supported display mode, the capture server avoids applying a second frame limiter at the encoder. The phone keeps its own refresh and power settings. For 120 FPS, enable high refresh on Android and check that the app produces 120 frames per second.

On Android 10 or later, the 120 FPS setting can request extra processing capacity from an H.265 hardware encoder that supports it at the current resolution. This may use more power. The browser schedules early video frames against recent page refreshes and holds at most one. Touch bypasses the wait. The FPS counter estimates how often the page gets a new picture. Only the display can determine when a pixel actually changes.

Start the **USB host** with `-session-stats` to print one [local summary](docs/design.md#usb-session-summary) when mirroring ends. Compare capture, reception and drawing during consecutive movement (`drag`) against the broader `active_fps` window that also includes holds and flings. Check received bitrate by preset, adjustment triggers, size changes and the last session state. No screen contents, coordinates, input text or keys are included.

### Keep motion smooth

Presses, lifts and text share a reliable input stream. Losing a heartbeat no longer makes a tap wait for its retransmission. About 18 ms after a press or lift, the client sends one extra copy by datagram. It can fill only the next gap in the command sequence. A delayed original cannot trigger it again. Motion and delivery feedback use datagrams. While a finger is down, the browser confirms it every 50 ms. After 400 ms without a valid confirmation, the host cancels the gesture. You can [measure input during a short outage](CONTRIBUTING.md#measure-input-during-packet-loss) and check the final drag position locally.

The table shows target ceilings. Starting in **Ultra** or switching to it uses an initial budget of up to 6 Mbps at the requested resolution. With enough measured headroom, Ultra can take its first step up after 500 ms of stable delivery. On a clear link the target can rise to 20 Mbps at 60 FPS or 30 Mbps at 120 FPS. The media worker receives, decodes and draws independently of the page controls. During motion it sends delivery counters up to 20 times a second. On either relay leg, rising QUIC round-trip times or a shrinking send window after loss can trigger an earlier response. If the network falls behind, wt-scrcpy asks the Android encoder for fewer bits first. Sustained pressure can reduce the long edge after you lift your fingers. The selected FPS limit stays in place. As the link clears, the browser measures payload delivery over three consecutive windows. For 750 ms after you lift your finger or scroll, bitrate can rise while increases in capture size wait. With sufficient bandwidth, Ultra can skip intermediate sizes and return to native resolution. Both frame rates can drop to a video target of 550 kbps on a very slow link. Text may look softer at that rate. The actual stream can exceed a target or fall short of the selected size.

With **Ultra at 120 FPS**, a swipe can double the rate of a 60 FPS source before the encoder adapts. The host forwards the touch immediately. If recent frames would fill the link at the higher rate, it can briefly reduce the bitrate while keeping the same resolution. Quality can start recovering after 200 ms of the reservation. Another reservation requires evidence that the source sped up.

The browser reports the first complete frame before decoding. A slow transfer can reduce the initial bitrate. If the path is very narrow and even repeated still frames remain large, the host can reduce resolution before the first swipe.

During repeated swipes, **Ultra** compares actual encoder output with the bitrate target. Some hardware encoders keep sending several Mbps even at a low target. If this creates a backlog, the host can reduce the capture size during a pause. Swiping can resume at the same FPS limit. Full detail returns as the link allows.

After a fast scroll, **Ultra** keeps the last decoded picture. A forced key frame can blur small type and delay the next gesture. **Fast** and **Balanced** can still request one fresh key frame when Android repeats the last picture and the link can carry it. If the encoder had to drop resolution, you can keep reading. Once the cooldown ends and delivery is healthy, the host can restore detail one step at a time even on a still page. The browser waits for 2.5 seconds without touch, keyboard or toolbar input before requesting this change.

If frames wait too long for the encoder, even a fast network can feel slow. **Est. capture queue** measures extra waiting since a recent low point. Persistent delays can reduce resolution independently of network speed. At the lowest setting (512 px), supported software encoders keep only the newest waiting image. Small text may soften. Switch to **Auto** to give hardware encoders priority.

1. Tap the FPS readout and choose **Motion**. Compare source, received, decoded and drawn FPS while scrolling. The chart retains up to 30 one-second samples. **Link** shows round trips and the estimated time from an encoded frame at the host to canvas.
2. To measure the input path, open **Touch response test** in the Android APK. This screen also works with a USB gateway without starting Shizuku. Choose **More → Touch test** in the browser, then tap the center ten times. If the host discards an expired tap, the test will ask you to tap again without losing previous samples. Each bar shows how long the event waited in the browser, the time from handling it to drawing in the worker and the interval until the page can read the new color. It excludes touchscreen hardware and physical display refresh.
3. In the browser choose **FPS → Motion → Test 30 s**. Your first touch or scroll on the remote screen starts the clock. Use any app, or use that first tap to start the **30-second motion test** in the Android APK. The timer lets touches pass through. Keep the page in the foreground.
4. Tap **View results** when the timer finishes. After the button disappears, the result remains in **FPS → Motion**. Tap **Longest gap** or drag across the graph. Blue ticks show when the browser learned of a quality change. Select one to see the most recent trigger in that interval. Orange marks show samples with draw gaps over 100 ms. Compare the spacing of the same two frames at the device host, on arrival and at draw time. The numbers do not add up to total latency. For example, a gap of 8 ms at the host, 110 ms on arrival and 113 ms at draw time suggests checking the network. Idle screens can also produce long gaps.
5. Choose **Averages** for the full run. **Go live** and **Show test** switch between views. With audio on, you can see the number and length of interruptions. Before changing settings or disconnecting, use **Export metrics** to save a local JSON report. It includes the frame intervals, audio discard and recovery counts per sample, and reasons for discards over the session. A discard may have no audible effect. The file excludes frames, keys, hostnames and device names.

You can also [measure the browser pipeline without a phone](CONTRIBUTING.md#measure-the-video-path) using a generated H.264, H.265 or AV1 sequence and AAC audio. The report separates decoding, drawing and refresh callbacks. The [bandwidth and packet loss tests](CONTRIBUTING.md#measure-a-bandwidth-drop) show how long the picture stalls and how the encoder budget recovers.

## Troubleshooting

| Symptom | First check |
| --- | --- |
| No device, unauthorized or offline | Unlock Android, authorize USB debugging, run `-check` and, if ADB is on PATH, check `adb devices`. |
| ADB shows `no permissions` on Linux, or Windows cannot see the phone | On Linux check your group's USB access and the device's udev rules. On Windows check the manufacturer's ADB driver. [Android USB setup](https://developer.android.com/studio/run/device) |
| macOS blocks the unsigned launcher | Verify your download and read [Apple's guidance](https://support.apple.com/guide/mac-help/open-a-mac-app-from-an-unknown-developer-mh40616/mac). You can also build the project locally. |
| Relay reached, phone offline | Check the app or USB host for a DNS error, UDP port or another device already attached. See [relay troubleshooting](docs/relay.md#4-connect-from-iphone). |
| Page opens, connection fails | Open **Guide → Run test** before entering the key. Check the site address, certificate and displayed UDP host and port. Preserve Host and never cache `/config` at the proxy. |
| Device busy | Disconnect the other session. Each gateway accepts one active operator. |
| Unsupported codec or a black screen | Try Auto or H.264 with Fast. Protected Android surfaces may stay black. |
| No sound | Enable Audio first and unlock Android. Tap FPS for the last five seconds of signal. If quiet, try **Touch response test → Play test sound** in the APK. If a signal arrived, check browser playback, volume and Bluetooth output. |
| Server checksum mismatch | Replace the file from the matching release or pass `-server PATH` to a verified copy. |

## Build from source

Use the Go version in [go.mod](go.mod). To build the capture server for USB or the APK, install Python 3.9+, Git, JDK 21 and the [Android SDK](docs/android.md#build) with platform 37.0 and build tools 37.0.0. Set `ANDROID_HOME`. The relay alone needs only Go. The same executable runs the USB gateway and cloud relay. The web client is embedded and needs no JavaScript build step. For the APK, see [Android builds](docs/android.md).

```sh
python3 scripts/build_server.py
go build -trimpath -o wt-scrcpy .
./wt-scrcpy -version
./wt-scrcpy -check
```

USB modes verify the server's SHA-256. Keep the matching JAR next to the executable. The build script verifies the upstream source archive, applies the patch and verifies the result. For an offline build, pass `--source /path/to/scrcpy-5.2.tar.gz` to the script. The offline `-check` validates local configuration, ADB selection and server file in USB modes, or the origin, certificate and two keys on a relay. The first connection exercises the actual encoder and network.

See [contributing](CONTRIBUTING.md) for browser and gateway tests and [release instructions](docs/releasing.md) for checksums and packaging.

## License

[Apache-2.0](LICENSE). wt-scrcpy is independent and has no official affiliation with Genymobile. Thanks to the [scrcpy](https://github.com/Genymobile/scrcpy), [quic-go](https://github.com/quic-go/quic-go) and [webtransport-go](https://github.com/quic-go/webtransport-go) contributors. See [NOTICE](NOTICE) and [scrcpy's license](licenses/scrcpy.txt).
