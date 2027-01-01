package main

import (
	"fmt"
	"log"
	"time"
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
type sessionStats struct {
	active            time.Duration
	captured          uint64
	received, drawn   int64
	rtt, loop, queued timingSamples
}

func (s *sessionStats) sample(dt time.Duration, produced uint64, prev, d delivery, lag time.Duration, queueUS int64) {
	s.active += dt
	s.captured += produced
	s.received += d.Received - prev.Received
	s.drawn += d.Drawn - prev.Drawn
	if d.RTT > 0 {
		s.rtt.add(time.Duration(d.RTT) * time.Millisecond)
	}
	// The loop starts after encoding, ends at the host on feedback
	// and excludes the browser's time holding the complete frame.
	if d.Mark > prev.Mark {
		s.loop.add(lag)
	}
	if produced > 0 {
		s.queued.add(time.Duration(queueUS) * time.Microsecond)
	}
}

func (s *sessionStats) report(m *mirror, clock *videoClock, r *rateControl) {
	if r.previous.Mark == 0 {
		return
	}
	seconds := s.active.Seconds()
	fps := "-"
	if seconds > 0 {
		fps = fmt.Sprintf("%.1f/%.1f/%.1f", float64(s.captured)/seconds, float64(s.received)/seconds, float64(s.drawn)/seconds)
	}
	log.Printf("session stats codec=%s limit=%d duration=%.1fs frames=%d/%d/%d drops=%d burst_drops=%d adjustments=%d active=%.2fs active_fps=%s rtt_ms=%s frame_loop_ms=%s capture_queue_ms=%s",
		m.encoder.Codec, m.fps, time.Since(clock.start).Seconds(), r.captured, r.previous.Received, r.previous.Drawn, r.drops, clock.burstDrops.Load(), r.changes,
		seconds, fps, &s.rtt, &s.loop, &s.queued)
}
