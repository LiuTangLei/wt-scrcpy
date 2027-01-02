#!/usr/bin/env python3
"""ADB test double for the browser tests. Only uses local test sockets."""
import json
import os
import select
import socket
import struct
import sys
import time
from pathlib import Path

root = Path(os.environ["WT_TEST_DIR"])
args = sys.argv[1:]


def resources():
    if args == ["devices"]:
        print("List of devices attached\nwt-test\tdevice")
        return
    assert args[:2] == ["-s", "wt-test"]
    command = args[2:]
    if command[0] == "reverse":
        name = command[2].split("scrcpy_")[1]
        mapping = root / name
        if command[1] == "--no-rebind":
            mapping.write_text(command[3].split(":")[1])
        else:
            mapping.unlink()
    elif command[0] == "push":
        assert Path(command[1]).read_bytes() == (root / "expected.jar").read_bytes()
    elif "app_process" in command:
        assert command[-1] == "wt_select=true"
        print("    --video-codec=h264 --video-encoder=fixture.avc (sw)")
        if (root / "startup").exists():
            failed = (root / "startup").read_text().split()[0]
            print(f"    --video-codec={failed} --video-encoder=fixture.first (hw)")
        elif not (root / "avc-only").exists():
            print("    --video-codec=h265 --video-encoder=fixture.hevc (hw)")
            print("    --video-codec=av1 --video-encoder=fixture.av1 (sw)")
        print("wt-scrcpy/ready", flush=True)
        header = sys.stdin.buffer.read(2)
        if not header:
            return
        size, = struct.unpack(">H", header)
        assert 0 < size <= 1024
        options = sys.stdin.buffer.read(size).decode("ascii").splitlines()
        opts = dict(a.split("=", 1) for a in [command[-2], *options])
        assert opts["clipboard_autosync"] == "false"
        assert opts["audio_codec"] == "aac"
        assert opts["audio_codec_options"] == "priority=0"
        port = int((root / opts["scid"]).read_text())
        mirror(port, opts)
    else:
        assert command[:3] == ["shell", "rm", "-f"]


def audio_frames():
    # Remove the ADTS headers. scrcpy sends an AudioSpecificConfig then AAC AUs.
    data = (root / "signal.aac").read_bytes()
    while data:
        assert data[:1] == b"\xff" and data[1] & 1
        size = ((data[3] & 3) << 11) | (data[4] << 3) | (data[5] >> 5)
        assert 7 < size <= len(data)
        yield data[7:size]
        data = data[size:]


def packet(channel, pts, payload):
    channel.sendall(struct.pack(">QI", pts, len(payload)) + payload)


def sequence(name, frames):
    blob = (root / name).read_bytes()
    return [(key, blob[pos:pos+size]) for key, pos, size in frames]


