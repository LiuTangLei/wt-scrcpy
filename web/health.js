// Markers are monotonic microseconds at the USB host or Android app. Compare
// them directly to tell an idle display from lost video. Never use FPS for this.
export class PictureGuard {
  constructor({sync, refresh, locked, expired}) {
    this.sync = sync
    this.refresh = refresh
    this.locked = locked
    this.expired = expired
    this.repairs = 0
    this.drawn = 0
  }

  // A returning tab must hear from the active host before it can
  // operate the picture retained by Safari. A quick check stays silent.
  resume(timeout = 1800) {
    this.blocked = this.awaiting = true
    this.notice = setTimeout(() => this.locked(true), 200)
    this.timer = setTimeout(() => this.expired(), timeout)
  }

  probe(marker, rtt) {
    if (!Number.isSafeInteger(marker) || marker < 1) return
    if (this.awaiting) {
      this.awaiting = false
      clearTimeout(this.timer)
      if (marker <= this.drawn) return this.reset()
    }
    // A resize can absorb the first reset even when its own key was
    // lost. Retry once after the host cooldown, only if a fresh pong
    // still confirms the gap. Keep the original disconnect deadline.
    if (this.goal && this.retryAt && marker >= this.goal && performance.now() >= this.retryAt) {
      this.retryAt = 0
      this.refresh()
    }
    if (this.goal || marker <= this.drawn) return
    this.goal = marker
    // An independent reliable reply can pass a frame still in flight.
    const timeout = Math.min(1800, Math.max(450, rtt * 3))
    const early = Math.max(160, rtt * 2)
    if (early + 150 < timeout) this.syncTimer = setTimeout(() => this.sync(), early)
    this.timer = setTimeout(() => {
      if (!this.blocked) this.locked(true)
      this.blocked = true
      this.repairs++
      this.retryAt = performance.now() + 1000
      this.refresh()
      this.timer = setTimeout(() => this.expired(), 3000)
    }, timeout)
  }

  draw(marker) {
    this.drawn = marker
    if (this.goal && marker >= this.goal) this.reset()
  }

  reset() {
    clearTimeout(this.notice)
    this.awaiting = false
    clearTimeout(this.syncTimer)
    clearTimeout(this.timer)
    this.goal = this.retryAt = 0
    if (this.blocked) {
      this.blocked = false
      this.locked(false)
    }
  }
}

// Count only payload still in flight after the frame header. A long group
// can carry hundreds of frames before another key arrives. Three separate
// windows keep one fast batch from qualifying a bigger surface on its own.
export class VideoTransfers {
  constructor() {
    this.samples = []
    this.partial = 0
    this.last = -Infinity
  }

  frame(now, remaining, elapsed) {
    if (now - this.last > 300) {
      this.samples.length = 0
      this.start = now
      this.bytes = this.ms = 0
    }
    this.last = now
    this.partial = 0
    if (remaining >= 1200) {
      this.bytes += remaining
      this.ms += Math.max(1, elapsed)
    }
    if (now - this.start < 200) return
    this.samples.push(Math.min(48e6, Math.floor(this.bytes * 8000 / (this.ms + 1))))
    if (this.samples.length > 3) this.samples.shift()
    this.start = now
    this.bytes = this.ms = 0
  }

  rate(now) {
    // During a freeze the last healthy estimate can be far too high.
    // Use bytes already read from the next picture only for a rate cut.
    const held = Math.round(now - this.last)
    if (held >= 100) return this.partial >= 2200 ? Math.min(48e6, Math.floor(this.partial * 8000 / held)) : 0
    return this.samples.length === 3 ? Math.min(...this.samples) : 0
  }
}

// Use the midpoint of the lowest RTT exchange over the last 30 probes.
// An asymmetric route will bias the estimate. This starts after encoding.
export class LinkHistory {
  constructor() {
    this.reset()
  }

  reset() {
    this.points = []
    this.offset = null
    this.frames = new Float32Array(720)
    this.count = 0
  }

  probe(sent, received, clockUs, deviceRTT) {
    if (!Number.isSafeInteger(clockUs) || sent > received) return
    const rtt = Math.round(received - sent)
    this.points.push({rtt, deviceRTT, offset: (sent + received) / 2 - clockUs / 1000})
    if (this.points.length > 30) this.points.shift()
    this.offset = this.points.reduce((best, p) => p.rtt <= best.rtt ? p : best).offset
  }

  draw(marker, now) {
    if (this.offset === null) return
    this.frames[this.count++ % this.frames.length] = Math.max(0, now - this.offset - marker / 1000)
  }

