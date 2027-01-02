package main

import "time"

// The browser echoes the source timestamp of the newest complete frame and
// the time it held that sample. No wall-clock sync or knowledge of the network
// topology is required. These are observations, never encoder commands.
type delivery struct {
	Mark        int64
	HeldMS      int
	Bytes       int64
	Received    int64
	Drawn       int64
	RTT         int
	TransferBps int
}

// Delivery samples can skip or overtake one another. Send cumulative
// counters in network order, independently of reliable input.
const feedbackSize = 56

type feedback struct {
	delivery
	contact, sequence uint32
	untilUS           int64
}

func readFeedback(data []byte) feedback {
	return feedback{
		delivery: delivery{
			Mark: int64(be.Uint64(data)), Bytes: int64(be.Uint64(data[8:])),
			Received: int64(be.Uint64(data[16:])), Drawn: int64(be.Uint64(data[24:])),
			HeldMS: int(be.Uint16(data[32:])), RTT: int(be.Uint16(data[34:])),
			TransferBps: int(be.Uint32(data[36:])),
		},
		contact: be.Uint32(data[40:]), sequence: be.Uint32(data[44:]),
		untilUS: int64(be.Uint64(data[48:])),
	}
}

type rateControl struct {
	stats                           *sessionStats
	limit, target                   profile
	changes                         int
	lastAdjustment                  string
	previous                        delivery
	checked, base, changed, resized time.Duration
	lastCut                         time.Duration
	captured, drops                 uint64

	stable          time.Duration
	slow, lastBps   int
	clearThrough    int64
	deltaBytes      uint64
	surgeSince      time.Duration
	overBudgetAt    time.Duration
	transferRate    int
	transferRateAt  time.Duration
	congestionMark  int64
	congestionSince time.Duration
	congestionBytes int64
	flushed         bool

	renderStart  time.Duration
	renderBase   delivery
	decoderSince time.Duration

	fps                     int
	captureSince, tryLarger time.Duration
	captureStart            uint64
	provenEdge              int
	captureStall            bool
	producing               bool

	pressDemand, beforePress int
	pressAt                  int64
	scrollUntil              time.Duration

	// A failed bandwidth probe should not repeatedly disrupt a good picture.
	probeFrom, probeLimit int
	resumeProbing         time.Duration
	lastWindow            time.Duration
}

// A high frame rate should not reserve bandwidth the path no longer
// has. Keep the same minimum video budget at both frame rates.
const (
	initialVideoRate = 6_000_000
	minVideoRate     = 550_000
	audioReserve     = 300_000 // Two 128 kbps AAC units plus framing.
)

func newRateControl(q profile, fps int) *rateControl {
	limit := q.forFPS(fps)
	return &rateControl{limit: limit, target: limit.initial(), fps: fps}
}

// An untested link can start Ultra at full resolution using the same
// wire budget as Balanced at 120. Extra capacity improves quantization
// without making that extra bitrate a requirement for native pixels.
func (q profile) initial() profile {
	q.bitrate = min(q.bitrate, initialVideoRate)
	return q
}

// The first complete frame has its own arrival report, before the
// decoder starts. A cold QUIC connection can need extra ACKs even on
// a wide path. Require at least two extra round trips and 70 ms of
// excess delay. Never extrapolate from a small key or a missed report.
func (r *rateControl) firstRate(d delivery, lag time.Duration, audio bool) int {
	rate := r.target.bitrate
	rtt := time.Duration(d.RTT) * time.Millisecond
	transfer := lag - rtt
	if d.Received != 1 || d.RTT == 0 || d.Bytes < 10_000 || d.Bytes > 9<<20 ||
		transfer < max(70*time.Millisecond, 2*rtt) {
		return rate
	}
	// Leave one fifth of the measured rate for bursts and framing.
	budget := int(d.Bytes * 6_400_000 / transfer.Microseconds())
	if audio {
		budget -= audioReserve
	}
	if budget >= rate*9/10 {
		return rate
	}
	return max(minVideoRate, rate/5, budget/50_000*50_000)
}

// Count each applied target once, even when it changes both limits.
func (r *rateControl) recordChange(reason string, resize bool) {
	r.lastAdjustment = reason
	r.changes++
	if s := r.stats; s != nil {
		if s.reasons == nil {
			s.reasons = make(map[string]int)
		}
		s.reasons[reason]++
		if resize {
			s.resizes++
		}
	}
}

// A reduced Ultra stream keeps its preset even when adaptive sizing
// and bitrate coincide with Balanced.
func (r *rateControl) ultra() bool {
	return r.limit.bitrate > initialVideoRate
}

// A preset changes the ceiling. Do not discard a lower working limit or
// the measured recovery window just because the user selected more detail.
func (r *rateControl) preset(q profile, now time.Duration) (changed, resize bool) {
	next := q.forFPS(r.fps)
	r.overBudgetAt, r.provenEdge, r.pressDemand = 0, 0, 0
	limited := r.target.bitrate < r.limit.bitrate
	// A smaller preset can coincide with the temporary surface. Preserve
	// the encoder's recovery deadline through a quick down-and-up change.
	held := now < r.tryLarger
	reduced := r.target.size < r.limit.size || held
	r.limit = next
	// A healthy Fast stream is not evidence for a 30 Mbps link. Apply
	// the new size now and probe above the startup budget in place.
	next = next.initial()
	if limited {
		next.bitrate = min(next.bitrate, r.target.bitrate)
	}
	if limited || reduced {
		next.size = min(next.size, r.target.size)
		if next.size < r.limit.size && r.resized == 0 {
			r.resized = now
		}
	}
	if next == r.target {
		return false, false
	}
	r.probeFrom, r.changed = 0, now
	if next.size != r.target.size {
		resize = true
		r.captureSince, r.resized, r.stable = 0, 0, 0
		if !held {
			r.tryLarger = 0
		}
	}
	r.target = next
	r.recordChange("preset", resize)
	return true, resize
}

func (q profile) forFPS(fps int) profile {
	if fps == 120 {
		q.bitrate = q.bitrate * 3 / 2
	}
	return q
}

// A live rate update does not touch the display or the input coordinate
// system. Send a nonzero long edge only if the capture must be resized.
func (c *controller) setVideoLimits(q profile, resize bool) error {
	var cmd [7]byte
	cmd[0] = 0x70
	be.PutUint32(cmd[1:], uint32(q.bitrate))
	if resize {
		be.PutUint16(cmd[5:], uint16(q.size))
	}
	_, err := c.out.Write(cmd[:])
	if err == nil && resize {
		// Give a resize one picture-repair window. Holding off for the
		// full reset cooldown can swallow the first real recovery after
		// a lost resize key. Never shorten a previous explicit reset.
		c.lastSync = time.Now()
		if ready := c.lastSync.Add(450 * time.Millisecond); ready.After(c.refreshAfter) {
			c.refreshAfter = ready
		}
	}
	return err
}