def mirror(port, opts):
    def connect():
        channel = socket.create_connection(("127.0.0.1", port), timeout=5)
        channel.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, 1)
        return channel

    codec = opts["video_codec"]
    video = connect()
    sound = connect() if opts["audio"] == "true" else None
    control = connect()
    startup = root / "startup"
    failed = stage = None
    if startup.exists():
        failed, stage = startup.read_text().split()
        with (root / "attempts").open("a") as log:
            print(codec, opts["max_fps"], opts["audio"], file=log)
        if codec == failed and stage == "metadata":
            video.sendall(b"Test display".ljust(64, b"\0"))
            return
    video.sendall(b"Test display".ljust(64, b"\0") + codec.encode().rjust(4, b"\0"))
    if codec == failed and stage == "capture":
        video.sendall(struct.pack(">III", 1 << 31, 160, 320))
        return
    if sound:
        signal = list(audio_frames())
        sound.sendall(b"\0aac")
        packet(sound, 1 << 62, b"\x11\x90")
    motion = root / "motion.json"
    ladder = root / "ladder.json"
    colors = root / "colors.json"
    clips = {name: sequence(name, index) for name, index in json.loads(colors.read_text()).items()} if colors.exists() else {}
    clip = None
    tracks = {}
    measure_input = (root / "control-clock").exists()
    fps = 120 if measure_input else 24
    frames = None
    if ladder.exists():
        info = json.loads(ladder.read_text())
        fps, gop = info["fps"], info["gop"]
        assert codec == "h264" and int(opts["max_fps"]) == fps
        for item in info["ladder"]:
            tracks[item["height"], item["bitrate"]] = sequence(item["name"], item["frames"])
        rate, limit = int(opts["video_bit_rate"]), int(opts["max_size"])
        height = None
        frames = []  # Choose the first track on frame zero.
    elif motion.exists():
        info = json.loads(motion.read_text())
        fps = info["fps"]
        assert fps == int(opts["max_fps"])
        frames = sequence("motion.bin", info["frames"])
        video.sendall(struct.pack(">III", 1 << 31, info["width"], info["height"]))
        if codec == "av1":
            packet(video, 1 << 62, b"\x81\x08\x0c\x00")
    taps = set()
    pad = root / "test-pad"
    animate_pad = root / "animate-pad"
    previous_pad = None
    still = (root / "still").exists()
    pink = False
    landscape = False
    wait_for_reset = False
    video_index = audio_index = phase = 0
    start = time.monotonic()
    if tracks:
        (root / "source-ms").write_text(str(time.time_ns() // 1_000_000))
    data = b""
    with (root / "events").open("a", buffering=1) as log:
        print("start", codec, opts["max_fps"], opts["audio"], opts["max_size"], opts["video_bit_rate"], file=log)
        # The color smoke run includes a bounded 40-second recovery
        # check in addition to the interaction and rotation sequence.
        lifetime = 100 if clips else 60
        while time.monotonic() - start < lifetime:
            if (root / "drop").exists():
                (root / "drop").unlink()
                return
            if select.select([control], [], [], 0.001 if frames is not None else 0.004)[0]:
                block = control.recv(16384)
                if not block:
                    return
                data += block
            while data:
                kind = data[0]
                size = {0: 14, 1: 5, 2: 32, 3: 21, 5: 1, 9: 14, 11: 1, 17: 1, 0x70: 7, 0x71: 1, 0x72: 1, 0x73: 1}[kind]
                if kind == 1 and len(data) >= size:
                    size += int.from_bytes(data[1:5], "big")
                if kind == 9 and len(data) >= size:
                    size += int.from_bytes(data[10:14], "big")
                if len(data) < size:
                    break
                if kind == 0 and not data[1]:
                    print("key", int.from_bytes(data[2:6], "big"), file=log)
                elif kind == 1:
                    print("text", size-5, file=log)
                elif kind == 2:
                    action, finger = struct.unpack(">BQ", data[1:10])
                    if action == 0:
                        taps.add(finger)
                        if pad.exists():
                            pink = not pink
                    elif action == 1:
                        taps.discard(finger)
                    elif action == 3:
                        taps.clear()
                    stamp = [time.time_ns() / 1_000_000] if measure_input else []
                    print("touch", action, len(taps), *struct.unpack(">IIHH", data[10:22]), *stamp, file=log)
                elif kind == 3:
                    print("scroll", *struct.unpack(">hh", data[13:17]), file=log)
                elif kind == 5:
                    print("notifications", file=log)
                elif kind == 9:
                    assert data[9] == 1
                    print("paste", data[14:size].hex(), file=log)
                elif kind == 11:
                    landscape = not landscape
                elif kind == 0x70:
                    rate, edge = struct.unpack(">IH", data[1:7])
                    if edge:
                        limit = edge
                    print("limits", rate, edge, file=log)
                elif kind == 17:
                    clip = None
                    previous_pad = None
                    if wait_for_reset:
                        wait_for_reset = False
                        last = None
                        print("surface-reset", file=log)
                    print("repair", file=log)
                elif kind in (0x72, 0x73):
                    with (root / "activity").open("a") as signals:
                        signals.write("resume " if kind == 0x73 else "active ")
                elif kind == 0x71:
                    clip = None
                    # Start the next independent picture early, preserving
                    # the sender clock. Some real encoders defer this request.
                    if tracks and not (root / "scheduled-only").exists():
                        phase = (-video_index) % gop
                    print("sync", video_index, file=log)
                data = data[size:]
            elapsed = time.monotonic() - start
            if frames is not None and elapsed >= video_index / fps:
                # Only switch on an IDR. Each rendition has the same source clock.
                if tracks and (video_index + phase) % gop == 0:
                    edge = max(h for h, _ in tracks if h <= limit)
                    chosen = min((b for h, b in tracks if h == edge), key=lambda b: abs(b-rate))
                    if height != edge:
                        height = edge
                        video.sendall(struct.pack(">III", 1 << 31, height * 9 // 20, height))
                    if frames is not tracks[height, chosen]:
                        frames = tracks[height, chosen]
                        print("track", video_index, chosen, height, file=log)
                key, picture = frames[(video_index + phase) % len(frames)]
                packet(video, (int(key) << 61) | (video_index * 1000000 // fps), picture)
                video_index += 1
            elif (not still or not video_index) and elapsed >= video_index / fps:
                w, h = (320, 160) if landscape else (160, 320)
                if not video_index or last != landscape:
                    video.sendall(struct.pack(">III", 1 << 31, w, h))
                    if codec == "av1":
                        packet(video, 1 << 62, b"\x81\x08\x0c\x00")
                    # The display has changed but the new surface never
                    # produces a frame. Control and audio remain live.
                    hold = root / "hold-first-picture"
                    if hold.exists():
                        hold.unlink()
                        wait_for_reset = True
                last = landscape
                if not wait_for_reset:
                    # ResponseActivity redraws on press. Repeating the last
                    # frame would hide a decoder buffering a static target.
                    target = ("pink" if pink else "sky") if w == 160 and pad.exists() else None
                    if not target or target != previous_pad or animate_pad.exists():
                        color = target or ("green" if taps else "blue")
                        source = codec if stage else f"{w}-{color}"
                        # Color, orientation and repair each start a new GOP.
                        # The static touch target still emits a single IDR.
                        if source != clip:
                            clip, first = source, video_index
                        if source in clips:
                            group = clips[source]
                            key, picture = group[(video_index - first) % len(group)]
                        else:
                            key, picture = True, (root / source).read_bytes()
                        packet(video, (int(key) << 61) | (video_index * 1000000 // fps), picture)
                    previous_pad = target
                video_index += 1
            if sound and elapsed >= audio_index * 1024 / 48000:
                if (root / "drop-audio").exists():
                    sound.close()
                    sound = None
                    continue
                # Android's codec can flag audio buffers as sync frames.
                packet(sound, (1 << 61) | (audio_index * 1024000000 // 48000), signal[audio_index % len(signal)])
                audio_index += 1


try:
    resources()
except ConnectionError:
    pass
