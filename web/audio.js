import { retire } from './codecs.js'

const aac = description => ({codec: 'mp4a.40.2', sampleRate: 48000, numberOfChannels: 2, description})

// Run the probe in the same worker that will decode the phone's stream.
export async function supportsAAC() {
  if (!globalThis.AudioDecoder) return false
  try {
    return (await AudioDecoder.isConfigSupported(aac(Uint8Array.of(0x11, 0x90)))).supported
  } catch {
    return false
  }
}

// Find the same waveform in both channels, 4–9 ms apart. Do the
// correlation search in the media worker, outside the audio callback.
const overlap = 128
function waveMatch(pcm, n, tail) {
  if (n < 432 + overlap) return 0
  const at = tail ? n-overlap : 0
  let best = 0, score = Infinity
  for (let skip = 432; skip >= 192; skip--) {
    const other = tail ? at-skip : skip
    let error = 0
    for (let i = 0; i < overlap; i += 4) {
      const l = pcm[at+i] - pcm[other+i]
      const r = pcm[n+at+i] - pcm[n+other+i]
      error += l*l + r*r
      if (error >= score) break
    }
    if (error < score) {
      best = skip
      score = error
      if (!score) break
    }
  }
  if (tail) {
    // Do not extend transients, noise or a silent tail. Validate the
    // decimated candidate at full sample rate before repeating a period.
    let error = 0, energy = 0
    for (let i = at; i < n; i++) {
      const l = pcm[i], r = pcm[n+i]
      const dl = l - pcm[i-best], dr = r - pcm[n+i-best]
      energy += l*l + r*r
      error += dl*dl + dr*dr
    }
    if (energy < 1e-7 || error > energy * .04) return 0
  }
  return best
}

// Allow the longer hold only for a waveform that repeats over most of
// the decoded stereo packet. An attack with a regular tail is not enough.
function sustained(pcm, n, period) {
  if (!period || n - period < 480) return false
  let error = 0, energy = 0
  for (let i = period; i < n; i++) {
    const l = pcm[i], r = pcm[n+i]
    const dl = l - pcm[i-period], dr = r - pcm[n+i-period]
    energy += l*l + r*r
    error += dl*dl + dr*dr
  }
  return energy > 1e-6 && error < energy * .005
}

// Trim only when the low point of a quarter second is over budget.
function shorten(pcm, n) {
  const best = waveMatch(pcm, n, false)
  if (!best) return pcm
  for (let i = 0; i < overlap; i++) {
    const weight = 1 - i / overlap
    pcm[i+best] += (pcm[i] - pcm[i+best]) * weight
    pcm[n+i+best] += (pcm[n+i] - pcm[n+i+best]) * weight
  }
  // Pack both shortened planes into one transferable view.
  pcm.copyWithin(n, n+best)
  return pcm.subarray(best, 2*n-best)
}

// WebTransport and WebCodecs live in the media worker. PCM goes straight
// to the audio render thread over the AudioWorkletNode's transferred port.
export class AudioSink {
  constructor(port, changed, report) {
    this.port = port
    this.changed = changed
    this.latest = this.cutoff = -1
    this.pending = []
    this.beforeConfig = this.decoderBacklog = this.staleOutput = 0
    this.packetBytes = this.recovered = 0
    this.playout = {}
    this.shortened = 0
    this.lastDecoded = this.lastSignal = -Infinity
    port.onmessage = ({data:{shorten, ...stats}}) => {
      this.trim = shorten && !this.paused
      this.playout = stats
      report?.(stats)
    }
  }

  snapshot() {
    const startupOverflow = this.playout.startupDropped || 0
    const dropReasons = {beforeConfig:this.beforeConfig, decoderBacklog:this.decoderBacklog,
      staleOutput:this.staleOutput, startupOverflow, playoutOverflow:(this.playout.dropped || 0) - startupOverflow}
    const dropped = Object.values(dropReasons).reduce((sum,n) => sum+n, 0)
    return {...this.playout, dropped, dropReasons,
      packetBytes: this.packetBytes, recovered: this.recovered, shortenedMs:Math.round(this.shortened/48)}
  }

