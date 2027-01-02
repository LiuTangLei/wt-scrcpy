# Preparing a release

Use a clean checkout of the commit you intend to release. Do not publish machine-specific captures, logs, test certificates, connection keys or Android identifiers. The builder copies only the public paths in `scripts/source-files.txt` to a temporary tree before invoking Go. Generated files stay outside that tree.

## Review and build

1. Set the candidate version in `version.go` and update [release notes](../CHANGELOG.md) plus both guides. Increment the Android `versionCode` in `android/app/build.gradle` for every update. Its `versionName` comes from `version.go`. For a scrcpy update, verify the upstream tag and source archive digest. Review the patch against that tag, rebuild from source on the supported hosts and pin the matching JAR digest in `version.go`. Review protocol changes, test fixtures, the client footer, NOTICE and upstream license.
2. Review the public file list. From a clean Git index, `git ls-files | LC_ALL=C sort` gives the order. Review the difference before updating the manifest. Never add a file solely to satisfy the manifest check.
3. Run the [contributor checks](../CONTRIBUTING.md) and verify that the Go toolchain matches `go.mod`. Use Python 3.9+ and an empty output directory. [Build and sign the Android app](android.md) from the same source tree. Put `apksigner`, `zipalign` and `aapt2` on PATH.

```sh
python3 scripts/build_server.py
python3 scripts/release.py --check-manifest
python3 scripts/release.py --tag v0.6.13 --android-apk local/android/release.apk
(cd dist && shasum -a 256 -c SHA256SUMS)
```

For a local desktop-only build, omit `--android-apk`. The complete release workflow requires it. `--server PATH` accepts a local copy of the same pinned server. `--target linux-amd64` restricts a smoke build to one executable and the source archive. `--output DIR` selects another empty directory. The builder fails on a wrong tag, changed server bytes, a missing module license or a nonempty destination.

The Android APK includes the Go media and control code. A matching version and capture JAR alone do not establish that the APK is current. The builder compares `SourceSHA256` in the signed `assets/modules.json` against the Android, Go, web, capture, licensing and build inputs from the public source list. On a mismatch rebuild and sign the APK from the same checkout. This check catches accidental mixing of builds. Verify the signer and build provenance separately.

### What to verify

- When updating [Platform Tools](https://developer.android.com/tools/releases/platform-tools), check the stable archive names and sizes against [Google's repository metadata](https://dl.google.com/android/repository/repository2-3.xml). Verify each download, executable architecture and the SHA-256 values in `platform_tools.go`. Keep Google binaries outside the project and release ZIPs.
- Six binary ZIPs cover macOS, Linux and Windows on amd64 and arm64. The separate source ZIP needs Go for the gateway. Rebuilding its capture server also needs Git, Python, JDK 21 and the Android SDK as described in [Android builds](android.md#build). Each archive has one versioned root. The eighth file is the signed universal Android APK. Compare the SHA-256 of every ZIP and APK to `SHA256SUMS`. On Linux use `sha256sum -c SHA256SUMS`. On Windows compare `Get-FileHash -Algorithm SHA256 .\*.zip, .\*.apk` against the list.
- Open a binary ZIP. Check the launcher (Start.cmd, Start.command or start.sh), executable, patched server, build recipe, guides, license notices and `modules.json`. Run `-version`, `-check` with an authorized device, and the browser test against the extracted executable. From the source ZIP, run `python3 scripts/build_server.py`, then rebuild the desktop archives with the same Go, Python and zlib versions and compare checksums. The APK is signed separately.
- Verify the APK signer against the expected release identity. Install on a test device and check Shizuku authorization, notification stop, consent and configuration import. Keep the signing identity available for future updates.
- Exercise the relay behind a TLS reverse proxy with a separate UDP port. Test the desktop client and the APK as separate outbound hosts. Check that an invalid device key cannot register, a second device cannot take over, and an operator can reconnect after a network interruption.
- Check an HTTPS connection, an invalid key, a busy device, control release on interruption, actual decoded audio, a rotated screen, and opening and leaving full screen. Keep a separate record of physical-device and WAN coverage. Clearly mark unverified platforms and performance claims.
- Review license ownership, version, platform signing status, repository visibility, protected tag rules and private vulnerability reporting. Review release notes and any unsigned binary warnings before public distribution.

## Publishing a locally signed build

The signing key can stay on the release machine. After the checks above, push the audited commit and its matching tag, confirm that the remote tag resolves to the commit and review the checks on main. Create a draft with `gh release create v0.6.13 dist/* --verify-tag --draft --title "wt-scrcpy v0.6.13" --notes-file local/release.md`. Check the uploaded files against the local checksums before publishing. State how the build was signed and whether it has an attestation. Do not run the draft workflow for the same tag.

## GitHub workflow

The checks workflow runs on pull requests and pushes to main. The **Draft release** workflow requires a manual dispatch against an existing trusted version tag. Its workflow file must also exist on the default branch. For a maintainer who has already reviewed and pushed the tag, `gh workflow run release.yml --ref v0.6.13` selects it.

Configure repository secrets `ANDROID_KEYSTORE_BASE64` (base64 of the signing store), `ANDROID_STORE_PASSWORD`, `ANDROID_KEY_ALIAS` and, when it differs, `ANDROID_KEY_PASSWORD`. Limit signing access to trusted maintainers and review the tag's workflow code before dispatch. Never put these values directly in a workflow.

Checks run first. The Android job uploads its unsigned release only for the manual tag run. A job with read-only repository access signs it, verifies the staged APK and produces the complete asset set. Only the signing step receives the signing secrets. A separate job verifies the checksums, creates [build attestations](https://github.com/actions/attest) and attaches the files to a [draft release](https://cli.github.com/manual/gh_release_create). A tag with `-rc.` is marked as a prerelease. This job needs a repository and Actions settings that allow artifact attestations. Dispatching the workflow creates remote artifacts and provenance. It leaves publication to a maintainer.

Before publishing, inspect the exact tag, commit, notes, attached checksums and file names. Verify downloaded artifacts with `gh attestation verify PATH --repo OWNER/REPOSITORY`, substituting the actual file and repository. A checksum obtained alongside a file only checks integrity relative to that list. A GitHub attestation identifies the workflow that produced a build. Apple notarization and Windows Authenticode are separate processes.
