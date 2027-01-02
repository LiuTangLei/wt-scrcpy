// Stereo, 48 kHz. The queue and all timing are in sample frames. This
// processor never allocates a new source node or waits for a window timer.
const capacity = 5760 // 120 ms
const minLead = 1152 // 24 ms
const maxLead = 3072 // 64 ms
const unitLimit = 1920 // 40 ms for an isolated matched tail
const unitFrames = 1024 // One AAC-LC unit
const fade = 64

class Playout extends AudioWorkletProcessor {
  constructor() {
    super()
    this.left = new Float32Array(capacity)
    this.right = new Float32Array(capacity)
    this.dropped = this.startupDropped = this.underruns = this.longestGap = this.extended = this.played = 0
    this.splice = new Float32Array(2 * fade)
    this.nextReport = 0
    this.reset()
    this.port.onmessage = ({data}) => {
      if (data === 'end') this.done = true
      else if (data === 'clear') this.reset()
      else this.push(data.pcm, data.period, data.stable)
    }
  }

  reset() {
    this.splicing = false
    this.start = this.gapAt = null
    this.head = this.length = this.gain = 0
    this.period = this.budget = this.dry = this.steady = 0
    this.reserve = 2 * unitLimit
    this.refill = currentFrame
    this.lead = minLead
    this.low = 0
  }

  push(pcm, period, stable) {
    const n = pcm.length / 2
    this.steady = stable && period && this.start !== null
      ? (period === this.period ? this.steady + 1 : 1) : 0
    this.period = this.start === null ? 0 : period
    // Replenish 80 ms per second on the audio clock. Six sustained
    // packets matching the same period may use the remaining reserve.
    // All other tails leave room for a second nearby burst.
    const elapsed = currentFrame - this.refill
    this.reserve = Math.min(2 * unitLimit, this.reserve + elapsed * .08)
    this.refill = currentFrame
    this.budget = Math.min(unitLimit, this.reserve)
    this.extra = stable ? unitFrames : 0
    if (this.steady >= 6) this.extra += this.reserve - this.budget
    if (this.start === null) {
      if (this.gapAt !== null) {
        const gap = this.dry = currentFrame - this.gapAt
        this.lead = gap >= 12000 ? minLead : Math.min(maxLead, this.lead + Math.max(384, gap))
      }
      // Count time spent waiting for input toward the new lead.
      this.start = this.gapAt === null ? currentFrame + this.lead :
        Math.max(currentFrame + minLead, this.gapAt + this.lead)
      this.decayAt = currentFrame + 72000
      this.low = 0
    } else if (elapsed >= 2 * unitFrames) {
      // The existing lead just covered a missing or delayed unit. Give
      // delivery three quiet seconds before shrinking it again. This
      // never adds a wait or changes the lead on a healthy stream.
      this.decayAt = currentFrame + 144000
    }
    if (this.length + n > capacity) {
      // Discard the oldest unit. Keeping it would play pre-stall audio
      // while the picture has already caught up.
      const skip = Math.min(n, this.length)
      if (!this.played) this.startupDropped++
      if (this.length < fade) this.gain = 0
      if (this.gain && !this.splicing) {
        for (let i = 0; i < fade; i++) {
          const at = (this.head + i) % capacity
          this.splice[i] = this.left[at]
          this.splice[i + fade] = this.right[at]
        }
        this.splicing = true
      }
      this.head = (this.head + skip) % capacity
      this.length -= skip
      this.dropped++
    }
    let at = (this.head + this.length) % capacity
    for (let i = 0; i < n; i++) {
      this.left[at] = pcm[i]
      this.right[at] = pcm[n+i]
      if (++at === capacity) at = 0
    }
    this.length += n
    if (this.start <= currentFrame) return
    // After a gap, a burst covering the learned lead can resume now
    // if its sustained tail has a full packet of unused reserve. No
    // samples are extended here. Attacks and isolated packets still
    // need the extra headroom, as does the first start.
    const ready = this.gapAt !== null && this.length > n && this.length >= this.lead &&
      elapsed < unitFrames && stable && this.period && this.budget >= n
    if (ready || this.length >= this.lead + n) this.start = currentFrame
    else if (this.gapAt !== null && this.length > n && this.start > currentFrame + minLead / 2) {
      this.start = Math.max(currentFrame + minLead / 2, this.start - n)
    }
  }