func lowerSize(current int) int {
	for _, edge := range [...]int{2560, 2160, 1920, 1600, 1280, 1024, 800, 640} {
		if edge < current {
			return edge
		}
	}
	return current
}

// A rate that held for the full interval until the next increase
// is established, including the final step back to the ceiling.
const probeInterval = time.Second

func (r *rateControl) probing(now time.Duration) bool {
	return r.probeFrom > 0 && now-r.changed < probeInterval
}

// Reserve room for audio and a new key frame. The 120 FPS quality
// premium cannot be assumed on a newly congested path.
func (r *rateControl) repairBudget(now time.Duration, audio bool) int {
	cut := 4
	if r.fps == 120 {
		cut = 6
	}
	// A temporary reservation makes room for the first frames of a
	// swipe. Apply one path repair to the rate before that reservation.
	rate := r.target.bitrate
	if r.lastAdjustment == "contact" && now-r.changed < probeInterval {
		rate = r.beforePress
	}
	budget := rate / cut
	if audio {
		budget = budget*9/10 - audioReserve
	}
	return max(minVideoRate, budget)
}

// A sharp rise on either outgoing hop calls for a rate-only update.
// The sender can retire the old prediction chain on a deep cut while
// preserving the capture surface and the requested frame cadence.
func (r *rateControl) early(now time.Duration, src *videoClock) bool {
	if r.previous.Mark == 0 || r.target.bitrate <= minVideoRate || now < r.resumeProbing || now-r.checked > 300*time.Millisecond {
		return false
	}
	// A stalled capture or a newly enlarged surface can release a burst.
	// Allow up to 1.5 seconds to remeasure the larger pictures. Only
	// defer an isolated hint with current, clean delivery.
	// Loss, a growing queue and live rate probes still act immediately.
	enlarged := r.resized != 0 && now-r.resized < 1500*time.Millisecond && r.lastAdjustment == "recovery"
	if (r.captureStall || enlarged) && r.slow == 0 && r.stable != 0 && now-r.checked <= 100*time.Millisecond && !r.probing(now) {
		return false
	}
	// A native key can occupy several frame intervals. On a recently
	// clean path, trim the rate in place instead of adding another key.
	// Delivery feedback can still retire a genuinely blocked group.
	key := src.keyAt.Load()
	keyAge := now - time.Duration(key)*time.Microsecond
	if r.ultra() && key > 0 && keyAge >= 0 && keyAge < 80*time.Millisecond &&
		r.stable != 0 && r.slow == 0 && !r.probing(now) && (r.lastWindow == 0 || now-r.lastWindow >= time.Second) {
		r.target.bitrate = max(minVideoRate, r.target.bitrate*7/10)
		r.resumeProbing = now + 1500*time.Millisecond
		r.flushed = false
	} else if r.probing(now) && r.probeLimit != 0 {
		// Roll back a cautious retry at a known bottleneck. A full-speed
		// climb below makes no assumption about the last usable rate.
		r.probeLimit = r.probeFrom
		r.target.bitrate = max(minVideoRate, r.probeFrom*95/100)
		r.resumeProbing = now + 4*time.Second
		r.flushed = false
	} else {
		// Neither a first press nor an idle reduction has tested the
		// path under motion. Accept the first real queue signal.
		resumed := r.lastAdjustment == "still" && src.repeatBytes.Load() == 0
		if r.probeFrom == 0 && now-r.changed < probeInterval && !resumed && r.lastAdjustment != "contact" {
			return false
		}
		prior := r.target.bitrate
		r.target.bitrate = r.repairBudget(now, src.audio)
		r.probeLimit = r.target.bitrate * 5 / 4
		r.resumeProbing = now + 3*time.Second
		r.flushed = r.target.bitrate*2 <= prior
	}
	r.changed, r.lastCut = now, now
	r.recordChange("path", false)
	r.stable, r.probeFrom = 0, 0
	return true
}

// The reported frame rate can be low on a still screen. Reduce pixels
// only if a stream of fresh frames also shows a sustained queue before
// transport. Give short bursts more time to clear than a large backlog.
func (r *rateControl) captureRate(now, dt time.Duration, frames uint64, queueUS int64, edge int) float64 {
	if dt > 300*time.Millisecond || queueUS < 65_000 || edge > r.target.size {
		r.captureSince = 0
		return 0
	}
	if r.captureSince == 0 {
		r.captureSince, r.captureStart = now, frames
		return 0
	}
	window := now - r.captureSince
	count := frames - r.captureStart
	wait := 1500 * time.Millisecond
	if queueUS >= 250_000 {
		wait = 300 * time.Millisecond
	} else if queueUS >= 150_000 {
		wait = 500 * time.Millisecond
	}
	if count < 9 || window < wait {
		return 0
	}
	return float64(count) / window.Seconds()
}

// Avoid an extra reset at 640 only if a quarter second is already
// queued and the pixel budget cannot sustain even 512 at the target FPS.
func (r *rateControl) captureSize(active int, rate float64, queueUS int64) int {
	budget := float64(active*active) * rate
	if active <= 640 || queueUS >= 250_000 && budget <= float64(512*512*r.fps) {
		return min(active, 512)
	}
	size := lowerSize(active)
	for size > 640 && float64(size*size*r.fps) > budget {
		size = lowerSize(size)
	}
	return size
}

// Take at most one opportunity to clean up prediction artifacts while the
// encoder is still repeating the final image. Discard it on contact, a new
// picture or delivery pressure. Never restart capture to improve still text.
func (r *rateControl) refineStill(now time.Duration, src *videoClock, idle bool) bool {
	mark := src.refine.Swap(0)
	// A full-resolution intra frame can replace an already sharp final
	// picture with a coarser one and queue hundreds of kilobytes before
	// the next gesture. Leave Ultra's prediction chain intact.
	if r.ultra() {
		return false
	}
	age := now.Microseconds() - mark
	return mark > 0 && idle && mark == src.latest.Load() && age >= 0 && age < 100_000 &&
		r.target.bitrate == r.limit.bitrate && r.slow == 0 && r.decoderSince == 0 && !r.flushed && !src.flush.Load()
}

// A reduced Ultra surface can return from 1024 to 2400 in one restart.
// A fresh measurement with 50% headroom over startup also allows a
// direct return from 640 to 2400. Keep encoder retries gradual.
func (r *rateControl) directRecovery() bool {
	if r.tryLarger != 0 {
		// A smaller surface can have worse capture latency. On the
		// first mild retry, skip that tier only if the original display
		// ran at speed and fresh payloads have room for it again.
		return r.provenEdge == r.limit.size && r.limit.size <= 4*r.target.size &&
			r.transferRateAt > max(r.lastCut, r.resized) && r.transferRate >= initialVideoRate*3/2
	}
	growth := 3
	if r.ultra() {
		if 2*r.limit.size <= 5*r.target.size {
			return true
		}
		growth = 4
	}
	return r.limit.size <= growth*r.target.size && r.transferRateAt > max(r.lastCut, r.resized) &&
		r.transferRate >= r.limit.initial().bitrate*3/2
}

