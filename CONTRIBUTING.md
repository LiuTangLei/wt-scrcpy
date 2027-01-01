# Contributing to wt-scrcpy

For security issues follow [SECURITY.md](SECURITY.md). For bugs, include the gateway version, browser and OS versions, Android version, selected quality and codec, actual encoder type and short reproduction steps. Replace private details with synthetic examples. Reports and pull requests in English or Chinese are welcome.

## Development

Use the Go toolchain specified in `go.mod`, Node.js 24 or newer and Python 3.9 or newer. The browser client uses native ES modules. The release binary embeds `web/` at build time, so rebuild after a client change. Only explicitly listed assets are served.

```sh
go mod verify
go mod tidy -diff
go vet ./...
go test -race -timeout 90s ./...
node --test tests/*.test.mjs
go build -trimpath -o wt-scrcpy .
```

Go integration tests use ephemeral loopback sockets and in-memory device transports. They need no phone. With `JAVA_HOME` set to your JDK, `TestAndroidCaptureOptions` also checks every gateway preset against the Java allowlist in the Android app. Android CI runs this check with JDK 21. The Node tests cover capability negotiation, media framing, stale frames, browser scheduling and audio isolation.

The relay tests join a real browser-side WebTransport client to a second outbound client through the loopback relay. See the [relay guide](docs/relay.md) for the HTTP and UDP paths and the [Android build guide](docs/android.md) for the optional APK. For relay reports include whether the ports are shared or split and which endpoint is offline. Omit the domain, identifiers, access keys and setup files.

## Browser tests

