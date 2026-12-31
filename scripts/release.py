#!/usr/bin/env python3
"""Build self-contained wt-scrcpy archives from an explicit public source list."""
import argparse
import hashlib
import json
import os
from pathlib import Path, PurePosixPath
import re
import shutil
import subprocess
import tempfile
import zipfile

ROOT = Path(__file__).resolve().parents[1]
MANIFEST = "scripts/source-files.txt"
TARGETS = [f"{os_name}-{arch}" for os_name in ("darwin", "linux", "windows")
           for arch in ("amd64", "arm64")]
DOCS = ("README.md", "README.zh-CN.md", "SECURITY.md", "CONTRIBUTING.md",
        "LICENSE", "NOTICE", "CHANGELOG.md", "licenses/scrcpy.txt", "licenses/shizuku-api.txt",
        "go.mod", "go.sum")


def sha256(data):
    return hashlib.sha256(data).hexdigest()


def source_list():
    names = (ROOT / MANIFEST).read_text(encoding="utf-8").splitlines()
    if names != sorted(set(names)) or MANIFEST not in names:
        raise SystemExit("The source manifest must be sorted, unique and include itself")
    for name in names:
        path = ROOT / name
        if (not re.fullmatch(r"[a-zA-Z0-9./_-]+", name) or
                not PurePosixPath(name).parts or PurePosixPath(name).as_posix() != name or
                PurePosixPath(name).parts[0] in ("local", "dist", ".git") or
                ".." in path.parts or path.resolve() != path or
                not path.is_relative_to(ROOT) or not path.is_file()):
            raise SystemExit(f"Invalid source entry {name!r}")
    return names


def check_manifest(names):
    tracked = subprocess.check_output(["git", "ls-files", "-z"], cwd=ROOT).decode().split("\0")[:-1]
    diff = sorted(set(tracked) ^ set(names))
    if diff:
        raise SystemExit("Update the source manifest or git index\n" + "\n".join(diff))
    print(f"All {len(names)} source files accounted for")


def get_server(pins, path):
    version = pins["scrcpyVersion"]
    name = f"wt-server-v{version}.jar"
    path = path or ROOT / name
    if not path.is_file():
        raise SystemExit("Missing capture server. Run python3 scripts/build_server.py")
    data = path.read_bytes()
    if sha256(data) != pins["serverSHA256"]:
        raise SystemExit(f"SHA-256 mismatch for {name}")
    return name, data


def archive(dest, stem, files, executables=()):
    path = dest / (stem + ".zip")
    with zipfile.ZipFile(path, "w") as z:
        for name, data in sorted(files.items()):
            item = zipfile.ZipInfo(stem + "/" + name)
            item.create_system = 3
            item.external_attr = (0o100755 if name in executables else 0o100644) << 16
            z.writestr(item, data, compress_type=zipfile.ZIP_DEFLATED, compresslevel=9)
    with zipfile.ZipFile(path) as z:
        if z.testzip() is not None:
            raise SystemExit(f"Failed ZIP integrity check for {path.name}")
    print(path.name, flush=True)


def add_licenses(files, module, directory):
    base = Path(directory)
    names = [n for n in ("LICENSE", "LICENSE.md", "NOTICE", "PATENTS") if (base / n).is_file()]
    if not any(n.startswith("LICENSE") for n in names):
        raise SystemExit(f"Missing license for {module}")
    for name in names:
        files[f"licenses/{module}/{name}"] = (base / name).read_bytes()


def android_source_digest(names, read):
    # The Android host embeds the same Go media pipeline as the desktop
    # host. A version or JAR check alone cannot detect a stale native build.
    records = []
    for name in sorted(names):
        if name.endswith("_test.go"):
            continue
        if (name.startswith(("android/", "capture/", "licenses/", "web/")) or
                name in ("go.mod", "go.sum", "LICENSE", "NOTICE", "scripts/android.py", "scripts/release.py", "deploy/nginx-https.conf") or
                ("/" not in name and name.endswith((".go", ".h", ".c")))):
            records.append(f"{sha256(read(name))}  {name}\n")
    return sha256("".join(records).encode("ascii"))