// Scale the Ultra budget from 6 Mbps at 3200 to 4.5 Mbps at 2400.
// Keep it above the reduction threshold and leave encoder retries alone.
func (r *rateControl) nativeRate() int {
	rate := r.limit.initial().bitrate
	if r.ultra() && r.tryLarger == 0 {
		return max(rate*3/4, int(int64(rate)*int64(r.limit.size)/int64(profiles["detail"].size)))
	}
	return rate
}

func (r *rateControl) recoverySize() int {
	// A clear network need not mean that a busy encoder can immediately
	// sustain a fourfold jump in pixel count. Use a single tier when
	// the larger display has no recent track record.
	size := r.limit.size
	fullSizeRate := r.nativeRate()
	if r.tryLarger != 0 && r.target.bitrate < fullSizeRate {
		return r.target.size
	}
	if r.target.bitrate >= fullSizeRate && r.directRecovery() {
		return size
	}
	budget := int64(size*size) * int64(r.target.bitrate)
	for size > r.target.size {
		step := r.tryLarger == 0 || size <= 640 || lowerSize(size) <= r.target.size
		if step && size < 2*r.target.size && int64(size*size)*int64(fullSizeRate) <= budget {
			return size
		}
		if size <= 640 {
			break
		}
		size = lowerSize(size)
	}
	return r.target.size
}

// Motion reports stop on a reader's still page. Once the same cooldowns
// have expired, use a foreground heartbeat to recover some detail. Both
// sides must agree on the last frame and the current size must have worked.
func (r *rateControl) recoverStill(now time.Duration, src *videoClock, drawn int64) bool {
	if r.target.size >= r.limit.size || r.resized == 0 ||
		now < r.scrollUntil || now < r.tryLarger || now-max(r.resized, r.changed) < 5*time.Second || src.hideAt.Load() != 0 ||
		drawn <= 0 || drawn != r.previous.Mark || drawn != src.latest.Load() || r.previous.HeldMS < 750 ||
		now.Microseconds()-r.previous.Mark < 1_500_000 || int(src.longEdge.Load()) != r.target.size ||
		src.flush.Load() || src.windowRate.Load() != 0 || src.captureUS.Load() >= 65_000 {
		return false
	}
	size := r.recoverySize()
	if size == r.target.size {
		return false
	}
	r.target.size = size
	r.resized, r.changed, r.captureSince, r.probeFrom = now, now, 0, 0
	r.recordChange("recovery", true)
	return true
}

// A small surface can build a deep encoder queue when the network
// recovers and admits native bitrates. The initial budget already
// covers a full-size retry. Spend additional capacity on pixels first.
func (r *rateControl) bitrateLimit(size int) int {
	if size < r.limit.size && size < profiles["balanced"].size {
		return r.limit.initial().bitrate
	}
	return r.limit.bitrate
}

// Video payloads cross both hops. Three recent samples with room
// to spare can accelerate recovery without sending a test burst. Probe
// cautiously near that estimate, and never raise the user's FPS limit.
func (r *rateControl) increase(now time.Duration, transferBps int, audio, hold bool) int {
	rate, limit := r.target.bitrate, r.bitrateLimit(r.target.size)
	wait := probeInterval
	// Let a clean first transfer establish full-size quality sooner.
	// Keep the entire observation window for every subsequent probe.
	if r.ultra() && r.target.size == r.limit.size && rate == initialVideoRate &&
		r.changes == 0 && r.lastWindow == 0 && !hold && transferBps >= 2*rate {
		wait /= 2
	}
	if rate >= limit || r.stable == 0 || now-r.changed < wait {
		return rate
	}
	// Native motion can briefly spend much more than its target. Keep
	// an extra margin above startup, without slowing recovery below it.
	boost := r.ultra() && rate >= initialVideoRate
	// After a pause, a recent estimate can still warn against an
	// unmeasured increase. Only use it for a fast climb during the
	// first second and below the initial budget.
	fresh := transferBps > 0
	if !fresh && r.transferRateAt > r.lastCut && now-r.transferRateAt < 3*time.Second {
		transferBps = r.transferRate
		fresh = rate < r.limit.initial().bitrate && now-r.transferRateAt < time.Second
	}
	estimate := transferBps * 8 / 10
	if r.ultra() && estimate > initialVideoRate {
		estimate = max(initialVideoRate, transferBps*2/3)
	}
	if audio {
		estimate -= audioReserve
	}
	// Short bursts can overstate the sustained rate immediately
	// after a cut. Spend half the measured headroom during cooldown.
	// A fully recovered path can still support a twofold step.
	if now < r.resumeProbing && estimate > rate {
		estimate = rate + (estimate-rate)/2
	}
	if fresh && (r.lastWindow == 0 || now-r.lastWindow >= 3*time.Second) && now-r.stable >= wait && estimate*4 >= rate*5 {
		// When recent transfers can already carry the original display,
		// allow a larger step up to its budget. Test the rate in place
		// before replacing the surface. Never accelerate a failed probe.
		step := 2 * rate
		if r.ultra() && r.target.size < r.limit.size && r.tryLarger == 0 &&
			now >= r.resumeProbing && r.transferRateAt > max(r.lastCut, r.resized) {
			if native := r.nativeRate(); estimate >= native && transferBps >= native*3/2 {
				step = max(step, min(4*rate, native))
			}
		}
		r.probeFrom, r.resumeProbing = rate, 0
		r.probeLimit = min(limit, step, estimate/50_000*50_000)
		return r.probeLimit
	}
	// At native size a healthy, measured path can support one smaller
	// step above the initial burst reserve. Keep a quarter for variation
	// and never test the smaller reserve under a finger or after a cut.
	if boost && fresh && !hold && estimate <= rate && r.target.size == r.limit.size &&
		now-r.stable >= 2*time.Second && now-max(r.lastCut, r.lastWindow) >= 3*time.Second {
		budget := transferBps * 3 / 4
		if audio {
			budget -= audioReserve
		}
		if budget >= rate+rate/20 {
			r.probeFrom, r.probeLimit = rate, rate
			return min(limit, rate+rate/10, budget/50_000*50_000)
		}
	}
	// Beyond the startup budget, respect a current measurement. Smaller
	// pictures and a reduced budget can still retry after four seconds.
	if hold || now-r.stable < 2*time.Second || transferBps > 0 && estimate <= rate && (boost || now-r.changed < 4*time.Second) {
		return rate
	}
	r.probeFrom = rate
	step := max(90000, rate/4)
	if transferBps > 0 {
		r.probeLimit = rate
	}
	if r.probeLimit > 0 {
		if rate*10 >= r.probeLimit*11 {
			r.probeLimit = 0
		} else if rate+step >= r.probeLimit {
			step = max(80000, rate/10)
		}
	}
	return min(limit, rate+step)
}

