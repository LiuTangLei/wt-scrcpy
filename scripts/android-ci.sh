#!/bin/bash
# GitHub-hosted Ubuntu runner. Local builds can use an installed Gradle.
set -euo pipefail
: "${ANDROID_HOME:?}" "${RUNNER_TEMP:?}" "${GITHUB_PATH:?}"
export JAVA_HOME="$JAVA_HOME_21_X64"
export PATH="$JAVA_HOME/bin:$ANDROID_HOME/cmdline-tools/latest/bin:$ANDROID_HOME/build-tools/37.0.0:$PATH"
go test -count=1 -run '^TestAndroidCaptureOptions$' .
sdkmanager 'platforms;android-37.0' 'build-tools;37.0.0' 'build-tools;36.0.0' 'ndk;27.1.12297006'
python3 scripts/build_server.py
gradle_zip="$RUNNER_TEMP/gradle-9.7.1-bin.zip"
curl --fail --silent --show-error --location --proto '=https' --retry 2 \
  https://services.gradle.org/distributions/gradle-9.7.1-bin.zip --output "$gradle_zip"
echo "acd53f1edaf02f1a8ff99879f8a34b302661a057d9b063ae9e35b552f804d20a  $gradle_zip" | sha256sum --check -
unzip -q "$gradle_zip" -d "$RUNNER_TEMP"
echo "$ANDROID_HOME/build-tools/37.0.0" >> "$GITHUB_PATH"
"$RUNNER_TEMP/gradle-9.7.1/bin/gradle" --no-daemon -p android "$@"
