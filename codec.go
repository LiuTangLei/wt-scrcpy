package main

import (
	"bytes"
	"errors"
	"fmt"
	"math/bits"
	"regexp"
	"strings"
)

var errNoEncoder = errors.New("no matching Android video encoder")

// WebCodecs only exposes preferences, not the identity of the actual decoder.
type decoderOffer struct {
	Codec          string
	PreferHardware bool
	Efficient      bool
}

type videoEncoder struct {
	Codec, Name, Kind string
}

// Only accept bounded component names from scrcpy's encoder listing.
var encoderLine = regexp.MustCompile(`^\s*--video-codec=(h264|h265|av1)\s+--video-encoder=([a-zA-Z0-9_.-]{1,256})(?:\s+\((hw|sw|hybrid)\))?(?:\s|$)`)

// Return only mutually supported alternatives. Each subsequent automatic
// offer removes at least the failed format. A manual offer has no alternatives.
func chooseEncoder(list string, h hello) (videoEncoder, []string, error) {
	var selected videoEncoder
	supported := make(map[string]bool, len(h.Decoders))
	best := -1
	for line := range strings.SplitSeq(list, "\n") {
		fields := encoderLine.FindStringSubmatch(line)
		if fields == nil || strings.Contains(line, "(alias for ") {
			continue
		}
		enc := videoEncoder{fields[1], fields[2], fields[3]}
		for _, offer := range h.Decoders {
			if enc.Codec != offer.Codec {
				continue
			}
			supported[enc.Codec] = true
			// Prefer a dedicated Android encoder, then an efficient browser decode
			// path. Codec preference only breaks ties within a hardware tier.
			score := map[string]int{"hw": 300, "hybrid": 200, "": 100, "sw": 0}[enc.Kind]
			if offer.PreferHardware {
				score += 20
			}
			// Decoder efficiency alone cannot offset a slow software HEVC
			// encoder. Keep the explicit hardware preference on every path.
			if offer.Efficient && enc.Kind != "sw" {
				score += 10
			}
			if enc.Kind == "hw" {
				// A published performance point for the requested size and
				// FPS outweighs power efficiency, but cannot by itself
				// displace a browser's hardware preference.
				point := fmt.Sprintf("[%d@%d]", profiles[h.Quality].size, h.frameRate(enc))
				if strings.Contains(line, point) {
					score += 15
				}
				// At native size favor AV1 only when the browser also
				// reports smooth, power-efficient hardware-preferred decode.
				// A performance point still takes precedence over this tie.
				if h.Quality == "detail" && enc.Codec == "av1" && offer.PreferHardware && offer.Efficient {
					score += 4
				} else {
					score += map[string]int{"h265": 3, "av1": 2, "h264": 1}[enc.Codec]
				}
			} else {
				// Real-time software HEVC/AV1 encoding can itself become the bottleneck.
				score += map[string]int{"h264": 3, "h265": 2, "av1": 1}[enc.Codec]
			}
			if score > best {
				selected, best = enc, score
			}
		}
	}
	if best < 0 {
		return selected, nil, errNoEncoder
	}
	var alternatives []string
	for _, offer := range h.Decoders {
		if supported[offer.Codec] && offer.Codec != selected.Codec {
			alternatives = append(alternatives, offer.Codec)
		}
	}
	return selected, alternatives, nil
}

// codecString describes the actual stream, including changes after rotation.
// H.26x chunks are Annex B, AV1 chunks contain low-overhead OBUs.
func codecString(codec string, data []byte) (string, error) {
	if codec == "av1" {
		// Android emits an AV1CodecConfigurationRecord in the codec-config buffer.
		if len(data) < 4 || data[0] != 0x81 {
			return "", errors.New("invalid av1C")
		}
		depth := 8
		if data[2]&64 != 0 {
			depth = 10
			if data[2]&32 != 0 {
				depth = 12
			}
		}
		return fmt.Sprintf("av01.%d.%02d%c.%02d", data[1]>>5, data[1]&31, "MH"[data[2]>>7], depth), nil
	}
	for len(data) > 0 {
		i := bytes.Index(data, []byte{0, 0, 1})
		if i < 0 {
			break
		}
		data = data[i+3:]
		if len(data) < 4 {
			break
		}
		if codec == "h264" && data[0]&31 == 7 {
			return fmt.Sprintf("avc1.%02X%02X%02X", data[1], data[2], data[3]), nil
		}
		if codec != "h265" || (data[0]>>1)&63 != 33 {
			continue
		}
		// SPS: NAL header (2), sub-layer flags (1), profile_tier_level (12).
		// Remove emulation-prevention bytes before reading the fixed fields.
		var p [12]byte
		j := 0
		for k := 3; k < len(data) && j < len(p); k++ {
			if data[k-2] == 0 && data[k-1] == 0 {
				if data[k] == 3 {
					continue
				}
				if data[k] == 1 {
					break
				}
			}
			p[j] = data[k]
			j++
		}
		if j < len(p) {
			break
		}
		space := []string{"", "A", "B", "C"}[p[0]>>6]
		level := fmt.Sprintf("hvc1.%s%d.%X.%c%d", space, p[0]&31, bits.Reverse32(be.Uint32(p[1:5])), "LH"[(p[0]>>5)&1], p[11])
		for _, b := range bytes.TrimRight(p[5:11], "\x00") {
			level += fmt.Sprintf(".%02X", b)
		}
		return level, nil
	}
	return "", fmt.Errorf("%s sequence parameter set missing", codec)
}