// Use bytes at the encoder exit. Delivered bytes alone can hide excess
// demand precisely when packets start to queue. Exclude keys so one large
// picture cannot qualify, and expire estimates from before a pause.
func (r *rateControl) surge(now, dt time.Duration, bps float64, produced uint64, transferBps int) bool {
	if transferBps > 0 {
		r.transferRate, r.transferRateAt = transferBps, now
	} else if now-r.transferRateAt > 3*time.Second {
		r.transferRate = 0
	}
	rate := r.target.bitrate
	if !r.ultra() || dt > 125*time.Millisecond || produced < 3 || bps <= float64(rate)*1.25 ||
		rate >= initialVideoRate/2 && bps < float64(r.transferRate)*0.7 {
		r.surgeSince = 0
		return false
	}
	if r.surgeSince == 0 {
		r.surgeSince = now - dt
		return false
	}
	return now-r.surgeSince >= 90*time.Millisecond
}

// A 120 FPS encoder may keep the last 60 FPS byte budget per picture
// for the first few frames of a swipe. Estimate that load from deltas
// before contact. A key, a sparse source or stale feedback cannot arm it.
func (r *rateControl) trackMotion(dt time.Duration, produced, bytes uint64, idle bool) {
	if r.fps != 120 || !r.ultra() || dt > 125*time.Millisecond {
		r.pressDemand = 0
		return
	}
	hz := produced * uint64(time.Second) / uint64(dt)
	if !idle || produced < 2 || hz < 40 || hz > 84 {
		r.pressDemand = 0
		return
	}
	load := int(min(2*maxWindowRate, bytes*8*120/produced))
	if r.pressDemand != 0 {
		load = (2*r.pressDemand + load) / 3
	}
	r.pressDemand = load
}

// Reserve headroom only after the first down is on the control socket.
// A saturated measurement gives no upper bound on the path.
func (r *rateControl) startMotion(now time.Duration, src *videoClock) bool {
	rate, capacity := r.target.bitrate, r.previous.TransferBps
	if r.pressDemand <= rate*3/2 || capacity <= 0 || capacity >= maxWindowRate || r.pressDemand < capacity ||
		rate <= initialVideoRate || r.target.size != r.limit.size || r.slow != 0 || r.flushed ||
		now-r.checked > 100*time.Millisecond || now-max(r.lastCut, r.resized) < 500*time.Millisecond ||
		now < r.scrollUntil || now < r.resumeProbing || src.fastAt.Load() < r.pressAt {
		return false
	}
	r.beforePress, r.pressDemand, r.pressAt = rate, 0, now.Microseconds()
	r.target.bitrate = max(initialVideoRate, rate/2, min(rate*7/10, capacity/2))
	r.changed, r.lastCut, r.stable, r.probeFrom = now, now, 0, 0
	r.recordChange("contact", false)
	return true
}

// Two large 100 ms repeats can precede an oversized first frame when
// motion resumes. Keep the current picture and adjust only the bitrate.
func (r *rateControl) afterRepeats(now time.Duration, repeatBytes uint32) int {
	rate := r.target.bitrate
	if repeatBytes == 0 || !r.ultra() || rate < initialVideoRate ||
		now-r.changed < 500*time.Millisecond || r.transferRate >= r.limit.bitrate {
		return rate
	}
	// Skip repeats that take at most 4 ms at the measured rate.
	bits := int64(repeatBytes) * 8
	if bits*250 <= int64(r.transferRate) {
		return rate
	}
	// At 120 FPS even an ordinary frame can take over 4 ms to
	// transfer. Keep its budget when the path has at least 50%
	// headroom. At 60 FPS the same test would admit twice the burst.
	if r.fps == 120 && r.transferRate >= rate*3/2 && bits*int64(r.fps) <= int64(rate) {
		return rate
	}
	// Above 1.5 nominal frame budgets, reserve more headroom. The
	// cap is one quarter of measured capacity, bounded to 3–6 Mbps.
	if bits*int64(r.fps)*2 > int64(rate)*3 {
		return min(initialVideoRate, rate*7/10, max(initialVideoRate/2, r.transferRate/4))
	}
	if r.transferRate > 0 {
		return initialVideoRate
	}
	return rate
}

