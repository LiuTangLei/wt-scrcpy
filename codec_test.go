package main

import (
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Compile the same allowlist used by the Shizuku service. Each argument
// is the complete request that the Go bridge would send over JNI.
func TestAndroidCaptureOptions(t *testing.T) {
	const source = `package dev.wt.scrcpy;
import java.util.Arrays;

class Check {
    public static void main(String[] requests) {
        for (String request : requests) {
            String[] options = request.split("\n");
            if (!CaptureOptions.valid(options)) throw new AssertionError(request);
            if (CaptureOptions.valid(Arrays.copyOf(options, options.length + 1)))
                throw new AssertionError("Extra option accepted");
            for (int i = 0; i < options.length; i++) {
                String[] changed = options.clone();
                changed[i] += "/";
                if (CaptureOptions.valid(changed)) throw new AssertionError("Invalid option " + i);
            }
        }
    }
}
`
	var args []string
	for _, codec := range []string{"h264", "h265", "av1"} {
		for _, fps := range []int{60, 120} {
			m := mirror{encoder: videoEncoder{Codec: codec, Name: "c2.android.encoder", Kind: "sw"}, fps: fps}
			for _, q := range profiles {
				for _, audio := range []bool{false, true} {
					args = append(args, strings.Join(m.options(q, audio), "\n"))
				}
			}
		}
	}
	runAndroidCheck(t, "CaptureOptions.java", source, args...)
}

func runAndroidCheck(t *testing.T, fileName, source string, args ...string) {
	t.Helper()
	home := os.Getenv("JAVA_HOME")
	if home == "" {
		t.Skip("set JAVA_HOME to run Android checks")
	}
	dir := t.TempDir()
	check := filepath.Join(dir, "Check.java")
	if err := os.WriteFile(check, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	// Read through Go so changes invalidate the test cache.
	src, err := os.ReadFile("android/app/src/main/java/dev/wt/scrcpy/" + fileName)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, fileName)
	if err := os.WriteFile(file, src, 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(filepath.Join(home, "bin", "javac"), "-encoding", "UTF-8", "-d", dir, file, check).CombinedOutput(); err != nil {
		t.Fatalf("compile %s check: %v\n%s", fileName, err, out)
	}
	args = append([]string{"-cp", dir, "dev.wt.scrcpy.Check"}, args...)
	if out, err := exec.Command(filepath.Join(home, "bin", "java"), args...).CombinedOutput(); err != nil {
		t.Fatalf("check %s: %v\n%s", fileName, err, out)
	}
}

func TestHardwareNegotiation(t *testing.T) {
	const encoders = `[server] List of video encoders:
    --video-codec=h264 --video-encoder=android.avc (sw)
    --video-codec=h265 --video-encoder=android.hevc (sw)
    --video-codec=h265 --video-encoder=bad;command (hw)
    --video-codec=h265 --video-encoder=vendor.hevc (hw) [vendor]
    --video-codec=h264 --video-encoder=vendor.avc (hw) [vendor]
    --video-codec=av1 --video-encoder=vendor.av1 (hw)
    --video-codec=av1 --video-encoder=other.alias (hw) (alias for vendor.av1)
    --audio-codec=aac --audio-encoder=vendor.aac (hw)`
	avc, hevc, av1 := decoderOffer{"h264", true, true}, decoderOffer{"h265", true, true}, decoderOffer{"av1", true, true}
	for _, tc := range []struct {
		what, list string
		offers     []decoderOffer
		want       string
	}{
		{"HEVC hardware at both ends", encoders, []decoderOffer{avc, hevc, av1}, "vendor.hevc"},
		{"AV1 hardware preferred over inefficient HEVC", encoders, []decoderOffer{{"h265", true, false}, av1}, "vendor.av1"},
		{"decode preference overrides compression", encoders, []decoderOffer{{"h265", false, false}, avc}, "vendor.avc"},
		{"manual mode keeps selected codec", encoders, []decoderOffer{hevc}, "vendor.hevc"},
		{"hardware AVC before software HEVC", strings.ReplaceAll(encoders, "vendor.hevc (hw)", "vendor.hevc (sw)"), []decoderOffer{hevc, avc}, "vendor.avc"},
		{"low latency when all software", strings.ReplaceAll(encoders, "(hw)", "(sw)"), []decoderOffer{hevc, avc, av1}, "android.avc"},
		{"software encode latency before decode power saving", strings.ReplaceAll(encoders, "(hw)", "(sw)"), []decoderOffer{hevc, {"h264", true, false}}, "android.avc"},
		{"manual software allowed", strings.ReplaceAll(encoders, "(hw)", "(sw)"), []decoderOffer{hevc}, "android.hevc"},
		{"unknown hardware classification", " --video-codec=h265 --video-encoder=vendor.unknown", []decoderOffer{hevc}, "vendor.unknown"},
		{"no supported codec", " --video-codec=h265 --video-encoder=bad;command (hw)", []decoderOffer{hevc}, ""},
	} {
		t.Run(tc.what, func(t *testing.T) {
			got, _, err := chooseEncoder(tc.list, hello{Decoders: tc.offers, Quality: "fast"})
			if got.Name != tc.want || (tc.want == "" && !errors.Is(err, errNoEncoder)) || (tc.want != "" && err != nil) {
				t.Fatalf("%+v %v", got, err)
			}
		})
	}
}

func TestUltraHardwareTie(t *testing.T) {
	const list = "--video-codec=h265 --video-encoder=hevc (hw)\n--video-codec=av1 --video-encoder=av1 (hw)"
	for _, tc := range []struct {
		quality   string
		efficient bool
		hevcPoint bool
		want      string
	}{
		{"detail", true, false, "av1"},
		{"detail", false, false, "h265"},
		{"detail", true, true, "h265"},
		{"balanced", true, false, "h265"},
	} {
		available := list
		if tc.hevcPoint {
			available = strings.Replace(list, "hevc (hw)", "hevc (hw) [3200@120]", 1)
		}
		for _, offers := range [][]decoderOffer{
			{{"h265", true, tc.efficient}, {"av1", true, tc.efficient}},
			{{"av1", true, tc.efficient}, {"h265", true, tc.efficient}},
		} {
			selected, others, err := chooseEncoder(available, hello{Quality: tc.quality, Decoders: offers})
			if err != nil || selected.Codec != tc.want || len(others) != 1 || others[0] == tc.want {
				t.Fatalf("%+v got %+v alternatives %v error %v", tc, selected, others, err)
			}
		}
	}
}

func TestEncoderAlternatives(t *testing.T) {
	const list = `--video-codec=h265 --video-encoder=vendor.hevc (hw)
--video-codec=h265 --video-encoder=android.hevc (sw)
--video-codec=h264 --video-encoder=android.avc (sw)
--video-codec=av1 --video-encoder=android.av1 (hw) (alias for missing)`
	for _, codecs := range [][]decoderOffer{
		{{Codec: "h265"}, {Codec: "av1"}, {Codec: "h264"}},
		{{Codec: "h265"}},
	} {
		got, others, err := chooseEncoder(list, hello{Decoders: codecs, Quality: "fast"})
		var want []string
		if len(codecs) > 1 {
			want = []string{"h264"}
		}
		if err != nil || got.Codec != "h265" || !slices.Equal(others, want) {
			t.Fatalf("selected %+v, alternatives %v (%v)", got, others, err)
		}
	}
}

func TestHardwarePerformancePoints(t *testing.T) {
	const list = `--video-codec=h265 --video-encoder=hevc (hw) [1024@120] [1600@60]
--video-codec=av1 --video-encoder=av1 (hw) [1600@60] [1600@120]
--video-codec=h264 --video-encoder=avc (hw) [3200@120]`
	offers := []decoderOffer{{"h265", true, true}, {"av1", true, false}, {"h264", true, true}}
	for _, test := range []struct {
		quality string
		fps     int
		enc     string
	}{
		{"fast", 120, "hevc"},
		{"balanced", 60, "hevc"},
		{"balanced", 120, "av1"},
		{"balanced", 0, "av1"},
		{"detail", 120, "avc"},
	} {
		selected, _, err := chooseEncoder(list, hello{Quality: test.quality, FPS: test.fps, Decoders: offers})
		if err != nil || selected.Name != test.enc {
			t.Fatalf("quality %s fps %d got %+v %v", test.quality, test.fps, selected, err)
		}
	}
	// Performance data can be missing, and manual selection wins.
	manual, _, err := chooseEncoder(list, hello{Quality: "detail", FPS: 120, Decoders: offers[:1]})
	if err != nil || manual.Name != "hevc" {
		t.Fatalf("manual choice rejected: %+v %v", manual, err)
	}
}

func TestVideoNegotiationAndCaptureLimits(t *testing.T) {
	hevc := decoderOffer{Codec: "h265", PreferHardware: true}
	for _, req := range []hello{
		{FPS: 60}, {FPS: -1, Decoders: []decoderOffer{hevc}},
		{FPS: 121, Decoders: []decoderOffer{hevc}}, {FPS: 120, Decoders: []decoderOffer{hevc, hevc}},
		{FPS: 120, Decoders: []decoderOffer{{Codec: "h265;bad"}}},
	} {
		if req.validVideo() {
			t.Fatal("accepted invalid offer")
		}
	}
	hw := videoEncoder{"h265", "hw.hevc", "hw"}
	sw := videoEncoder{"h265", "sw.hevc", "sw"}
	auto := hello{Decoders: []decoderOffer{hevc}}
	if !auto.validVideo() || auto.frameRate(hw) != 120 || auto.frameRate(sw) != 60 {
		t.Fatal("automatic frame rate ignored encoder capabilities")
	}
	auto.Decoders = []decoderOffer{{Codec: "h265"}, {Codec: "h264", Efficient: true}}
	if auto.frameRate(hw) != 60 {
		t.Fatal("used an unrelated decoder to choose the frame rate")
	}
	for _, fps := range []int{60, 120} {
		r := hello{FPS: fps, Decoders: []decoderOffer{hevc}}
		if !r.validVideo() || r.frameRate(sw) != fps || r.frameRate(hw) != fps {
			t.Fatal("rejected valid offer")
		}
		args := videoArgs(profiles["fast"], videoEncoder{"h265", "hw.hevc", "hw"}, fps)
		rate, bits := "60", "2000000"
		if fps == 120 {
			rate, bits = "120", "3000000"
		}
		for _, arg := range []string{"video_codec=h265", "video_encoder=hw.hevc", "max_fps=" + rate, "video_bit_rate=" + bits, "video_codec_options=i-frame-interval:float=-1,frame-rate=" + rate + ",max-bframes=0,max-pts-gap-to-encoder:long=16667"} {
			if !slices.Contains(args, arg) {
				t.Fatalf("missing %s", arg)
			}
		}
	}
}

func TestStartDetailAtFullSizeWithBoundedRate(t *testing.T) {
	for _, fps := range []int{60, 120} {
		q := profiles["detail"]
		r := newRateControl(q, fps)
		if r.target != (profile{3200, 6_000_000}) || r.limit != q.forFPS(fps) {
			t.Fatalf("unexpected start or ceiling: %+v", r)
		}
		for _, codec := range []string{"h264", "h265", "av1"} {
			opts := videoArgs(q, videoEncoder{codec, "fixture", "hw"}, fps)
			if !slices.Contains(opts, "max_size=3200") || !slices.Contains(opts, "video_bit_rate=6000000") {
				t.Fatalf("startup diverges from controller: %v", opts)
			}
		}
		var s motionSample
		s.report.TransferBps = maxWindowRate
		for range 14 {
			s.step(r, 20*time.Millisecond, 15, true)
		}
		if r.target != r.limit {
			t.Fatalf("healthy link stayed capped: %+v", r)
		}
	}
}

func TestFastSoftwareCaptureBudget(t *testing.T) {
	for _, test := range []struct {
		codec, kind string
		fps, edge   int
	}{
		{"h265", "sw", 120, 512}, {"av1", "sw", 120, 640}, {"h264", "sw", 120, 1024},
		{"h265", "sw", 60, 1024}, {"av1", "sw", 60, 1024},
		{"h265", "hw", 120, 1024}, {"av1", "hw", 120, 1024},
		{"h265", "hybrid", 120, 1024}, {"av1", "", 120, 1024},
	} {
		m := mirror{encoder: videoEncoder{Codec: test.codec, Kind: test.kind}, fps: test.fps}
		q := m.captureProfile(profiles["fast"])
		if q != (profile{test.edge, 2_000_000}) || m.captureProfile(profiles["balanced"]) != profiles["balanced"] {
			t.Fatalf("wrong preset for %+v: %+v", test, q)
		}
		r := newRateControl(profiles["balanced"], test.fps)
		r.preset(q, time.Second)
		if r.limit != q.forFPS(test.fps) || r.target != r.limit {
			t.Fatalf("live switch for %+v: %+v", test, r)
		}
	}
}

func TestModernKeyFrames(t *testing.T) {
	// HEVC Main with profile compatibility and emulation-prevention bytes.
	sps, _ := hex.DecodeString("00000001420101014000000300a00000030000030078")
	seq := string(sps)
	idr := "\x00\x00\x00\x01\x26\x01"
	obu := "\x12\x00\x0a\x02\x00\x01"
	for _, tc := range []struct{ codec, config, payload, name, want string }{
		{"h265", seq, idr, "hvc1.1.2.L120.A0", seq + idr},
		{"h265", seq, seq + idr, "hvc1.1.2.L120.A0", seq + idr},
		{"h265", "", seq + idr, "hvc1.1.2.L120.A0", seq + idr},
		{"av1", "\x81\x08\x0c\x00", obu, "av01.0.08M.08", obu},
		{"av1", "\x81\x0d\xcc\x00", obu, "av01.0.13H.10", obu},
	} {
		var wire videoWire
		wire.record(0x80000000, 460, 1024, "")
		if tc.config != "" {
			wire.record(0x40000000, 0, uint32(len(tc.config)), tc.config)
		}
		wire.record(0x20000000, 99, uint32(len(tc.payload)), tc.payload)
		v := videoSource{codec: tc.codec}
		if record, _, err := v.next(&wire); err != nil || record != nil {
			t.Fatal("missing session header", err)
		}
		frame, key, err := v.next(&wire)
		if err != nil || !key {
			t.Fatal(tc.codec, err)
		}
		start := 13 + int(frame[12])
		if string(frame[13:start]) != tc.name || be.Uint64(frame[start:]) != 99 || int(be.Uint32(frame[start+8:])) != len(tc.want) || string(frame[start+12:]) != tc.want {
			t.Fatalf("%s: %x", tc.codec, frame)
		}
	}
	if _, err := codecString("av1", []byte{0x81, 0x08}); err == nil {
		t.Fatal("accepted truncated av1C")
	}
	if _, err := codecString("h265", sps[:10]); err == nil {
		t.Fatal("accepted truncated HEVC SPS")
	}
}

func TestUSBEncoderMenu(t *testing.T) {
	const listing = "[server] List of video encoders:\r\n    --video-codec=h265 --video-encoder=vendor.hevc (hw)\r\n"
	const ready = "wt-scrcpy/ready\r\n"
	menu := encoderMenu(strings.NewReader(listing + ready + "--video-codec=av1 --video-encoder=extra (hw)\n"))
	if menu != strings.ReplaceAll(listing, "\r", "") {
		t.Fatalf("unexpected menu %q", menu)
	}
	for _, bad := range []string{listing, listing + "almost " + ready, strings.Repeat(listing, 4000) + ready} {
		if encoderMenu(strings.NewReader(bad)) != "" {
			t.Fatal("incomplete or unbounded selection")
		}
	}
	_, _, err := chooseEncoder(strings.Replace(listing, "vendor.hevc", strings.Repeat("x", 257), 1), hello{Decoders: []decoderOffer{{Codec: "h265"}}})
	if !errors.Is(err, errNoEncoder) {
		t.Fatal("accepted oversized component")
	}
}