  // Only a coarse recent status leaves the worker. Do not retain
  // levels or samples in the session history or diagnostic export.
  signal(now) {
    if (this.paused || this.closed || now - this.lastDecoded > 5000) return 'waiting'
    return now - this.lastSignal <= 5000 ? 'present' : 'quiet'
  }

  setPaused(paused) {
    if (this.paused === paused || this.closed) return
    this.paused = paused
    if (paused) {
      this.lastDecoded = this.lastSignal = -Infinity
      this.pending.length = 0
      this.cutoff = this.latest
      this.trim = false
      this.port.postMessage('clear')
    }
  }

  feed(data, pts, config, copy = false) {
    if (this.closed) return
    if (config) {
      this.lastDecoded = this.lastSignal = -Infinity
      if (this.decoder) {
        this.port.postMessage('clear')
        retire(this.decoder)
      }
      // AAC-LC units decode in submission order. Some browser decoders
      // synthesize a continuous output clock across packet loss or mute.
      // Use the input timestamps for age and mute boundaries instead.
      const stamps = this.stamps = []
      const decoder = new AudioDecoder({
        output: samples => {
          try {
            const pts = stamps.shift()
            if (this.decoder !== decoder || this.paused || !(pts > this.cutoff)) return
            if (this.latest - pts > 120000) this.staleOutput++
            else this.forward(samples)
          } catch {
            this.fail()
          } finally {
            samples.close()
          }
        },
        error: () => { if (this.decoder === decoder) this.fail() },
      })
      this.decoder = decoder
      this.latest = this.cutoff = -1
      decoder.configure(aac(data))
      this.changed?.(true)
      for (const unit of this.pending) this.feed(...unit)
      this.pending.length = 0
      return
    }
    if (!this.decoder) {
      // Datagrams can overtake the configuration stream on either hop.
      // A datagram can also contain its predecessor. Keep the newest
      // four distinct units in playback order, even after reordering.
      if (this.paused || pts <= this.cutoff || this.pending.some(unit => unit[1] === pts)) return
      this.pending.push([data, pts, false, copy])
      this.pending.sort((a,b) => a[1] - b[1])
      if (this.pending.length > 4) {
        this.cutoff = this.pending.shift()[1]
        this.beforeConfig++
      }
      return
    }
    if (pts <= this.latest) return
    this.latest = pts
    if (this.paused) return
    if (this.stamps.length >= 8) {
      this.decoderBacklog++
      return
    }
    if (copy) this.recovered++
    this.stamps.push(pts)
    this.decoder.decode(new EncodedAudioChunk({type:'key', timestamp:pts, data}))
  }

  forward(samples) {
    const n = samples.numberOfFrames
    if (!n || n > 5760 || samples.sampleRate !== 48000) throw new Error('Invalid AAC output')
    const pcm = new Float32Array(2 * n)
    samples.copyTo(pcm.subarray(0,n), {planeIndex:0, format:'f32-planar'})
    if (samples.numberOfChannels === 1) pcm.set(pcm.subarray(0,n), n)
    else samples.copyTo(pcm.subarray(n), {planeIndex:1, format:'f32-planar'})
    // Check either channel before handing the buffer to the worklet.
    // Ignore tiny AAC residuals below -60 dBFS. Exit on the first hit.
    this.lastDecoded = performance.now()
    for (let i = 0; i < pcm.length; i++) {
      if (Math.abs(pcm[i]) >= .001) {
        this.lastSignal = this.lastDecoded
        break
      }
    }
    const data = this.trim ? shorten(pcm, n) : pcm
    this.trim = false
    this.shortened += n - data.length/2
    const period = waveMatch(data, data.length/2, true)
    this.port.postMessage({pcm:data, period, stable:sustained(data, data.length/2, period)}, [data.buffer])
  }

  fail() {
    if (this.closed) return
    this.close()
    this.changed?.(false)
  }

  close() {
    if (this.closed) return
    this.closed = true
    this.pending.length = 0
    this.port.postMessage('end')
    this.port.close()
    const old = this.decoder
    this.decoder = null
    retire(old)
  }
}