  snapshot() {
    const frames = this.frames.slice(0, Math.min(this.count, this.frames.length)).sort()
    const values = this.points.map(p => p.rtt)
    const times = values.slice().sort((a,b) => a-b)
    const devices = this.points.map(p => p.deviceRTT).filter(Number.isFinite).sort((a,b) => a-b)
    const sample = (items, q) => items.length ? Math.round(items[Math.ceil(items.length * q) - 1]) : null
    return {values, device50: sample(devices, .5), p50: sample(times, .5), p95: sample(times, .95),
      draw50: sample(frames, .5), draw95: sample(frames, .95), samples: frames.length}
  }
}

// The host reports the trigger for the most recent change. Only these
// identifiers may reach exported metrics.
export const adjustmentLabels = {
  startup: '首帧传输较慢',
  capture: '采集排队', decoder: '解码或绘制落后', delivery: '传输延迟或丢帧',
  burst: '编码码率突增', contact: '为滑动提速预留带宽', still: '为下次滑动预留带宽',
  path: '往返耗时上升', loss: '丢包后窗口收缩', recovery: '尝试恢复画质', preset: '手动调整画质',
}

// Sample actual canvas work. Keep long intervals (including genuine idle
// screens) visible. There is no way to infer intended motion from FPS alone.
export class Cadence {
  constructor(changes) {
    this.gaps = new Uint16Array(240)
    this.updateGaps = new Uint16Array(240)
    this.reset(changes)
  }

  reset(changes) {
    this.changes = changes
    this.points = []
    this.lastStamp = this.lastArrival = this.lastTick = this.lastUpdate = null
    this.clearGaps()
    this.previous = null
  }

  clearGaps() {
    this.hostGaps = this.receiveGaps = this.drawGaps = this.tickGaps = 0
    this.count = this.long = this.ticks = this.updateCount = this.over25 = this.over42 = 0
  }

  // These are independent counts. A single pause can cross several stages.
  arrive(stamp, now) {
    if (this.lastStamp != null) {
      if (stamp - this.lastStamp > 25000) this.hostGaps++
      if (now - this.lastArrival > 25) this.receiveGaps++
    }
    this.lastStamp = stamp
    this.lastArrival = now
  }

  draw(now) {
    if (this.previous != null) {
      const dt = now - this.previous
      if (dt > 25) this.drawGaps++
      if (dt > 100) this.long++
      this.gaps[this.count++ % this.gaps.length] = Math.min(65535, Math.round(dt))
    }
    this.previous = now
  }

  tick(now, changed) {
    this.ticks++
    if (this.lastTick != null && now - this.lastTick > 25) this.tickGaps++
    this.lastTick = now
    if (!changed) return
    if (this.lastUpdate != null) {
      const gap = now - this.lastUpdate
      this.updateGaps[this.updateCount++ % this.updateGaps.length] = Math.min(65535, Math.round(gap))
      if (gap > 25) this.over25++
      if (gap > 42) this.over42++
    }
    this.lastUpdate = now
  }

  sample(stats, limits, elapsed) {
    const updates = this.updateGaps.slice(0, Math.min(this.updateCount, this.updateGaps.length)).sort()
    const gaps = this.gaps.slice(0, Math.min(this.count, this.gaps.length)).sort()
    this.points.push({
      durationMs: Math.round(elapsed * 1000),
      source: limits?.fps ?? null, received: stats.received, decoded: stats.decoded, drawn: stats.fps, updated: stats.updates,
      mbps: Number(stats.mbps), targetBps: limits?.bitrate, longEdge: limits?.size, drawnEdge: stats.drawnEdge,
      captureQueueMs: limits?.fps ? limits.captureQueueMs : null,
      updateP95Ms: updates.length ? updates[Math.ceil(updates.length * .95) - 1] : null,
      updateMaxMs: updates.at(-1) ?? null, over25Ms: this.over25, over42Ms: this.over42,
      ticks: this.ticks, hostGaps: this.hostGaps, receiveGaps: this.receiveGaps, drawGaps: this.drawGaps, tickGaps: this.tickGaps,
      rttMs: stats.rtt, p95Ms: gaps.length ? gaps[Math.ceil(gaps.length * .95) - 1] : null, over100Ms: this.long,
    })
    if (limits?.changes != null) {
      if (limits.changes > this.changes) {
        const point = this.points.at(-1)
        point.adjustments = limits.changes - this.changes
        point.lastAdjustment = limits.lastAdjustment
      }
      this.changes = limits.changes
    }
    if (this.points.length > 30) this.points.shift()
    this.clearGaps()
    return this.points.at(-1)
  }
}

