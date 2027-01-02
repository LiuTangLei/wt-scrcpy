package main

import (
	"fmt"
	"log"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/quic-go/quic-go"
)

// Keep fixed-size distributions on the USB host only. Percentiles saturate
// at one second, while the peak preserves the full size of a long stall.
type timingSamples struct {
	ms    [1001]uint32
	count int64
	peak  int
}

func (s *timingSamples) add(d time.Duration) {
	ms := int(d.Round(time.Millisecond).Milliseconds())
	s.ms[min(ms, len(s.ms)-1)]++
	s.peak = max(s.peak, ms)
	s.count++
}

func (s *timingSamples) percentile(p int64) int {
	target := (s.count*p + 99) / 100
	for ms, n := range s.ms {
		target -= int64(n)
		if target <= 0 {
			return ms
		}
	}
	return s.peak
}

func (s *timingSamples) String() string {
	if s.count == 0 {
		return "-"
	}
	return fmt.Sprintf("%d/%d/%d", s.percentile(50), s.percentile(95), s.peak)
}

// Only validated delivery counters enter the summary. A short interval
// includes a held finger or the 750 ms after lift/scroll. A stationary
// picture can legitimately produce few frames, even inside this window.
type activeWindow struct {
	active                 time.Duration
	captured               uint64
	received, drawn, bytes int64
}

func (w *activeWindow) add(dt time.Duration, produced uint64, prev, d delivery) {
	w.active += dt
	w.captured += produced
	w.received += d.Received - prev.Received
	w.drawn += d.Drawn - prev.Drawn
	w.bytes += d.Bytes - prev.Bytes
}

func (w *activeWindow) fps() string {
	seconds := w.active.Seconds()
	if seconds == 0 {
		return "-"
	}
	return fmt.Sprintf("%.1f/%.1f/%.1f", float64(w.captured)/seconds, float64(w.received)/seconds, float64(w.drawn)/seconds)
}

func (w *activeWindow) summary(name string) string {
	if w.active == 0 {
		return ""
	}
	seconds := w.active.Seconds()
	return fmt.Sprintf(" %s=%.2fs,%sfps,%.2fMbps", name, seconds, w.fps(), float64(w.bytes)*8/(1e6*seconds))
}

// Compare continuous foreground playback at the two frame rates separately.
// These estimates never feed congestion control or contact expiry.
type pacingSample struct {
	DurationMS, Drawn, Ticks, Updated         int
	HostGaps, ReceiveGaps, DrawGaps, TickGaps int
	Over25MS, Over42MS, UpdateMaxMS           int
}

type pacingTotals struct {
	ms, drawn, ticks, updated, peak           int64
	host, receive, draw, tick, over25, over42 int64
}

type pacingWindow struct {
	normal, fast pacingTotals
}

func (w *pacingWindow) add(p pacingSample) {
	if p.DurationMS < 800 || p.DurationMS > 1250 || p.Ticks < 1 || p.Ticks > 400 ||
		p.Updated < 1 || p.Updated > 160 || p.Over42MS > p.Over25MS ||
		p.UpdateMaxMS < 0 || p.UpdateMaxMS > 65535 {
		return
	}
	for _, n := range []int{p.HostGaps, p.ReceiveGaps, p.DrawGaps, p.TickGaps, p.Over25MS, p.Over42MS} {
		if n < 0 || n > 60 {
			return
		}
	}
	t := &w.normal
	if p.Drawn >= 100 && p.Drawn <= 140 {
		t = &w.fast
	} else if p.Drawn < 50 || p.Drawn > 70 {
		return
	}
	t.ms += int64(p.DurationMS)
	t.drawn += int64(p.Drawn * p.DurationMS)
	t.ticks += int64(p.Ticks)
	t.updated += int64(p.Updated * p.DurationMS)
	t.host += int64(p.HostGaps)
	t.receive += int64(p.ReceiveGaps)
	t.draw += int64(p.DrawGaps)
	t.tick += int64(p.TickGaps)
	t.over25 += int64(p.Over25MS)
	t.over42 += int64(p.Over42MS)
	t.peak = max(t.peak, int64(p.UpdateMaxMS))
}

func (t *pacingTotals) summary(rate int) string {
	if t.ms == 0 {
		return ""
	}
	seconds := float64(t.ms) / 1000
	return fmt.Sprintf(" near%d=%.2fs,%.1f/%.1f/%.1ffps gaps%d_25ms=%d/%d/%d/%d/%d gaps%d_42ms=%d peak%d_ms=%d",
		rate, seconds, float64(t.drawn)/float64(t.ms), float64(t.ticks)/seconds, float64(t.updated)/float64(t.ms),
		rate, t.host, t.receive, t.draw, t.tick, t.over25, rate, t.over42, rate, t.peak)
}

func (w *pacingWindow) summary() string {
	return w.normal.summary(60) + w.fast.summary(120)
}