def add_android(stage, source, tag, server, common, public, expected_signer):
    """Only stage the exact signed bytes that pass all release checks."""
    path = stage / f"wt-scrcpy-{tag}-android.apk"
    shutil.copyfile(source, path)
    certs = subprocess.check_output(["apksigner", "verify", "--verbose", "--print-certs", path], text=True)
    # Scheme labels vary. Count the verified signers and match the certificate, not the public key.
    signer = re.findall(r"\bcertificate SHA-256 digest: ([a-f0-9]{64})$", certs, re.M)
    if "Number of signers: 1" not in certs.splitlines() or len(signer) != 1 or "CN=Android Debug" in certs:
        raise SystemExit("Expected one release signer")
    if expected_signer is not None and signer[0] != expected_signer:
        raise SystemExit("APK signer does not match the expected certificate")
    subprocess.run(["zipalign", "-c", "-P", "16", "4", path], check=True)
    badging = subprocess.check_output(["aapt2", "dump", "badging", path], text=True)
    code = re.search(rb"(?m)^\s*versionCode\s*=\s*([0-9]+)\s*$", public["android/app/build.gradle"])
    if (not code or not badging.startswith("package: name='dev.wt.scrcpy' ") or
            f"versionCode='{code[1].decode()}'" not in badging.splitlines()[0] or
            f"versionName='{tag[1:]}'" not in badging.splitlines()[0] or
            "application-debuggable" in badging):
        raise SystemExit("APK package, version or release mode mismatch")
    with zipfile.ZipFile(path) as apk:
        required = {"lib/arm64-v8a/libmirror.so", "lib/x86_64/libmirror.so", "assets/modules.json"}
        if any(not apk.getinfo(name).file_size for name in required) or apk.testzip():
            raise SystemExit("Incomplete Android package")
        metadata = json.loads(apk.read("assets/modules.json"))
        if metadata.get("SourceSHA256") != android_source_digest(public, public.__getitem__):
            raise SystemExit("APK source mismatch. Rebuild and sign the Android app from these sources")
        patch, = (name for name in common if name.startswith("capture/") and name.endswith(".patch"))
        payloads = {"assets/" + key for key in (server, "NOTICE", "LICENSE", "modules.json", Path(patch).name)}
        assets = [name for name in apk.namelist() if name.startswith("assets/") and not name.startswith("assets/licenses/")]
        if sorted(assets) != sorted(payloads) or apk.read("assets/" + Path(patch).name) != common[patch]:
            raise SystemExit("Unexpected Android assets or incorrect capture patch")
        for name in (server, "NOTICE", "LICENSE", "licenses/scrcpy.txt", "licenses/shizuku-api.txt"):
            if apk.read("assets/" + name) != common[name]:
                raise SystemExit(f"Incorrect Android asset {name}")
    print(f"{path.name} (signer SHA-256 {signer[0]})", flush=True)