export function counters({frames, received, decoded, updates, refreshAt, bytes}) {
  return {frames, received, decoded, updates, refreshAt, bytes}
}

export function frameRates(p, before, seconds) {
  // Window timestamps arrive four at a time. Use the measured interval
  // between batches so a batch crossing a sample doesn't swing the HUD.
  const span = p.refreshAt != null && before.refreshAt != null ? (p.refreshAt - before.refreshAt) / 1000 : 0
  const refreshSeconds = Math.abs(span - seconds) < 0.15 && span > 0 ? span : seconds
  return {
    fps: Math.round((p.frames - before.frames) / seconds),
    drawnEdge: p.frames && p.canvas ? Math.max(p.canvas.width, p.canvas.height) : null,
    received: Math.round((p.received - before.received) / seconds),
    decoded: Math.round((p.decoded - before.decoded) / seconds),
    updates: Math.round((p.updates - before.updates) / refreshSeconds),
    mbps: ((p.bytes - before.bytes) * 8 / seconds / 1e6).toFixed(1),
  }
}

export function sourceRate(before, after) {
  if (!before || !after || after.clockUs <= before.clockUs) return null
  return Math.round((after.frames - before.frames) * 1e6 / (after.clockUs - before.clockUs))
}

// Measure from a real operation, separately from the live rolling window.
// The media worker owns the clock throughout. No per-frame messages to the page.
export class MotionRun {
  constructor(now, player, limits) {
    this.start = this.last = now
    this.startedUTC = new Date().toISOString()
    this.base = this.previous = counters(player)
    this.firstSource = this.lastSource = null
    this.changes = limits?.changes ?? 0
    this.initialAudio = this.previousAudio = player.audio?.snapshot()
    this.firstAudio = null
    this.cadence = new Cadence(this.changes)
    this.intervals = new Uint16Array(4096) // 30 s at 120 FPS plus headroom
    this.n = this.longest = 0
    // A decoder callback can lag several arrivals. Match by the host
    // timestamp, never by the newest packet or the browser's wall clock.
    this.stamps = new Float64Array(32)
    this.arrivals = new Float64Array(this.stamps.length)
    this.next = 0
  }

  arrive(stamp, now) {
    this.cadence.arrive(stamp, now)
    const i = this.next++ % this.stamps.length
    this.stamps[i] = stamp
    this.arrivals[i] = now
  }

  draw(now, stamp) {
    const arrival = this.arrivals[this.stamps.indexOf(stamp)]
    if (this.cadence.previous != null) {
      const gap = Math.round(now - this.cadence.previous)
      this.longest = Math.max(this.longest, gap)
      if (this.n < this.intervals.length) this.intervals[this.n++] = gap
      if (!this.pair || gap > this.pair.drawMs) {
        this.pair = {
          observedMs: Math.round(now - this.start),
          hostMs: stamp > this.lastStamp ? Math.round((stamp - this.lastStamp) / 1000) : null,
          receiveMs: arrival >= this.lastArrival ? Math.round(arrival - this.lastArrival) : null,
          drawMs: gap,
        }
      }
    }
    this.lastStamp = stamp
    this.lastArrival = arrival
    this.cadence.draw(now)
  }

  // Attribute a gap when playback resumes. Keep only the longest in
  // each sampling interval. No sound data or per-packet trace is saved.
  audioReport(now, stats) {
    // A snapshot cached before the touch can be 250 ms old. Measure
    // render coverage only between worklet reports received in this run.
    this.firstAudio ??= stats
    const {gapMs:gap, dryMs:dry} = stats
    if (gap > 0 && (!this.worstGap || gap > this.worstGap.durationMs)) {
      this.worstGap = {observedMs:Math.round(now - this.start),
        durationMs:Math.round(gap * 10) / 10, dryMs:Math.round(dry * 10) / 10}
    }
  }

