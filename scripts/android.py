#!/usr/bin/env python3
"""Build the Android app's native libraries and verified capture server."""

import argparse
import json
import os
from pathlib import Path
import platform
import re
import subprocess

from release import ROOT, add_licenses, android_source_digest, get_server, source_list


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--server", type=Path)
    args = parser.parse_args()
    sdk = Path(os.environ["ANDROID_HOME"])
    host = {"Darwin": "darwin", "Linux": "linux"}[platform.system()]
    toolchain = sdk / "ndk/27.1.12297006/toolchains/llvm/prebuilt" / f"{host}-x86_64/bin"
    pins = dict(re.findall(r'^\s*(\w+)\s*=\s*"([^"]+)"', (ROOT / "version.go").read_text(), re.M))
    name, server = get_server(pins, args.server)
    assets = args.output / "assets"
    assets.mkdir(parents=True, exist_ok=True)
    (assets / name).write_bytes(server)
    patch = ROOT / "capture" / f"scrcpy-{pins['scrcpyVersion']}.patch"
    (assets / patch.name).write_bytes(patch.read_bytes())

    def go(*cmd):
        return subprocess.check_output(["go", *cmd], env=env, cwd=ROOT, text=True).strip()

    digest = android_source_digest(source_list(), lambda name: (ROOT / name).read_bytes())
    for abi, arch, prefix in [("arm64-v8a", "arm64", "aarch64"), ("x86_64", "amd64", "x86_64")]:
        out = args.output / "libs" / abi / "libmirror.so"
        out.parent.mkdir(parents=True, exist_ok=True)
        env = dict(os.environ, GOOS="android", GOARCH=arch, CGO_ENABLED="1",
                   CC=str(toolchain / f"{prefix}-linux-android30-clang"),
                   GOFLAGS="", GOENV="off", GOWORK="off", GOAMD64="v1", GOARM64="v8.0", GOEXPERIMENT="")
        go("build", "-buildmode=c-shared", "-mod=readonly", "-buildvcs=false", "-trimpath",
           "-ldflags=-s -w -buildid= -extldflags=-Wl,-z,max-page-size=16384", "-o", str(out), ".")
        out.with_suffix(".h").unlink(missing_ok=True)
        print("Built", abi)
    files = {path: (ROOT / path).read_bytes() for path in
             ("NOTICE", "LICENSE", "licenses/scrcpy.txt", "licenses/shizuku-api.txt")}
    add_licenses(files, "go", go("env", "GOROOT"))
    meta = json.loads(go("version", "-m", "-json", str(out)))
    deps = go("list", "-mod=readonly", "-deps", "-f", "{{with .Module}}{{.Path}} {{.Dir}}{{end}}", ".")
    dirs = dict(s.split(" ", 1) for s in deps.splitlines() if s)
    for mod in meta["Deps"]:
        if "Replace" in mod or not mod.get("Sum"):
            raise SystemExit(f"Unpinned dependency {mod['Path']}")
        add_licenses(files, mod["Path"], dirs[mod["Path"]])
    files["modules.json"] = json.dumps({
        "GoVersion": meta["GoVersion"], "Deps": meta["Deps"], "SourceSHA256": digest,
    }, indent=2, sort_keys=True).encode()
    for name, data in files.items():
        path = assets / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_bytes(data)


if __name__ == "__main__":
    main()