// observe runs on the input loop. About twenty reports per second are
// expected. A busy encoder, a silent screen and a backed-up network require
// different responses. FPS is never part of an adjustment.
func (r *rateControl) observe(now time.Duration, src *videoClock, d delivery, idleHands bool) (changed, resize bool) {
	dt := now - r.checked
	latest := src.latest.Load()
	if dt < 30*time.Millisecond || d.Mark <= 0 || d.Mark > latest ||
		d.HeldMS < 0 || d.HeldMS > 2000 || d.RTT < 0 || d.RTT > 10000 ||
		d.TransferBps < 0 || d.TransferBps > maxWindowRate ||
		d.Bytes < 0 || d.Bytes > 1<<50 || d.Received < 0 || d.Received > 1<<44 ||
		d.Drawn < 0 || d.Drawn > d.Received || d.Mark < r.previous.Mark ||
		d.Received < r.previous.Received || d.Drawn < r.previous.Drawn || d.Bytes < r.previous.Bytes {
		return false, false
	}
	// Nothing was waiting for delivery when the reader had the latest
	// picture. A swipe after a still screen must not charge the idle
	// interval to a frame that has only just entered the network.
	if d.Mark == latest {
		r.clearThrough = now.Microseconds()
	}
	frames, drops := src.frames.Load(), src.drops.Load()
	produced, lost := frames-r.captured, drops != r.drops
	continued := r.producing && produced >= 2 && dt <= 300*time.Millisecond
	r.producing = r.previous.Mark != 0 && produced >= 2 && dt <= 300*time.Millisecond
	edge := int(src.longEdge.Load())
	queueUS := src.captureUS.Load()
	peak := src.capturePeak.Swap(0)
	captureRate := r.captureRate(now, dt, frames, queueUS, edge)
	windowRate := src.windowRate.Swap(0)
	repeatedLoss := r.lastWindow != 0 && now-r.lastWindow < time.Second
	if windowRate != 0 {
		// One fast transfer can fit the flight window even when
		// ongoing losses prevent a stream at that rate.
		r.lastWindow = now
	}
	// After 100 ms without a completed frame the field describes
	// partial delivery. Never promote a rate using a stalled frame.
	partialBps := 0
	if d.HeldMS >= 100 {
		partialBps, d.TransferBps = d.TransferBps, 0
	}
	total := src.deltaBytes.Load()
	delta := total - r.deltaBytes
	r.deltaBytes = total
	encoderBps := float64(delta) * 8 / dt.Seconds()
	surging := r.surge(now, dt, encoderBps, produced, d.TransferBps)
	r.trackMotion(dt, produced, delta, idleHands && !lost && src.keyAt.Load() <= r.checked.Microseconds())
	prev := r.previous
	r.previous, r.captured, r.drops, r.checked = d, frames, drops, now
	age := now - time.Duration(d.Mark)*time.Microsecond
	lag := max(0, age-time.Duration(d.HeldMS)*time.Millisecond)
	if s := r.stats; s != nil {
		if s.firstReport == 0 {
			s.firstReport = now
		}
		if d.Drawn > 0 && s.firstDraw == 0 {
			s.firstDraw = now
		}
		active := prev.Mark > 0 && dt <= 300*time.Millisecond && (!idleHands || now < r.scrollUntil)
		if active {
			s.sample(dt, produced, prev, d, lag, max(queueUS, peak), edge)
		}
		// Two consecutive short reports with real moves exclude held
		// contacts, taps and the tail of a fling. Skip the first interval,
		// which can include time before the gesture began.
		moving := active && dt <= 125*time.Millisecond && s.moved
		if moving && s.prevMoved {
			s.drag.add(dt, produced, prev, d)
		}
		s.prevMoved, s.moved = moving, false
	}
	if prev.Mark == 0 || dt > 2*time.Second {
		r.base = lag
		if d.RTT > 0 {
			r.base = min(r.base, time.Duration(d.RTT)*time.Millisecond)
		}
		r.stable, r.slow, r.flushed, r.lastBps = 0, 0, false, 0
		r.renderStart, r.renderBase, r.decoderSince = now, d, 0
		r.probeFrom, r.probeLimit, r.resumeProbing = 0, 0, 0
		if prev.Mark == 0 && r.changes == 0 {
			if rate := r.firstRate(d, lag, src.audio); rate < r.target.bitrate {
				r.target.bitrate = rate
				r.changed, r.lastCut = now, now
				r.recordChange("startup", false)
				return true, false
			}
		}
		return false, false
	}
	// A steady longer route slowly replaces the previous path's baseline.
	// An idle screen can legitimately have no frames at all.
	r.base = min(r.base+dt/500, lag)
	// On rotation the browser may pause feedback, then report its old
	// picture just before the receive loop catches up. For a sparse
	// stream (including MediaCodec's 10 Hz repeats), let the next
	// report confirm a backlog. A loss or busy source acts immediately.
	paused := dt > 300*time.Millisecond && d.Mark == prev.Mark && windowRate == 0 &&
		produced <= uint64(dt/(50*time.Millisecond)) && lag-r.base < 30*time.Millisecond
	received := d.Received - prev.Received
	sparse := produced == 0 || produced == 1 && dt >= 80*time.Millisecond
	// At 10–24 FPS a 50 ms report can fall between pictures, or a
	// picture can arrive one report after it was produced. Keep the
	// recovery window across a short gap, but credit only real progress.
	// Bound the gap by the host's frame clock, even on repeated reports.
	const frameGap = 150 * time.Millisecond
	if !lost && (sparse && windowRate == 0 || dt > time.Second || paused) {
		if dt > frameGap || age-r.base > frameGap || lag-r.base > 30*time.Millisecond {
			r.stable, r.slow, r.flushed, r.lastBps = 0, 0, false, 0
			r.renderStart, r.renderBase, r.decoderSince = now, d, 0
			return false, false
		}
		if received == 0 || d.Mark == prev.Mark {
			return false, false
		}
	}
	r.captureStall = peak >= 65_000 && queueUS < 65_000 || r.captureSince == now && uint64(received) > produced
	// A longer route can add the same delay to control and media
	// without reducing capacity. Allow one frame of sampling skew.
	// Do not learn a new baseline from the queue during a rate probe
	// or while recovering from a failed one.
	base := r.base
	rtt := time.Duration(d.RTT) * time.Millisecond
	progressing := received > 0 && uint64(received)*2 >= produced
	if !lost && now >= r.resumeProbing && !r.probing(now) && progressing &&
		rtt > base+20*time.Millisecond && lag-base < 120*time.Millisecond &&
		lag >= rtt-12*time.Millisecond && lag <= rtt+30*time.Millisecond {
		base = min(rtt, lag)
	}
	extra := lag - base
	previousBps := r.lastBps
	r.lastBps = int(min(float64(r.limit.bitrate), float64(d.Bytes-prev.Bytes)*8/dt.Seconds()))
	// Short reports often straddle a decode callback. Count a full
	// presentation window before attributing a deficit to the decoder.
	if now-r.renderStart >= 200*time.Millisecond {
		framesIn := d.Received - r.renderBase.Received
		progress := time.Duration(d.Mark-r.renderBase.Mark) * time.Microsecond
		if framesIn >= 5 && progress >= now-r.renderStart-15*time.Millisecond {
			r.base = base
			if r.ultra() && r.target.size == r.limit.size && r.tryLarger == 0 && r.stable > 0 &&
				now-r.stable >= time.Second && !lost && peak < 65_000 && queueUS < 30_000 &&
				float64(framesIn)*8 >= (now-r.renderStart).Seconds()*7*float64(r.fps) {
				r.provenEdge = edge
			}
		}
		if framesIn < 5 || (d.Drawn-r.renderBase.Drawn)*4 >= framesIn*3 {
			r.decoderSince = 0
		} else if r.decoderSince == 0 {
			r.decoderSince = r.renderStart
		}
		r.renderStart, r.renderBase = now, d
	}
	// Stalled video may not provide a fresh sample to time.
	// A report from before a surface reset or local overrun cannot
	// establish a network backlog during that capture gap. Count
	// all subsequent progress, and keep acting immediately on real loss.
	behind := time.Duration(latest-max(d.Mark, r.clearThrough, src.queueStart.Load()))*time.Microsecond - base
	// On lightly changing pictures a scheduling slip can outlast a frame.
	// Allow one feedback interval of jitter if even the minimum bitrate
	// covers the video in 50 ms and at least half the frames arrive.
	// A pending key still counts as pressure. A completed small key
	// need not count as a second late report.
	const lightBytes = minVideoRate / 8 / 20
	late := extra > 30*time.Millisecond
	light := late && extra <= 50*time.Millisecond && behind <= 50*time.Millisecond &&
		windowRate == 0 && delta <= lightBytes && progressing && d.Mark > prev.Mark &&
		d.Bytes > prev.Bytes && d.Bytes-prev.Bytes <= lightBytes && d.Mark >= src.keyAt.Load()
	// At high rates two consecutive reports can already show a
	// blocked frame. Require new pictures at the source and either
	// a recent path warning or a very slow incomplete payload.
	warned := r.lastAdjustment == "path" && now-r.changed <= 300*time.Millisecond
	starved := !r.flushed && r.target.bitrate > initialVideoRate && continued && received == 0 &&
		prev.HeldMS >= 40 && d.HeldMS >= 80 && behind >= 80*time.Millisecond &&
		(warned || partialBps > 0 && partialBps*4 < r.target.bitrate)
	network := lost || starved || late && !light || behind > 110*time.Millisecond
	severe := lost || extra > 120*time.Millisecond || behind > 200*time.Millisecond
	if network {
		// A stalled network can deliver several frames at once. Dropping
		// some of that burst to catch up does not imply a slow decoder.
		r.decoderSince = 0
		if r.slow == 0 {
			r.congestionMark = prev.Mark
			r.congestionSince = now - dt
			// The first moving timestamp can jump by the entire pause.
			// Exclude time the browser had already held the previous
			// picture before this window. Never advance past its start.
			if int64(prev.HeldMS) >= frameGap.Milliseconds() {
				r.congestionMark = min(prev.Mark+int64(prev.HeldMS)*1000, r.congestionSince.Microseconds())
			}
			r.congestionBytes = prev.Bytes
		}
		r.slow++
		if r.slow >= 2 || severe {
			r.stable = 0
		}
	} else {
		r.slow = 0
		if r.decoderSince != 0 {
			r.stable = 0
		} else if r.stable == 0 {
			r.stable = now
		} else if now-r.stable > time.Second {
			r.flushed = false
		}
	}
	next := r.target
	// Compare media time delivered across all consecutive delayed samples
	// to the growing queue. One 50 ms read can be dominated by an IDR.
	span := now - r.congestionSince
	advance := time.Duration(max(0, d.Mark-r.congestionMark)) * time.Microsecond
	// When a local video write has already failed, prediction is
	// broken. If delivery also fell behind by a full report, cut before
	// requesting a large replacement, even during a probe rollback.
	failedWrite := lost && !r.flushed && next.bitrate > initialVideoRate && !progressing &&
		behind >= 50*time.Millisecond && (late || d.HeldMS >= 50)
	// A small rollback delays the next increase, but cannot suppress
	// evidence that the previous rate also exceeds current capacity.
	// A complete freeze after a small path rollback has no fresh
	// transfer sample. Act on the held picture and the advancing
	// source together, before a decoder probe asks for a full-rate key.
	blocked := starved || failedWrite || (r.lastAdjustment == "path" || partialBps > 0 && partialBps*2 < next.bitrate) &&
		!r.flushed && r.slow >= 2 && received == 0 &&
		d.HeldMS >= 100 && behind >= 130*time.Millisecond && now-r.changed >= 100*time.Millisecond
	fastDrop := blocked || r.slow >= 2 && !r.flushed &&
		extra >= 55*time.Millisecond && behind > 70*time.Millisecond && advance < 2*behind && advance*3 < span*2
	severe = severe || fastDrop
	urgent := severe && !r.flushed && (r.slow >= 3 || fastDrop)
	// When the stream is still delivering most of its budget in real
	// time, let one control RTT sample corroborate a moderate rise.
	// Stalls, confirmed losses and failed probes never wait for this.
	expected := float64(next.bitrate) * span.Seconds()
	keepingUp := advance*4 >= span*3 && float64(d.Bytes-r.congestionBytes)*8 >= expected*.75
	waitForRTT := network && extra < 90*time.Millisecond && span < 1200*time.Millisecond &&
		(span < 200*time.Millisecond || keepingUp)
	cooling := now < r.resumeProbing
	hold := !severe && (cooling || waitForRTT)
	// A held picture while the source advances is different from a
	// backlog draining. Allow a smaller key frame after 200 ms of a
	// confirmed freeze, even if the last cut has not fully settled.
	stalled := r.slow >= 3 && received == 0 && d.Mark == prev.Mark && d.HeldMS >= 200 &&
		behind >= 200*time.Millisecond && now-r.changed >= 200*time.Millisecond
	repeatBytes := src.repeatBytes.Load()
	resumed := r.lastAdjustment == "still" && repeatBytes == 0
	settling := !resumed && now-r.changed < 550*time.Millisecond
	// The marker is in the sender's clock domain. An observation of a
	// frame captured before the last cut cannot show that it failed.
	// Bound this wait even if no more complete frames arrive.
	// A swipe can end while a smaller key is in flight. Partial
	// progress buys it two more reports before a surface restart.
	repairPending := r.flushed && d.Mark <= r.lastCut.Microseconds() && src.keyAt.Load() > r.lastCut.Microseconds()
	inFlightKey := repairPending && partialBps > 0 && now-r.lastCut < 300*time.Millisecond
	waitingForKey := inFlightKey || r.flushed && (now < r.scrollUntil || src.flush.Load()) && d.HeldMS < 300
	oldQueue := !blocked && (!stalled || waitingForKey) && r.lastCut != 0 &&
		now-r.lastCut < 550*time.Millisecond && d.Mark <= r.lastCut.Microseconds()
	canCut := !settling && (!hold || cooling && now-r.changed >= time.Second)
	// A loss can reduce the QUIC flight window before RTT rises.
	// Leave room for packet overhead, then for retransmissions if
	// the window keeps contracting. Ignore changes smaller than 10%.
	budget := int(windowRate) * 9 / 10
	if repeatedLoss {
		budget = int(windowRate) * 7 / 10
	}
	if src.audio {
		budget -= audioReserve
	}
	budget = max(minVideoRate, budget/50_000*50_000)
	// Several loss notifications can describe the same pre-cut flight.
	// Wait for a post-cut frame or three reports before applying another
	// window estimate. A confirmed freeze can still cut immediately.
	oldFlight := r.lastCut != 0 && now-r.lastCut < 150*time.Millisecond && prev.Mark <= r.lastCut.Microseconds()
	windowCut := windowRate > 0 && budget*10 <= next.bitrate*9 && !severe && !oldFlight
	idleRate := r.afterRepeats(now, repeatBytes)
	// Some hardware codecs keep producing several Mbps at native size
	// even after a deep rate cut. Require sustained excess output AND a
	// growing queue. Discard the hint if motion catches up by itself.
	overBudget := next.bitrate < initialVideoRate/2 && surging && r.slow >= 2 && now-r.lastCut > 180*time.Millisecond
	if overBudget {
		r.overBudgetAt = now
	} else if produced >= 3 && !network && r.stable > 0 && now-r.stable >= 200*time.Millisecond {
		r.overBudgetAt = 0
	}
	// A late acknowledgement may describe a queue that has already
	// drained. Below one 60 Hz frame, require both a growing delay
	// and enough encoder traffic to fill the estimated path.
	burstPressure := behind >= 16*time.Millisecond ||
		behind >= 8*time.Millisecond && extra >= 8*time.Millisecond && encoderBps >= float64(r.transferRate)
	// Report the signal that changed the target, not a diagnosis of
	// the device. When both limits change, identify the resize trigger.
	reason := "delivery"
	switch {
	case windowCut:
		reason = "loss"
		next.bitrate = budget
		r.stable, r.probeFrom = 0, 0
	case !network && idleHands && d.Mark == latest && idleRate < next.bitrate:
		reason = "still"
		next.bitrate = idleRate
		r.probeFrom, r.stable = 0, 0
	case !network && windowRate == 0 && progressing && r.fps == 120 && next.bitrate > initialVideoRate &&
		r.captureSince > r.changed && now-r.captureSince >= 200*time.Millisecond && frames-r.captureStart >= 9:
		// A high-rate encoder can queue a dozen pictures even on a
		// clean path. Trim once in place while it can still catch up.
		// Do not restart the surface or ask for a new key during a drag.
		reason = "capture"
		next.bitrate = max(initialVideoRate, next.bitrate*3/4)
		r.probeFrom, r.stable = 0, 0
	case surging && burstPressure && next.bitrate >= initialVideoRate/2 && !severe && (resumed || now-r.changed >= 500*time.Millisecond):
		// Check delivery as well as demand. A busy encoder on a fast
		// link should retain its full rate.
		reason = "burst"
		next.bitrate = next.bitrate * 7 / 10
		r.resumeProbing = now + 1500*time.Millisecond
		r.stable, r.probeFrom, r.surgeSince = 0, 0, 0
	case network && r.slow >= 2 && r.probing(now) && !severe:
		r.probeLimit = r.probeFrom
		next.bitrate = max(minVideoRate, r.probeFrom*95/100)
		r.probeFrom = 0
		r.resumeProbing = now + 4*time.Second
		hold = true
	case network && !oldQueue && (severe || r.slow >= 2) && (urgent || canCut):
		r.probeFrom = 0
		rate := next.bitrate * 77 / 100
		if severe {
			rate = next.bitrate / 2
		}
		if received > 0 && r.lastBps > 0 {
			if r.slow >= 2 && previousBps > 0 {
				rate = max(next.bitrate/4, min(rate, max(r.lastBps, previousBps)*85/100))
			} else {
				rate = max(next.bitrate/2, min(rate, r.lastBps*85/100))
			}
		}
		if fastDrop {
			// Use a fourfold cut at most when only the media timeline
			// is available. A blocked payload can give a tighter bound.
			measured := int(float64(next.bitrate) * 0.80 * float64(advance) / float64(advance+behind))
			rate = min(rate, max(next.bitrate/4, measured))
		}
		if failedWrite || starved {
			rate = min(rate, r.repairBudget(now, src.audio))
			if received > 0 {
				partialBps = r.lastBps
			}
		}
		if blocked && partialBps > 0 {
			// A key can be several times bigger than the new path's
			// entire flight window. Budget its replacement on this path.
			partialBudget := partialBps * 4 / 5
			if src.audio {
				partialBudget -= audioReserve
			}
			if starved {
				rate = min(rate, partialBudget)
			} else {
				rate = min(rate, max(next.bitrate/16, partialBudget))
			}
		}
		next.bitrate = max(minVideoRate, rate/10000*10000)
		// A new intra frame of the same still picture can be much
		// larger than the repeats that caused the pressure.
		if severe && !r.flushed && (repeatBytes == 0 || lost || stalled) {
			r.probeLimit = next.bitrate * 14 / 10
			src.flush.Store(true)
			r.flushed = true
		}
	}
	// Surface replacement is more expensive. Defer it until there's no
	// active pointer, and avoid repeated changes during transient spikes.
	canRecover := !network && !late && r.captureSince == 0 && r.decoderSince == 0 && windowRate == 0 && received > 0
	settled := r.resized == 0 || now-r.resized >= 5*time.Second
	if idleHands && !windowCut && (settled || captureRate > 0 && now-r.resized >= time.Second) {
		// Android can start below the requested size, e.g. after an encoder
		// rejects a large surface. Base the pixel budget on the actual image.
		active := r.target.size
		if edge > 0 {
			active = min(active, edge)
		}
		ceiling := r.limit.size
		if r.target.size == r.limit.size {
			ceiling = active
		}
		fullSizeRate := r.limit.initial().bitrate
		// While pictures still arrive, give an actual low rate a chance
		// before restarting the encoder. A confirmed freeze cannot wait.
		lowRate := r.target.bitrate*2 <= fullSizeRate
		persistent := r.slow >= 3 && span >= 250*time.Millisecond && !(r.flushed && settling)
		resizeReason := "delivery"
		// If even two repeats following a slow first key each cost
		// over 8 ms at the new budget, make room before the first
		// swipe. Never restart on the first measurement alone.
		slowStart := r.lastAdjustment == "startup" && now-r.changed < time.Second && now >= r.scrollUntil &&
			!network && src.group.Load() == 1 && d.Mark == latest && d.Mark > r.lastCut.Microseconds() &&
			next.bitrate*3 <= fullSizeRate && int64(repeatBytes)*1000 > int64(next.bitrate)
		// Even 1024 can overwhelm a 1.5 Mbps budget if delta pictures
		// still cost 3 Mbps at the requested cadence. In a confirmed
		// overrun, act 50 ms earlier and skip the intermediate restart.
		heavy := next.bitrate <= initialVideoRate/4 && delta*8*uint64(r.fps) >= uint64(initialVideoRate/2)*produced
		backlog := behind > 200*time.Millisecond || heavy && behind > 150*time.Millisecond
		if captureRate > 0 {
			resizeReason = "capture"
			next.size = r.captureSize(active, captureRate, queueUS)
			if next.size < active {
				// A network cut already cost Ultra some detail. If capture
				// still sustained 7/8 of the target and the queue stayed
				// below a quarter second, allow one earlier step back up.
				wait := 45 * time.Second
				if r.ultra() && r.tryLarger == 0 && r.target.size < r.limit.size &&
					queueUS < 250_000 && captureRate*8 >= 7*float64(r.fps) {
					wait = 5 * time.Second
				} else {
					r.provenEdge = 0
				}
				r.tryLarger = now + wait
			}
		} else if overBudget && !inFlightKey && active > profiles["fast"].size && r.slow >= 3 &&
			span >= 250*time.Millisecond && backlog && advance*4 < span*3 {
			// Continuous flings can prevent even a single repeat. Only
			// bypass the pause when the encoder is still overshooting
			// after a cut and delivery is falling further behind.
			next.size = profiles["fast"].size
			if heavy {
				next.size = lowerSize(next.size)
			}
			resizeReason = "burst"
		} else if r.overBudgetAt > 0 && now-r.overBudgetAt < time.Second && lowRate &&
			!network && d.Mark == latest && repeatBytes > 0 && active > 1024 {
			// Two exact repeats confirm a pause between swipes. Avoid
			// replacing a moving surface just because a finger lifted.
			next.size = min(profiles["balanced"].size, lowerSize(active))
			resizeReason = "burst"
		} else if slowStart || network && !oldQueue && !hold && next.bitrate*2 <= fullSizeRate &&
			(stalled || lowRate && persistent && (now >= r.scrollUntil || lost)) {
			// Match pixel area to the new budget in a single step. A codec's
			// effective minimum rate can be well above the requested value.
			baseSize := ceiling
			if slowStart {
				resizeReason = "startup"
				baseSize = min(baseSize, 1920)
			}
			budget := int64(baseSize) * int64(baseSize) * int64(next.bitrate)
			// While pictures still arrive, allow extra pixels. A frozen
			// receiver first needs a key frame that fits the new budget.
			if !stalled && !slowStart {
				budget = budget * 3 / 2
			}
			for next.size > 640 && int64(next.size)*int64(next.size)*int64(fullSizeRate) > budget {
				next.size = lowerSize(next.size)
			}
			// Do not shrink an already reduced picture on a failed rate
			// probe unless the link still falls behind at the minimum.
			if next.size == r.target.size && next.bitrate == minVideoRate && span >= time.Second {
				next.size = lowerSize(active)
			}
		} else if r.decoderSince != 0 && now-r.decoderSince >= time.Second {
			resizeReason = "decoder"
			next.size = lowerSize(active)
		} else if canRecover && now >= r.tryLarger &&
			now >= r.scrollUntil && r.resized > 0 && r.stable > 0 && !r.probing(now) &&
			(r.tryLarger == 0 || queueUS < 30_000 && peak < 65_000) {
			// Use a proven budget before trying another rate increase. A
			// link with occasional losses may never reach the full preset.
			wait := 5 * time.Second
			if edge == r.target.size && (r.target.bitrate < r.limit.bitrate || r.directRecovery()) && r.tryLarger == 0 {
				wait = 1500 * time.Millisecond
			}
			if now-r.stable >= wait && (r.target.bitrate >= fullSizeRate || edge == r.target.size) {
				next.size = r.recoverySize()
				// Surface replacement costs multiple frames. While moving,
				// coalesce small intermediate increases. Still screens and
				// a cautious encoder retry can use each individual step.
				if r.tryLarger == 0 && next.size < r.limit.size && 3*next.size < 4*r.target.size {
					next.size = r.target.size
				}
			}
		}
		if next.size < r.target.size {
			if next.size >= active {
				next.size = r.target.size // This resize would save no pixels.
			} else {
				reason = resizeReason
				next.bitrate = min(next.bitrate, r.bitrateLimit(next.size))
				r.limit.size = ceiling // Recover only to a size the device delivered.
			}
		}
	}
	// Rate updates keep the encoder running. When a probe is due and
	// native size is within one step, try it before an intermediate
	// resize. If the path cannot grow, spend the proven rate on pixels.
	partial := next.size > r.target.size && next.size < r.limit.size && r.directRecovery()
	// Repeated idle pictures don't demonstrate capacity for the next swipe.
	repeats := r.ultra() && repeatBytes != 0
	// During a brief pause, let recent evidence for native size survive
	// until motion can test the rate. Otherwise use the partial step.
	if partial && repeats && now-r.transferRateAt < time.Second && r.transferRateAt > max(r.lastCut, r.resized) && r.transferRate >= r.nativeRate()*3/2 {
		next.size = r.target.size
	}
	// Restore a temporary reservation without waiting a full probe interval.
	// Any intervening cut or resize takes priority and cancels this return.
	if next == r.target && r.lastAdjustment == "contact" && now-r.changed >= 200*time.Millisecond &&
		now-r.changed < probeInterval && canRecover && progressing && !surging && !repeats &&
		d.Mark > r.lastCut.Microseconds() && d.TransferBps > 0 {
		// Once Android reaches 120 FPS, a sparse report can understate
		// demand. Apply the same 25% surge allowance per picture before
		// restoring the pre-contact budget.
		if src.fastAt.Load() < r.pressAt || produced > 0 && delta*8*uint64(r.fps)*4 <= produced*uint64(r.target.bitrate)*5 {
			budget := d.TransferBps * 3 / 4
			if src.audio {
				budget -= audioReserve
			}
			next.bitrate = max(next.bitrate, min(r.beforePress, budget))
		}
	}
	// Once the full-size budget holds, another probe would postpone
	// the resize by a second, often missing the gap between gestures.
	nativePending := r.ultra() && edge == r.target.size && r.target.size < r.limit.size &&
		r.directRecovery() && r.target.bitrate >= r.nativeRate()
	if !nativePending && (next == r.target || partial) && canRecover && !repeats {
		// During a drag or fling, only spend extra bandwidth that recent
		// payload transfers have demonstrated. Keep restoring a reduced budget.
		skipSmallProbe := (!idleHands || now < r.scrollUntil) && r.target.bitrate >= r.limit.initial().bitrate
		if rate := r.increase(now, d.TransferBps, src.audio, hold || skipSmallProbe); rate > r.target.bitrate {
			next = profile{size: r.target.size, bitrate: rate}
		}
	}
	if next == r.target {
		return false, false
	}
	if next.size != r.target.size {
		resize = true
		if next.size > r.target.size || reason == "decoder" {
			r.provenEdge = 0
		}
		r.overBudgetAt = 0
		if network {
			// A repair key can still reach the browser during the surface
			// restart. Stop sending deltas now and retire that group when
			// the replacement arrives. A held frame with partial delivery
			// can still finish during the restart, even after the grace period.
			if repairPending && !lost && (!stalled || partialBps > 0) {
				src.drainGroup.Store(src.group.Load())
			}
			src.flush.Store(true)
		}
		// Updating changed below must not restart an expired bitrate
		// probe and roll back to a smaller surface's old bitrate.
		r.resized, r.captureSince, r.probeFrom = now, 0, 0
	}
	if next.size > r.target.size || !resize && next.bitrate > r.target.bitrate {
		reason = "recovery"
	}
	if next.bitrate < r.target.bitrate {
		r.lastCut = now
	}
	r.target, r.changed = next, now
	r.recordChange(reason, resize)
	return true, resize
}