  sample(now, player, source, limits, rtt) {
    const dt = (now - this.last) / 1000
    // A heartbeat from before the initiating touch would count idle
    // frames as part of the run. Use only pairs inside this window.
    let fps = null
    if (source?.id >= this.start && source.id <= now) {
      this.firstSource ??= source
      fps = sourceRate(this.lastSource, source)
      this.lastSource = source
    }
    this.cadence.sample({...frameRates(player, this.previous, dt), rtt}, {...limits, fps}, dt)
    const point = this.cadence.points.at(-1)
    if (this.pair) point.longestFrameGap = this.pair
    this.pair = null
    const audio = player.audio?.snapshot()
    if (audio) {
      point.audioQueuedMs = audio.queuedMs
      point.audioDropped = audio.dropped - (this.previousAudio?.dropped ?? 0)
      point.audioRecovered = audio.recovered - (this.previousAudio?.recovered ?? 0)
      point.audioUnderruns = (audio.underruns ?? 0) - (this.previousAudio?.underruns ?? 0)
      if (this.worstGap) point.longestAudioGap = this.worstGap
      this.worstGap = null
      this.previousAudio = audio
    }
    this.previous = counters(player)
    this.last = now
    const elapsed = now - this.start
    if (elapsed < 30000) return null

    const series = this.cadence.points
    const gaps = this.intervals.subarray(0, this.n).sort()
    const waits = series.map(p => p.captureQueueMs).filter(Number.isFinite).sort((a,b) => a-b)
    const rate = frameRates(player, this.base, elapsed / 1000)
    const sourceFps = sourceRate(this.firstSource, this.lastSource)
    const played = audio?.played > this.firstAudio?.played
    const worst = Math.max(...series.map(p => p.longestAudioGap?.durationMs ?? 0))
    return {
      startedUTC:this.startedUTC, durationMs:Math.round(elapsed), frames:player.frames - this.base.frames,
      sourceWindowMs:sourceFps == null ? null : Math.round((this.lastSource.clockUs - this.firstSource.clockUs) / 1000),
      source:sourceFps, received:rate.received, decoded:rate.decoded, drawn:rate.fps, updated:rate.updates,
      mbps:Number(rate.mbps), targetBps:limits?.bitrate, longEdge:limits?.size, drawnEdge:rate.drawnEdge,
      changes:limits ? limits.changes - this.changes : null,
      lastAdjustment:limits?.changes > this.changes ? limits.lastAdjustment : undefined,
      captureQueueMs:waits.length ? Math.round((waits[(waits.length-1) >> 1] + waits[waits.length >> 1]) / 2) : null,
      p95Ms:this.n ? gaps[Math.ceil(this.n * .95) - 1] : null,
      longestMs:this.n ? this.longest : null,
      over100Ms:series.reduce((n,p) => n + p.over100Ms, 0),
      finalDrawAgeMs:this.cadence.previous == null ? null : Math.round(now - this.cadence.previous),
      audioWindowMs:played ? Math.round((audio.renderFrame - this.firstAudio.renderFrame) / 48) : null,
      audioPlayedMs:played ? Math.round((audio.played - this.firstAudio.played) / 48) : null,
      audioDropped:audio ? audio.dropped - (this.initialAudio?.dropped ?? 0) : null,
      audioRecovered:audio ? audio.recovered - (this.initialAudio?.recovered ?? 0) : null,
      audioUnderruns:played ? audio.underruns - (this.initialAudio?.underruns ?? 0) : null,
      longestAudioGapMs:played ? Math.round(worst) : null,
      cadence:series,
    }
  }
}

// The four outer colors identify the Android test page. Keep thresholds
// loose enough for YUV conversion, but reject arbitrary changes in brightness.
export function signature(colors) {
  const teal = ([r,g,b]) => r < 76 && g > 89 && g < 190 && b > 68 && b < 178
  const gold = ([r,g,b]) => r > 182 && g > 105 && g < 218 && b < 96
  if (!teal(colors[0]) || !gold(colors[1]) || !gold(colors[3]) || !teal(colors[4])) return null
  const [r,g,b] = colors[2]
  if (b > 165 && b > r + 94 && g < 165) return 'blue'
  if (r > 170 && r > b + 60 && g < 126) return 'pink'
  return null
}

export function targetReader(canvas) {
  // Read only a five-pixel scratch surface. The primary canvas stays GPU
  // backed and never uses getImageData, even while a test is running.
  const strip = new OffscreenCanvas(5, 1)
  const ctx = strip.getContext('2d', {willReadFrequently: true})
  ctx.imageSmoothingEnabled = false
  return () => {
    try {
      ctx.clearRect(0, 0, 5, 1)
      const y = Math.floor(canvas.height / 2)
      // Nearest-neighbor sampling picks 10, 30, 50, 70 and 90 percent.
      // Copying a GPU surface separately for each dot can take a full frame.
      ctx.drawImage(canvas, 0, y, canvas.width, 1, 0, 0, 5, 1)
      const pixels = ctx.getImageData(0, 0, 5, 1).data
      // The remote surface is opaque. WebKit may return transparent
      // pixels for the first read of its asynchronously committed copy.
      if (!pixels[3]) return undefined
      return signature([0,4,8,12,16].map(i => pixels.subarray(i, i+3)))
    } catch {
      return null
    }
  }
}