Run on macOS or Linux. Install FFmpeg with `ffprobe`, its AAC encoder and the video encoder for the selected test (`libx264`, `libx265` or `libsvtav1`). Build the [capture server](docs/android.md#build) using the SDK, JDK 21 and Git. Install the locked test-only dependencies. These commands assume an empty `dist/` and an Apple silicon Mac. On Linux use `linux-amd64` or `linux-arm64` as appropriate.

```sh
python3 scripts/build_server.py
npm ci --prefix tests/browser --ignore-scripts
tests/browser/node_modules/.bin/playwright-core install --only-shell chromium webkit
python3 scripts/release.py --target darwin-arm64
unzip -q dist/*-darwin-arm64.zip -d local/test
BROWSER=webkit CODEC=h265 LANG_TEST=zh node tests/browser/smoke.mjs local/test/*/wt-scrcpy
ROUTE=proxy IPV6_MEDIA=1 BROWSER=webkit CODEC=h265 LANG_TEST=zh node tests/browser/smoke.mjs local/test/*/wt-scrcpy
ROUTE=proxy BROWSER=chromium CODEC=av1 LANG_TEST=en node tests/browser/smoke.mjs local/test/*/wt-scrcpy
ROUTE=relay BROWSER=webkit LANG_TEST=zh node tests/browser/auto.mjs local/test/*/wt-scrcpy
ROUTE=relay BROWSER=webkit CODEC=h264 node tests/browser/arrival.mjs local/test/*/wt-scrcpy
BROWSER_CHANNEL=chrome CODEC=h264 node tests/browser/passkey.mjs local/test/*/wt-scrcpy
ROUTE=proxy BROWSER=webkit CODEC=h264 node tests/browser/remember.mjs local/test/*/wt-scrcpy
```

On Linux, build and extract the matching Linux archive in place of the macOS archive above. The desktop approval test requires Linux because it substitutes a private `xdg-open` in the child process. With Chrome installed, run the following against the extracted Linux executable.

```sh
BROWSER_CHANNEL=chrome CODEC=h264 node tests/browser/desktop.mjs local/test/*/wt-scrcpy
```

The smoke test streams one-second groups of pictures. A press, release, rotation or sync request starts a fresh group. The touch test pad sends just one frame per color change so a decoder buffering the final frame cannot pass on a later repeat.

Before the first drag, the smoke test checks audio and video together within the 12-second startup window. The 24 FPS fixture must draw at least 144 frames and end with two consecutive samples of at least 18 FPS. In each of those samples the control RTT, latest draw age and longest draw gap must be at most 125 ms. Startup logs include earlier gaps and picture locks. A device restart during startup fails the test. The drag and zoom checks still need two recent frames confirmed by a host probe within 2.8 seconds. A hidden handle can retain its layout box during recovery, so the test also checks that it accepts input before timing a hold. The landscape hit test waits up to 2.8 seconds for a picture lock to clear. The first unblocked layout must pass every size, position and hit check.

Before applying the quality draft, the smoke test requires the encoder to reach the full fast preset within 20 seconds of steady playback. A measured bitrate cut restarts that window. Each sample below the startup thresholds above discounts at most one second, even if the worker stops reporting. The total wait is capped at 40 seconds. The test then checks that the manual upgrade reaches the full detail preset without restarting the device.

Local and CI runs both use headless browsers. The WebKit job uses the macOS 27 arm64 image (`xcode-27`). The smoke test checks page visibility before the first interaction. A headed macOS desktop, iOS display refresh and physical touch latency require separate device tests. For a series of key presses, the test waits up to 900 ms for the device log, then checks the entire sequence for missing, repeated or reordered input. The held movement test discards the first position update and checks the repeated packet, including its original expiry. On failure the test prints write times and event types without payloads.

The browser storage test checks rejected keys, automatic connection on reload, edge taps, rotation, forgetting and key replacement in an isolated browser profile. It also verifies that a second tab gets a busy response and can cancel a wait on reload without displacing the original page. The arrival test starts the device after the operator and checks cancellation. The passkey test uses a Chrome virtual platform authenticator. It covers an interrupted unlock, protected local storage and expired fullscreen activation without interacting with the host credential manager.

The automatic selection test makes the preferred encoder fail before its codec tag, after its stream header and during the actual WebCodecs configuration check. It verifies manual selection, a fast retry, the next supported codec, the explicit FPS request and AAC playback. WebKit uses HEVC and AVC. Chromium uses AV1 and AVC.

Relay tests require OpenSSL. The test harness starts the packaged relay and a second packaged process as the outbound USB host, with separate HTTPS and WebTransport ports. In `ROUTE=relay` both browsers pin the temporary loopback certificate for WebTransport in the test harness. With `ROUTE=proxy` only the test web front end receives that certificate. The production code supplies WebTransport pins and authenticates the device file. The smoke test restarts the relay after the page loads and before authentication. `IPV6_MEDIA=1` places UDP on IPv6 loopback while serving the page on IPv4. For the page itself, Chromium uses a temporary public key pin. WebKit loads the page through a test route that fetches GET requests from this loopback origin with Node HTTPS and the temporary certificate. The local gateway may also log a rejected TLS connection from WebKit during navigation. No system trust settings are changed.

With Chrome 159 or later installed, set `BROWSER=chromium BROWSER_CHANNEL=chrome CODEC=h264`. [Media codec availability](https://playwright.dev/docs/browsers#media-codecs) varies by platform. Use macOS WebKit for HEVC. Linux may require Playwright's documented OS dependencies.

The test starts the unpacked release executable with a synthetic ADB process scoped to that child. FFmpeg generates color frames and a test tone. The harness samples decoded audio without using the speakers. It checks rejection before device access, touch-to-color changes, navigation gestures, explicit Unicode paste, magnification, safe areas, rotated coordinates, changing capture settings, interrupted sessions, mute and disconnect. It never starts the host's real ADB client.

Check text entry in Mobile Safari with the software keyboard open as well. Select an Android field, type a draft, confirm that the phone stays unchanged, tap Send twice with different text, then close the bar. Verify the Android field after each action. Browser emulation alone cannot verify iOS focus or keyboard behavior.

### Test network changes

Use the loopback relay with OpenSSL and Chrome or macOS WebKit. The browser-side scenario also tries a second tab with the same key, drops traffic for 750 ms and checks that a queued tap expires while sound resumes. The device-side scenario sends only one low-delay video frame so that a video write timeout cannot mask a stalled connection.

```sh
BROWSER_CHANNEL=chrome node tests/browser/handoff.mjs local/test/*/wt-scrcpy
BROWSER_CHANNEL=chrome LINK=device node tests/browser/handoff.mjs local/test/*/wt-scrcpy
BROWSER=webkit node tests/browser/handoff.mjs local/test/*/wt-scrcpy
BROWSER=webkit LINK=device node tests/browser/handoff.mjs local/test/*/wt-scrcpy
```

The device-side scenario first delays the browser's heartbeat reader for 1.68 s on a static picture and checks that control stays gated until a fresh confirmation, without restarting capture. Both tests hold a finger down, stop forwarding packets in both directions on one UDP socket, then lift the finger. They check that Android receives one gesture cancellation without a tap, the input lock, automatic reconnection, subsequent touch and audio from the same playback context. Times in the JSON are milliseconds from the cut. The loopback setup leaves the HTTPS page and new UDP sockets reachable. A real network change may also interrupt DNS, TLS or UDP access.

### Measure input during packet loss

Use the [browser test dependencies](#browser-tests) and IPv4 and IPv6 loopback. Run either command with an unpacked release.

```sh
BROWSER_CHANNEL=chrome node tests/browser/control.mjs local/test/*/wt-scrcpy > local/input-chrome.json
BROWSER=webkit node tests/browser/control.mjs local/test/*/wt-scrcpy > local/input-webkit.json
```

A local UDP forwarder adds a nominal 20 ms each way on the browser leg and 12 ms on the device leg. Three conditions run 12 times each. In `normal` the forwarder keeps every packet. The other conditions discard all outgoing browser packets in a 60 ms window around a heartbeat. The measured edge is scheduled about 12 ms after the window closes (`before`) or 12 ms before it closes (`during`). Negative `afterWindowMs` places the browser event within the window. Actual UDP packet transmission can be later. A tap measures press delivery. A hold or drag measures lift delivery. The test checks order, the final drag position and session continuity. Summary statistics include only windows with an observed probe and a pointer event on the intended side of the boundary. The JSON keeps every sample and records timing misses.

`inputMs` runs from the browser pointer handler to the simulated Android control socket, using clocks on the same computer. `toWriterMs` ends when the media worker starts submitting the action to WebTransport. `afterWriteMs` covers the rest of the interval, including transport queueing and synthetic device processing. Values are rounded independently. The measurement excludes capture, display, physical input hardware and any browser scheduling before the handler. If a press or lift and its delayed copy are both lost, the input stream still needs a retransmission. Preserve individual samples when comparing versions.

### Measure the video path

With the same dependencies, including `ffprobe`, the motion test generates 180 moving frames at 448 × 992 and repeats them at 60 or 120 FPS. It streams the selected codec and an AAC test tone through the actual gateway. Start with the extracted binary for your platform. Use different output names so that previous samples stay intact.

```sh
mkdir -p local
BROWSER=webkit CODEC=h265 FPS=120 node tests/browser/motion.mjs local/test/*/wt-scrcpy > local/window_a.json
BROWSER=chromium ROUTE=relay CODEC=av1 FPS=60 node tests/browser/motion.mjs local/test/*/wt-scrcpy > local/window_b.json
BROWSER_CHANNEL=chrome MAIN_BUSY=1 CODEC=h265 FPS=120 node tests/browser/motion.mjs local/test/*/wt-scrcpy > local/window_c.json
```

The 30-second runs also start the in-page motion test, switch between live and saved results and check the downloaded report. The independent benchmark allows two seconds of warmup before sampling for 30 seconds. It prints JSON on stdout and directs gateway logs to stderr. The first two examples exercise different paths. The third samples for 12 seconds while blocking the page thread for 140, 300 and 600 ms at 2, 5 and 8.5 seconds. Check `mainThreadHoldsMs` for the actual schedule. Media work runs in a dedicated worker, but a browser may still delay compositing. For a comparison, change one factor at a time and keep failed runs. Use a browser build with support for your codec. Relay measurements use the same temporary certificates as the browser tests above.

The report separates encoded frames at the host, decoder outputs, canvas draws and animation callbacks with a changed canvas. The last counter is an estimate of visible updates. Low refresh rates can limit that counter even with a fast decoder. Gap statistics include the worst interval. The source is pre-encoded at a fixed size and rate, so the test cannot assess encoder adaptation or touch latency. Use the Android app's motion and touch tests for those paths. Check physical refresh and input latency on real devices as described in [the design note](docs/design.md#validation-boundary).

### Measure a bandwidth drop

Use Chromium with H.264 support, FFmpeg with libx264, OpenSSL and IPv4 and IPv6 loopback. This runs a private datagram forwarder between the test browser and the release relay. It does not need administrator rights or change system network settings.

```sh
BROWSER=chromium BROWSER_CHANNEL=chrome CODEC=h264 node tests/browser/congestion.mjs local/test/*/wt-scrcpy > local/window_d.json
BROWSER_CHANNEL=chrome LINK=uplink node tests/browser/congestion.mjs local/test/*/wt-scrcpy > local/window_e.json
BROWSER_CHANNEL=chrome LINK=uplink SYNC=scheduled node tests/browser/congestion.mjs local/test/*/wt-scrcpy > local/window_f.json
BROWSER_CHANNEL=chrome LINK=delay node tests/browser/congestion.mjs local/test/*/wt-scrcpy > local/window_g.json
BROWSER_CHANNEL=chrome FPS=120 LINK=variable node tests/browser/congestion.mjs local/test/*/wt-scrcpy > local/window_h.json
BROWSER_CHANNEL=chrome FPS=120 LINK=loss node tests/browser/congestion.mjs local/test/*/wt-scrcpy > local/window_i.json
BROWSER_CHANNEL=chrome FPS=120 LINK=loss-uplink node tests/browser/congestion.mjs local/test/*/wt-scrcpy > local/window_j.json
BROWSER_CHANNEL=chrome FPS=120 LINK=narrow node tests/browser/congestion.mjs local/test/*/wt-scrcpy > local/window_k.json
BROWSER_CHANNEL=chrome FPS=120 LINK=recovery node tests/browser/congestion.mjs local/test/*/wt-scrcpy > local/window_l.json
```

The source loops one second of motion at 60 FPS or 120 FPS with AAC. A 120 FPS run starts at 6 Mbit/s, a 60 FPS run at 4 Mbit/s. The synthetic encoder selects the closest pre-encoded rate on each independent picture, with a long edge of 960, 800 or 640 pixels. A key frame comes every quarter second or immediately following a sync request. `SYNC=scheduled` models an encoder that waits for the periodic key frame. Real Android encoders vary in their reaction time and key frame sizes.

Measurement starts at the first full source loop at least two seconds after audio starts. `firstFrame` identifies that boundary in the track list. A 30-second run limits the browser downlink to 14 Mbit/s for 5 seconds, 1.75 Mbit/s for 13 seconds and 14 Mbit/s for 12 seconds. Each direction adds 8 ms of delay. Packets arriving behind more than 110 ms of queued data are dropped. The device leg stays on unrestricted loopback.

`LINK=uplink` moves the bottleneck to the device, with a low rate of 2.4 Mbit/s, 24 ms of delay in each direction and a 90 ms queue. The browser leg stays on loopback. The test holds a finger down through the change and checks that the host changes the bitrate without resizing under the finger. Timer scheduling and codec versions can change the result.

`LINK=variable` tests a second drop during recovery. The downlink starts at 14 Mbit/s. After five seconds the limit falls to 1.75 Mbit/s for seven seconds, returns to 14 Mbit/s for eight seconds, then drops to 1.45 Mbit/s for seven seconds. The last three seconds restore the original capacity.

`LINK=narrow` keeps AAC on as the downlink falls below 1 Mbit/s. It adds 20 ms in each direction and a 110 ms queue. After five seconds at 14 Mbit/s, it allows 1.15 Mbit/s for nine seconds, 0.94 Mbit/s for eleven seconds, then 14 Mbit/s for the last five seconds. Look at the two transitions separately. A usable steady frame rate can hide a freeze when the rate first falls.

`LINK=recovery` changes the downlink in stages. It adds 14 ms per direction and uses a 110 ms queue. After five seconds at 14 Mbit/s, the rate drops to 1.6 Mbit/s for nine seconds, rises to 3 Mbit/s for seven seconds, then returns to 14 Mbit/s for nine seconds. Use `(track.frame - firstFrame) / FPS` to locate the first track back at full quality after 21 s. Compare that time with the longest drawing gap, excess delay and audio interruptions.

`LINK=delay` holds the device connection at 14 Mbit/s. At 5 seconds it adds 32 ms per direction over 250 ms. At 18 seconds it removes the same delay gradually. Compare `limits` and `tracks` to see whether the controller mistakes a longer route for lost capacity.

`LINK=loss` and `LINK=loss-uplink` keep capacity at 14 Mbit/s with a 110 ms queue. They add 20 ms per direction on the browser leg or 24 ms on the device leg, respectively. After five seconds the forwarder discards media-direction UDP packets independently with probability 0.4% for nine seconds, then 1.2% for eleven seconds. The last five seconds have no artificial loss. Each window reports post-queue `attempts` and `randomDrops`. The latter are included in `droppedDatagrams`. A fixed random seed makes the sequence of decisions repeatable. QUIC packetization, feedback and scheduling affect packet counts and timing, so separate runs can lose different frames.

Compare average drawn FPS, P95 and longest draw gap, the number of intervals over 100 ms, and dropped datagrams in each window. Gaps count in the window when drawing resumes. The final draw age also exposes freezes at the end. `excessDelayP95Ms` uses the host frame timestamp and the browser draw time relative to the fastest frame of the run. It excludes capture and physical display time. `limits` reports requested settings from the host and `tracks` lists the synthetic renditions actually sent. `longestAudioGapMs` is the longest underrun reported by the AudioWorklet. `audioExtendedMs` counts short waveform extensions. The harness checks the audio graph through an analyser with a silent sink and never measures physical output. Check the final buffer age for silence that extends to the end of the run.

## Changes

- Keep the direct media path small. Document changes to framing, buffering or negotiation in [the design note](docs/design.md). Add a focused regression test for protocol or lifecycle changes.
- Keep UI strings and accessible names aligned in both languages. Check narrow touch layouts, rotation and the full-screen exit path.
- Do not add network calls, personal identifiers, connection secrets, device screenshots or machine-specific output to public files. Use ignored `local/` for experiments. Review files before adding them to Git and update `scripts/source-files.txt` when paths change. Run `python3 scripts/release.py --check-manifest`.
- For hardware or latency claims, state the test conditions and include failures. Distinguish simulated results from physical devices. The [release checklist](docs/releasing.md) describes the remaining checks.

## 中文说明

欢迎提交中文或英文问题和改动。复现说明请包含系统与浏览器版本、画质、编码、帧率设置和最短操作步骤。日志和截图务必脱敏。新增公开文件后同步更新发布清单。协议修改请补充针对性测试，界面修改请同时核对中英文和手机横竖屏。安全问题请使用私密渠道。
