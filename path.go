package main

import (
	"context"
	"sync"
	"time"

	"github.com/quic-go/quic-go"
)

// WebTransport owns the streams. Keep only the connection for this
// session so a new operator never inherits a previous path's samples.
type mediaPathKey struct{}

func withMediaPath(ctx context.Context, conn *quic.Conn) context.Context {
	return context.WithValue(ctx, mediaPathKey{}, conn)
}

func mediaConn(ctx context.Context) *quic.Conn {
	conn, _ := ctx.Value(mediaPathKey{}).(*quic.Conn)
	return conn
}

func mediaPath(ctx context.Context) *pathDelay {
	conn := mediaConn(ctx)
	if conn == nil {
		return &pathDelay{}
	}
	return &pathDelay{stats: conn.ConnectionStats}
}

// Relay-to-device hints convey path measurements. Normal delivery
// reports continue even if these datagrams are lost.
const (
	queueHint     byte = 0x72
	windowHint    byte = 0x73
	maxWindowRate      = 48_000_000 // Above every supported video and audio budget.
)

// Bound the drain to less than the shortest delta write deadline. Only
// video waits. Audio datagrams and control keep moving in both directions.
const burstPause = 38 * time.Millisecond

func pauseVideo(ctx context.Context, duration time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(duration):
	}
}

// Sample on media writes only. The two relay lanes share one connection.
// A route change or idle screen starts a new baseline.
type pathDelay struct {
	mu                 sync.Mutex
	stats              func() quic.ConnectionStats
	last, quiet        time.Time
	base, latest, peak time.Duration
	excess             time.Duration
	brake              bool
	window, lost       uint64
}

func (p *pathDelay) inspect(ctx context.Context) (bool, uint32) {
	if p.stats == nil || !p.mu.TryLock() {
		return false, 0
	}
	defer p.mu.Unlock()
	now := time.Now()
	if now.Sub(p.last) < 7*time.Millisecond {
		return false, 0
	}
	q := p.stats()
	lost := p.lost
	rate := p.afterLoss(now, q)
	rising := p.sample(now, q.LatestRTT, q.SmoothedRTT)
	if p.brake {
		// At 120 FPS two more frames can fill the path before the next
		// ACK confirms a sudden rise. Give those ACKs time to catch up.
		pauseVideo(ctx, 16*time.Millisecond)
		q = p.stats()
		rising = p.sample(time.Now(), q.LatestRTT, q.SmoothedRTT)
	}
	// A batch of delayed ACKs can raise both RTT readings at once.
	// Check for recovery within the drain budget. The more delay
	// already accrued, the less we can wait for a fresh ACK.
	check := burstPause - (q.LatestRTT - p.base)
	if rising && q.PacketsLost <= lost && check > 0 {
		pauseVideo(ctx, min(16*time.Millisecond, check))
		next := p.stats()
		if next.PacketsLost <= q.PacketsLost && next.LatestRTT > 0 && next.LatestRTT-p.base < 12*time.Millisecond {
			p.quiet = time.Time{}
			return false, rate
		}
	}
	return rising, rate
}

// Estimate on a fresh loss that actually contracted the QUIC window.
// Ignore old samples from an idle connection or a different path.
func (p *pathDelay) afterLoss(now time.Time, q quic.ConnectionStats) uint32 {
	window, lost := p.window, p.lost
	p.window, p.lost = q.CongestionWindow, q.PacketsLost
	if now.Sub(p.last) > 100*time.Millisecond || q.SmoothedRTT <= 0 || q.PacketsLost <= lost ||
		q.CongestionWindow*10 > window*9 {
		return 0
	}
	rate := float64(q.CongestionWindow) * 8 / q.SmoothedRTT.Seconds()
	if rate > maxWindowRate {
		return 0
	}
	return uint32(rate)
}

func (p *pathDelay) sample(now time.Time, rtt, smooth time.Duration) bool {
	rechecked := p.brake
	p.brake = false
	if rtt <= 0 {
		return false
	}
	dt := now.Sub(p.last)
	if dt > 150*time.Millisecond {
		p.base, p.peak = smooth, rtt
		p.quiet = now.Add(400 * time.Millisecond)
		p.excess = 0
	} else {
		// Carry only growth faster than a gradual route change.
		p.excess = max(0, p.excess+rtt-p.latest-dt/3)
	}
	p.base = min(p.base+min(dt, time.Second)/200, rtt)
	// Both the latest RTT and its moving average must rise. A new
	// peak distinguishes a rapidly growing queue from a steady long
	// route or a regular IDR burst. During the 16 ms brake, ACKs can
	// pull the moving average close to the latest sample. A second
	// rising peak still confirms the queue. After a gap in writes,
	// require an earlier rise to rule out a local scheduling pause.
	growing := now.After(p.quiet) && dt <= 45*time.Millisecond && p.excess >= 8*time.Millisecond &&
		rtt-p.base >= 21*time.Millisecond && smooth-p.base >= 5*time.Millisecond &&
		rtt-p.peak >= 6*time.Millisecond && rtt-p.latest >= dt/3 &&
		(rtt-smooth > 11*time.Millisecond || rechecked && rtt-smooth >= 5*time.Millisecond) &&
		(p.latest-p.base > 5*time.Millisecond || dt <= 30*time.Millisecond && rtt-smooth > 16*time.Millisecond)
	p.brake = !growing && now.After(p.quiet) && dt <= 20*time.Millisecond &&
		p.latest-p.base < 12*time.Millisecond && rtt-p.base >= 8*time.Millisecond &&
		rtt-p.peak >= 4*time.Millisecond && rtt-smooth >= 4*time.Millisecond &&
		smooth-p.base >= 2*time.Millisecond && p.excess >= 2*time.Millisecond
	p.peak = max(rtt, p.peak-dt/100)
	p.last, p.latest = now, rtt
	if growing {
		p.quiet = now.Add(time.Second)
	}
	return growing
}