def build(src, target, files):
    goos, arch = target.split("-")
    exe = "wt-scrcpy" + (".exe" if goos == "windows" else "")
    env = dict(os.environ, CGO_ENABLED="0", GOOS=goos, GOARCH=arch, GOFLAGS="",
               GOWORK="off", GOENV="off", GOAMD64="v1", GOARM64="v8.0", GOEXPERIMENT="")

    def go(*args):
        return subprocess.check_output(["go", *args], cwd=src, env=env).decode().strip()

    go("build", "-mod=readonly", "-buildvcs=false", "-trimpath",
       "-ldflags=-s -w -buildid=", "-o", exe, ".")
    meta = json.loads(go("version", "-m", "-json", exe))
    files[exe] = (src / exe).read_bytes()
    (src / exe).unlink()
    files["modules.json"] = (json.dumps({"GoVersion": meta["GoVersion"], "Deps": meta["Deps"]},
                                        indent=2, sort_keys=True) + "\n").encode()
    add_licenses(files, "go", go("env", "GOROOT"))
    deps = go("list", "-mod=readonly", "-deps", "-f",
              "{{with .Module}}{{.Path}} {{.Dir}}{{end}}", ".")
    dirs = dict(line.split(" ", 1) for line in deps.splitlines() if line)
    for mod in meta["Deps"]:
        if "Replace" in mod or not mod.get("Sum"):
            raise SystemExit(f"Unpinned dependency {mod['Path']}")
        add_licenses(files, mod["Path"], dirs[mod["Path"]])
    return exe


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--target", choices=TARGETS, help="build only this binary and the source archive")
    parser.add_argument("--output", type=Path, default=ROOT / "dist", help="new or empty directory")
    parser.add_argument("--server", type=Path, help="local copy of the pinned wt-scrcpy capture server")
    parser.add_argument("--android-apk", type=Path, help="verify and include a signed release APK")
    parser.add_argument("--expected-apk-signer", type=str.lower, help="require an exact SHA-256 certificate fingerprint (64 hex digits)")
    parser.add_argument("--tag", help="require an exact v-prefixed release tag")
    parser.add_argument("--check-manifest", action="store_true", help="compare the manifest to tracked files and exit")
    args = parser.parse_args()
    if args.expected_apk_signer is not None:
        if not args.android_apk or not re.fullmatch("[0-9a-f]{64}", args.expected_apk_signer):
            parser.error("Use --expected-apk-signer with --android-apk and a 64-digit hex fingerprint")
    names = source_list()
    if args.check_manifest:
        check_manifest(names)
        return
    out = args.output.absolute()
    if out.exists() and (not out.is_dir() or any(out.iterdir())):
        raise SystemExit("Output is not empty. Choose a new --output directory")
    public = {name: (ROOT / name).read_bytes() for name in names}
    pins = dict(re.findall(r'^\s*(\w+)\s*=\s*"([^"]+)"', public["version.go"].decode(), re.M))
    tag = "v" + pins["appVersion"]
    if not re.fullmatch(r"v\d+\.\d+\.\d+(?:-rc\.\d+)?", tag) or (args.tag and args.tag != tag):
        raise SystemExit(f"Expected tag {tag}")
    server, payload = get_server(pins, args.server)
    common = {name: data for name, data in public.items() if name in DOCS or name.startswith(("docs/", "deploy/", "capture/"))}
    if not set(DOCS).issubset(common):
        raise SystemExit("Missing release documents in source manifest")
    common["scripts/build_server.py"] = public["scripts/build_server.py"]
    common["version.go"] = public["version.go"]
    common[server] = payload
    out.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(prefix=".wt-build-", dir=out.parent) as temp:
        stage, src = Path(temp) / "assets", Path(temp) / "src"
        stage.mkdir()
        if args.android_apk:
            add_android(stage, args.android_apk, tag, server, common, public, args.expected_apk_signer)
        for name, data in public.items():
            path = src / name
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_bytes(data)
        archive(stage, f"wt-scrcpy-{tag}-source", public)
        for target in ([args.target] if args.target else TARGETS):
            files = common.copy()
            exe = build(src, target, files)
            launcher = "Start.cmd" if target.startswith("windows-") else "Start.command"
            entry = public["scripts/" + launcher]
            if launcher == "Start.cmd":
                entry = entry.replace(b"\r\n", b"\n").replace(b"\n", b"\r\n")
            elif target.startswith("linux-"):
                launcher = "start.sh"
            files[launcher] = entry
            archive(stage, f"wt-scrcpy-{tag}-{target}", files, (exe, launcher))
        sums = [f"{sha256(path.read_bytes())}  {path.name}\n" for path in sorted(stage.iterdir())]
        (stage / "SHA256SUMS").write_bytes("".join(sums).encode("ascii"))
        if out.exists():
            out.rmdir()
        stage.rename(out)


if __name__ == "__main__":
    main()
