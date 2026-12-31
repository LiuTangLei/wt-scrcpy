# Building the Android host

[Run without a computer](relay.md#android-11-or-later-without-a-computer) · [安卓端使用说明](relay.zh-CN.md) · [Releases](releasing.md)

The optional `dev.wt.scrcpy` APK connects out to a relay. Operators use the web page. The Android app requires Android 11 or later, a 64-bit ARM or x86 device, and a user-authorized Shizuku service running as the Android shell user. It includes the same verified [modified scrcpy server](../capture/scrcpy-5.2.patch) as the USB gateway. Install [Shizuku](https://shizuku.rikka.app/guide/setup/) separately.

Android uses the JNI entry points in `mobile_android.go`. Android builds exclude the desktop entry point in `cli.go`. The Go linker can then remove the launcher, embedded website and relay server. The release still checks the shared media code and matching web sources when packaging the APK.

## Build

Use macOS or Linux with Go as pinned in [go.mod](../go.mod), Python 3.9+, Git, JDK 21, Gradle 9.7.1 and the Android SDK command-line tools. Set `ANDROID_HOME` to the SDK root, `JAVA_HOME` to the JDK, and make `go`, `gradle`, `python3` and `sdkmanager` available in PATH. Check the licenses for the SDK components you install.

```sh
sdkmanager 'platforms;android-37.0' 'build-tools;37.0.0' 'build-tools;36.0.0' 'ndk;27.1.12297006'
export PATH="$ANDROID_HOME/build-tools/37.0.0:$PATH"
python3 scripts/build_server.py
gradle --no-daemon -p android app:lintRelease app:assembleRelease
```

Run from the project root. `build_server.py` checks the upstream source archive, applies the capture patch and matches the JAR against `version.go`. To supply the upstream tarball offline use `--source PATH`. To use a verified wt-scrcpy JAR in another directory, append `-PscrcpyServer=/absolute/path/to/wt-server-v5.2.jar` to the Gradle command. The native build (`scripts/android.py` in the source tree) verifies the server, builds `libmirror.so` for arm64-v8a and x86_64 with the NDK, and stages the server, module list and licenses. Java source compatibility is 17. The app targets API 37 and requires API 30.

For local development use `app:assembleDebug` and a dedicated test device. Install updates with the same signer. Keep release keys out of the checkout, logs and Gradle properties.

The native library also uses the Go gateway sources. Rebuild after changes to those files. The packaging script checks the build input digest in `assets/modules.json`, including the native sources, against the checkout used for the desktop binaries.

## Sign and inspect a release

Use an existing private [Android signing key](https://developer.android.com/studio/publish/app-signing). Back it up securely. Substitute its path and alias. These commands prompt for credentials. The unsigned release build is already aligned. Make no changes after signing.

```sh
umask 077
mkdir -p local/android
apksigner sign --ks /private/release.p12 --ks-key-alias release \
  --out local/android/release.apk \
  android/app/build/outputs/apk/release/app-release-unsigned.apk
apksigner verify --verbose --print-certs local/android/release.apk
zipalign -c -P 16 4 local/android/release.apk
aapt2 dump badging local/android/release.apk
```

Compare the signer SHA-256 with a previously trusted fingerprint. Check the application ID, version name, increasing version code, both ABIs, 16 KiB page compatibility and absence of a debuggable flag. The release script (`scripts/release.py`) accepts the signed file with `--android-apk`.

## Lifecycle and validation

- The app starts sharing only from a visible user action, shows a foreground notification and keeps the device key in process memory by default. There is no boot receiver. Removing the task or stopping from the notification ends the service. Review [foreground service types](https://developer.android.com/develop/background-work/services/fgs/service-types) and [local network permission](https://developer.android.com/privacy-and-security/local-network-permission) when changing the target SDK.
- The app uses [default network callbacks](https://developer.android.com/develop/connectivity/network-ops/reading-network-state) while the service runs. `ACCESS_NETWORK_STATE` lets it retry after a network change. It does not record network names or identifiers. Check the address, port, manual retry and switching networks during a blocked handshake. On an established session a callback alone must not interrupt control.
- For [optional encrypted storage](../SECURITY.md#saving-a-key-on-a-personal-device), use a separate test device with a screen lock. Check cancellation, restart, successful unlock, removal and re-import. Verify that neither the notification nor a screenshot of the saved setup includes a key.
- The Shizuku user service handles the fixed scrcpy operations. The normal app process owns the outbound WebTransport client. File descriptors cross Binder at setup. Media bytes stay off the Java UI thread.
- On a dedicated device, try denied and granted notifications, a rejected device key, import from a document provider, network loss, restarting Shizuku, video and audio, keyboard input, multi-touch and stopping while connected. Check that the remote session ends, input releases and the app's capture process exits.
- A simulated display and software encoder exercise functionality. Verify thermal load, battery use, background restrictions, physical refresh and hardware codec throughput on the devices you intend to support.
