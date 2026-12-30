#!/usr/bin/env python3
"""Rebuild the wt-scrcpy capture server from verified scrcpy sources."""
import argparse
import hashlib
import io
import os
from pathlib import Path, PurePosixPath
import re
import subprocess
import tarfile
import tempfile
import urllib.request
import zipfile

ROOT = Path(__file__).resolve().parents[1]
SOURCE_SHA256 = "c920f5d70b2eec242cf8f227e68ad01a8e75e2e7328ee579940d937986f2ff34"


def sources(version, archive, dest):
    if archive:
        data = archive.read_bytes()
    else:
        url = f"https://codeload.github.com/Genymobile/scrcpy/tar.gz/refs/tags/v{version}"
        with urllib.request.urlopen(url, timeout=60) as response:
            data = response.read(32 << 20)
    if hashlib.sha256(data).hexdigest() != SOURCE_SHA256:
        raise SystemExit("Unexpected scrcpy source archive SHA-256")
    prefix = f"scrcpy-{version}/server/src/main/"
    with tarfile.open(fileobj=io.BytesIO(data), mode="r:gz") as tar:
        for entry in tar:
            if not entry.isfile() or not entry.name.startswith(prefix):
                continue
            name = PurePosixPath(entry.name.removeprefix(prefix))
            if name.is_absolute() or ".." in name.parts or name.suffix not in (".aidl", ".java"):
                continue
            target = dest / name
            target.parent.mkdir(exist_ok=True, parents=True)
            target.write_bytes(tar.extractfile(entry).read())
    patch = ROOT / "capture" / f"scrcpy-{version}.patch"
    subprocess.run(["git", "apply", "--whitespace=error-all", str(patch)], check=True, cwd=dest,
                   env={**os.environ, "GIT_CEILING_DIRECTORIES": str(dest.parent)})


def compile_dex(version, work):
    sdk = os.getenv("ANDROID_HOME") or os.getenv("ANDROID_SDK_ROOT")
    if not sdk:
        raise SystemExit("Set ANDROID_HOME to an Android SDK with platform 37.0 and build tools 37.0.0")
    tools = Path(sdk).resolve() / "build-tools/37.0.0"
    platform = Path(sdk).resolve() / "platforms/android-37.0"
    android = platform / "android.jar"
    gen, classes = work / "gen", work / "classes"
    package = gen / "com/genymobile/scrcpy"
    package.mkdir(parents=True)
    classes.mkdir()
    (package / "BuildConfig.java").write_text(
        "package com.genymobile.scrcpy;\npublic final class BuildConfig {\n"
        "  public static final boolean DEBUG = false;\n"
        f'  public static final String VERSION_NAME = "{version}";\n'
        "}\n", encoding="utf-8")
    aidl = tools / ("aidl.exe" if os.name == "nt" else "aidl")
    for interface in ("android/content/IOnPrimaryClipChangedListener", "android/view/IDisplayWindowListener"):
        args = ["-p", str(platform / "framework.aidl")] if interface.startswith("android/view/") else []
        subprocess.run([aidl, "-o" + str(gen), "-I.", *args, interface + ".aidl"], cwd=work / "aidl", check=True)
    java = sorted([*work.glob("java/**/*.java"), *gen.glob("**/*.java")])
    subprocess.run(["javac", "-g:none", "-encoding", "UTF-8", "-Xlint:-options", "-source", "8", "-target", "8",
                    "-bootclasspath", android, "-cp", tools / "core-lambda-stubs.jar", "-d", classes,
                    *[str(p.relative_to(work)) for p in java]], cwd=work, check=True)
    # An ordered, path-free input jar also avoids command line limits on Windows.
    with zipfile.ZipFile(work / "classes.jar", "w") as jar:
        for file in sorted(classes.rglob("*.class")):
            jar.writestr(zipfile.ZipInfo(file.relative_to(classes).as_posix()), file.read_bytes())
    subprocess.run(["java", "-cp", tools / "lib/d8.jar", "com.android.tools.r8.D8", "--release",
                    "--min-api", "21", "--lib", android, "--output", ".", "classes.jar"], cwd=work, check=True)
    out = io.BytesIO()
    with zipfile.ZipFile(out, "w") as jar:
        entry = zipfile.ZipInfo("classes.dex")
        entry.create_system = 3
        jar.writestr(entry, (work / "classes.dex").read_bytes())
    return out.getvalue()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--source", type=Path, help="pinned upstream source tarball for an offline build")
    parser.add_argument("--output", type=Path, help="destination for the verified capture server")
    args = parser.parse_args()
    pins = dict(re.findall(r'^\s*(\w+)\s*=\s*"([^"]+)"', (ROOT / "version.go").read_text(), re.M))
    version = pins["scrcpyVersion"]
    dest = args.output or ROOT / f"wt-server-v{version}.jar"
    with tempfile.TemporaryDirectory(prefix="wt-build-") as temp:
        work = Path(temp)
        sources(version, args.source, work)
        data = compile_dex(version, work)
    digest = hashlib.sha256(data).hexdigest()
    if digest != pins["serverSHA256"]:
        raise SystemExit(f"Build differs from pinned wt-scrcpy server. SHA-256 {digest}")
    dest.write_bytes(data)
    print(f"{digest}  {dest.name}")


if __name__ == "__main__":
    main()