type sessionStats struct {
	pacing pacingWindow
	activeWindow
	fast, balanced, detail  activeWindow
	drag                    activeWindow
	moved, prevMoved        bool
	reasons                 map[string]int
	resizes                 int
	firstProbe, firstReport time.Duration
	firstDraw, hiddenSince  time.Duration
	activitySignals         int
	quality                 profile
	conn                    *quic.Conn
	rtt, hop, loop, queued  timingSamples
	minEdge, maxEdge        int
	edgeTime                [3]time.Duration
}

func (s *sessionStats) sample(dt time.Duration, produced uint64, prev, d delivery, lag time.Duration, queueUS int64, edge int) {
	s.activeWindow.add(dt, produced, prev, d)
	// Use the selected preset even if adaptive sizing temporarily
	// coincides with another preset's resolution.
	switch s.quality {
	case profiles["fast"]:
		s.fast.add(dt, produced, prev, d)
	case profiles["balanced"]:
		s.balanced.add(dt, produced, prev, d)
	case profiles["detail"]:
		s.detail.add(dt, produced, prev, d)
	}
	if d.RTT > 0 {
		s.rtt.add(time.Duration(d.RTT) * time.Millisecond)
	}
	// Only the currently attached peer. With a relay, this is the
	// uplink. ACKs and control pongs are not paired observations.
	if s.conn != nil {
		if rtt := s.conn.ConnectionStats().LatestRTT; rtt > 0 {
			s.hop.add(rtt)
		}
	}
	// The loop starts after encoding, ends at the host on feedback
	// and excludes the browser's time holding the complete frame.
	if d.Mark > prev.Mark {
		s.loop.add(lag)
	}
	if produced > 0 {
		s.queued.add(time.Duration(queueUS) * time.Microsecond)
		if edge > 0 {
			if s.minEdge == 0 || edge < s.minEdge {
				s.minEdge = edge
			}
			s.maxEdge = max(s.maxEdge, edge)
			// Sample delivered capture geometry, including the time between
			// a new size request and the first frame at that size.
			switch {
			case edge <= 1024:
				s.edgeTime[0] += dt
			case edge <= 1600:
				s.edgeTime[1] += dt
			default:
				s.edgeTime[2] += dt
			}
		}
	}
}

func (s *sessionStats) edges() string {
	if s.minEdge == 0 {
		return "-"
	}
	return fmt.Sprintf("%d/%d", s.minEdge, s.maxEdge)
}

func (s *sessionStats) changes() string {
	if len(s.reasons) == 0 {
		return "-"
	}
	var parts []string
	for _, reason := range slices.Sorted(maps.Keys(s.reasons)) {
		parts = append(parts, reason+":"+strconv.Itoa(s.reasons[reason]))
	}
	return strings.Join(parts, ",")
}

func observedMS(d time.Duration) string {
	if d == 0 {
		return "-"
	}
	return strconv.FormatInt(d.Milliseconds(), 10)
}

func (s *sessionStats) report(m *mirror, clock *videoClock, r *rateControl, end string) {
	elapsed := time.Since(clock.start)
	lastReport := "-"
	if r.checked != 0 {
		lastReport = strconv.FormatInt((elapsed - r.checked).Milliseconds(), 10)
	}
	var hiddenMS int64
	if s.hiddenSince != 0 {
		hiddenMS = (elapsed - s.hiddenSince).Milliseconds()
	}
	log.Printf("session stats codec=%s limit=%d duration=%.1fs frames=%d/%d/%d drops=%d burst_drops=%d adjustments=%d active=%.2fs active_fps=%s rtt_ms=%s host_quic_ms=%s frame_loop_ms=%s capture_queue_ms=%s capture_edge_px=%s%s%s%s%s"+
		" capture_edge_ms=%d/%d/%d triggers=%s resizes=%d source_frames=%d first_source_ms=%s first_probe_ms=%s first_report_ms=%s"+
		" first_draw_report_ms=%s report_age_ms=%s end=%s hidden=%t hidden_ms=%d activity_signals=%d%s",
		m.encoder.Codec, m.fps, elapsed.Seconds(), r.captured, r.previous.Received, r.previous.Drawn, r.drops, clock.burstDrops.Load(), r.changes,
		s.active.Seconds(), s.fps(), &s.rtt, &s.hop, &s.loop, &s.queued, s.edges(),
		s.fast.summary("fast"), s.balanced.summary("balanced"), s.detail.summary("detail"), s.drag.summary("drag"),
		s.edgeTime[0].Milliseconds(), s.edgeTime[1].Milliseconds(), s.edgeTime[2].Milliseconds(),
		s.changes(), s.resizes, clock.frames.Load(), observedMS(time.Duration(clock.firstSource.Load())*time.Microsecond),
		observedMS(s.firstProbe), observedMS(s.firstReport), observedMS(s.firstDraw), lastReport, end, clock.hideAt.Load() != 0, hiddenMS, s.activitySignals, s.pacing.summary())
}