  // A burst can displace several packets in a single render quantum.
  // Keep one undisturbed tail and join it to the final read position.
  spliceOverflow() {
    for (let i = 0; i < fade; i++) {
      const at = (this.head + i) % capacity
      const dry = 1 - i / (fade - 1)
      this.left[at] += (this.splice[i] - this.left[at]) * dry
      this.right[at] += (this.splice[i + fade] - this.right[at]) * dry
    }
    this.splicing = false
  }

  // Only at the verge of running dry, append one matched period.
  // Crossfade the seam and leave the original end intact so the next
  // AAC unit still joins at its natural phase. No allocation or search.
  extend() {
    const period = this.period
    const at = this.head + this.length
    const overlap = Math.min(128, this.length)
    for (let i = 0; i < period; i++) {
      const to = (at+i) % capacity
      const from = (at+i-period+capacity) % capacity
      this.left[to] = this.left[from]
      this.right[to] = this.right[from]
    }
    for (let i = 1; i <= overlap; i++) {
      const to = (at-i+capacity) % capacity
      const from = (at-i-period+capacity) % capacity
      const wet = 1 - i / overlap
      this.left[to] += (this.left[from]-this.left[to]) * wet
      this.right[to] += (this.right[from]-this.right[to]) * wet
    }
    this.length += period
    this.extended += period
    this.budget -= period
    this.reserve -= period
  }

  report(gapMs = 0) {
    const shorten = this.low > this.lead + 576 && this.length > this.lead + 576
    this.low = this.length
    this.port.postMessage({shorten, renderFrame:currentFrame, played:this.played, queuedMs:Math.round(this.length / 48),
      dropped:this.dropped, startupDropped:this.startupDropped,
      extendedMs:Math.round(this.extended/48), underruns:this.underruns, longestGapMs:Math.round(this.longestGap / 48),
      gapMs, dryMs:gapMs ? this.dry / 48 : 0})
    this.nextReport = currentFrame + 12000
  }

  process(_, [channels]) {
    if (this.done) return false
    const [left,right] = channels
    this.low = Math.min(this.low, this.length)
    if (currentFrame >= this.nextReport) this.report()
    if (!this.length) {
      if (this.start !== null) {
        this.gapAt = currentFrame
        this.start = null
        this.gain = 0
      }
      return true
    }
    if (currentFrame >= this.decayAt) {
      this.lead = Math.max(minLead, this.lead - 384)
      this.decayAt = currentFrame + 72000
    }
    const offset = Math.max(0, this.start - currentFrame)
    if (offset >= left.length) return true
    if (this.gapAt !== null) {
      const gap = currentFrame + offset - this.gapAt
      this.underruns++
      this.longestGap = Math.max(this.longestGap, gap)
      this.report(gap / 48)
      this.gapAt = null
    }
    if (this.splicing) this.spliceOverflow()
    const needed = left.length - offset
    while (this.period && this.length < needed + minLead / 2) {
      // Spend the extra allowance only within one crossfade of
      // running dry. The next packet inherits any shortfall.
      if (this.budget < this.period &&
          (this.budget + this.extra < this.period || this.length >= needed + 128)) break
      this.extend()
    }
    const end = Math.min(left.length, offset + this.length)
    for (let i = offset; i < end; i++) {
      // A short ramp avoids a hard edge after a gap, without resampling.
      this.gain = Math.min(this.gain + 1, this.length, fade)
      left[i] = this.left[this.head] * (this.gain / fade)
      right[i] = this.right[this.head] * (this.gain / fade)
      if (++this.head === capacity) this.head = 0
      this.length--
    }
    this.played += end - offset
    if (end < left.length) {
      this.gapAt = currentFrame + end
      this.start = null
      this.gain = 0
    }
    return true
  }
}
registerProcessor('wt-playout', Playout)
