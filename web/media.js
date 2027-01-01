import { AudioSink } from './audio.js'
import { KeyTransfers } from './health.js'
import { decoderConfig, retire } from './codecs.js'

const codecText = new TextDecoder()

// The boundaries of ReadableStream chunks have no relation to scrcpy frames.
class Bytes {
  constructor(stream) {
    this.reader = stream.getReader()
    this.tail = null
  }

  async take(size) {
    let result, offset = 0
    while (offset < size) {
      if (!this.tail) {
        const {value, done} = await this.reader.read()
        if (done) return null
        this.tail = value
      }
      let part = this.tail
      const left = size - offset
      if (part.length > left) {
        this.tail = part.subarray(left)
        part = part.subarray(0, left)
      } else {
        this.tail = null
      }
      if (part.length === size) return part
      result ??= new Uint8Array(size)
      result.set(part, offset)
      offset += part.length
    }
    return result
  }
}

const queueLimit = 5

// A WebTransport read can deliver a whole batch after a retransmission.
// Wait for the decoder's actual dequeue event, but never spend a full
// 120 Hz frame interval waiting for a stalled decoder.
function waitForRoom(decoder) {
  return new Promise(resolve => {
    const finish = () => {
      clearTimeout(timeout)
      decoder.removeEventListener('dequeue', drained)
      resolve()
    }
    const drained = () => {
      if (decoder.decodeQueueSize < queueLimit) finish()
    }
    const timeout = setTimeout(finish, 6)
    decoder.addEventListener('dequeue', drained)
  })
}

export class Player {
  constructor(canvas, audioPort, callbacks) {
    this.canvas = canvas
    this.ctx = canvas.getContext('2d', { alpha: false, desynchronized: true })
    this.audio = audioPort ? new AudioSink(audioPort, callbacks.soundChanged, callbacks.audioReport) : null
    this.callbacks = callbacks
    this.group = 0
    this.keys = new KeyTransfers()
    this.lastPaint = -Infinity
    this.frames = 0
    this.received = 0
    this.decoded = 0
    this.updates = 0
    this.bytes = 0
  }

  async listen(transport) {
    if (this.audio) this.soundPackets(transport.datagrams).catch(() => this.audio.fail())
    const streams = transport.incomingUnidirectionalStreams.getReader()
    while (!this.closed) {
      const {value, done} = await streams.read()
      if (done) return
      this.receive(new Bytes(value)).catch(error => {
        // A stream reset drops an incomplete group. The other stream will
        // have its own independently decodable key frame.
        if (!this.closed && error.name !== 'WebTransportError' && error.name !== 'AbortError') {
          this.callbacks.fail(error.message)
        }
      })
    }
  }

  async receive(reader) {
    const type = (await reader.take(1))?.[0]
    if (type === 3) return this.audio?.fail()
    if (type === 2) {
      try {
        await this.receiveAudio(reader)
      } catch {
        // Loss of the independent audio stream does not interrupt control.
      } finally {
        this.audio?.fail()
      }
      return
    }
    if (type !== 1) return
    let group = 0, width, height, codec, key = false
    while (!this.closed) {
      const h = await reader.take(12)
      if (!h) break
      const record = new DataView(h.buffer, h.byteOffset, 12)
      if (h[0] & 128) {
        group = record.getUint32(0) & 0x7fffffff
        width = record.getUint32(4)
        height = record.getUint32(8)
        const length = (await reader.take(1))?.[0]
        if (!length || length > 48) return
        const name = await reader.take(length)
        if (!name) return
        codec = codecText.decode(name)
        key = true
        continue
      }
      const size = record.getUint32(8)
      if (!size || size > 9 * 1024 * 1024) throw new Error('视频数据长度异常')
      const data = await reader.take(size)
      if (!data || this.closed) break
      const pts = (record.getUint32(0) & 0x1fffffff) * 4294967296 + record.getUint32(4)
      this.bytes += size
      this.received++
      if (pts > (this.receivedAt || 0)) {
        this.receivedAt = pts
        this.arrival = performance.now()
        this.callbacks.arrived?.(pts, this.arrival)
        this.keys.frame(pts, this.arrival, size, key)
      }
      if (group < this.group || (group !== this.group && !key)) continue
      if (!key && !this.waitForKey && this.decoder?.decodeQueueSize >= queueLimit) {
        await waitForRoom(this.decoder)
        if (this.closed || group !== this.group) continue
      }
      if (!this.waitForKey && this.decoder?.decodeQueueSize >= queueLimit) {
        this.decoder.reset()
        this.waitForKey = true
        if (!key) {
          this.callbacks.sync()
          this.recovery = setTimeout(() => this.callbacks.refresh(), 550)
        }
      }
      if (key) {
        clearTimeout(this.recovery)
        this.group = group
        await this.configure(codec, width, height, group)
        if (this.closed || group !== this.group) continue
      }
      if (!this.waitForKey && this.decoder) {
        const chunk = {type:key ? 'key' : 'delta', timestamp:pts, data}
        // A whole or reassembled frame owns its buffer. A subarray may
        // share storage with the next header, which must stay readable.
        if (data.byteLength === data.buffer.byteLength) chunk.transfer = [data.buffer]
        this.decoder.decode(new EncodedVideoChunk(chunk))
      }
      key = false
    }
  }

  async configure(codec, width, height, group) {
    const config = [codec, width, height].join('/')
    if (this.config === config && !this.waitForKey) return
    const settings = await decoderConfig(codec, width, height)
    if (this.closed || group !== this.group) return
    if (!settings) throw new Error('浏览器无法解码设备输出的格式，请更换编码或降低画质')
    this.callbacks.decoder?.(settings)
    retire(this.decoder)
    this.config = config
    this.waitForKey = false
    const decoder = new VideoDecoder({
      output: frame => {
        try {
          if (this.closed || this.decoder !== decoder) return
          this.decoded++
          if (frame.timestamp <= this.drawnAt) return
          const resize = this.canvas.width !== width || this.canvas.height !== height
          // A decoder can keep several inputs queued for a whole swipe.
          // Skip stale outputs in the same 120 Hz interval, but keep
          // painting as it drains. The newest image never waits.
          const now = performance.now()
          if (!resize && decoder.decodeQueueSize > 1 && now - this.lastPaint < 8) return
          if (resize) {
            this.canvas.width = width
            this.canvas.height = height
          }
          if (resize || !this.frames) this.callbacks.resize(width, height)
          this.ctx.drawImage(frame, 0, 0, width, height)
          this.lastPaint = now
          this.drawnAt = frame.timestamp
          this.frames++
          this.callbacks.drawn?.(frame.timestamp)
          // Draw immediately. rAF measures how many refresh callbacks saw
          // a new frame and never gates the decoder or the input path.
          if (!this.refreshTick) this.refreshTick = requestAnimationFrame(() => {
            this.refreshTick = 0
            this.updates++
          })
          if (this.frames === 1) this.callbacks.firstFrame()
        } finally {
          frame.close()
        }
      },
      error: () => {
        if (!this.closed && this.decoder === decoder) this.callbacks.fail('解码失败，请更换编码或选择流畅画质')
      },
    })
    this.decoder = decoder
    decoder.configure(settings)
  }

  async soundPackets(datagrams) {
    if ('incomingMaxAge' in datagrams) datagrams.incomingMaxAge = 100
    const reader = datagrams.readable.getReader()
    while (!this.closed) {
      const {value, done} = await reader.read()
      if (done || this.closed) return
      if (value.length > 1100) continue
      this.audio.packetBytes += value.length
      let pos = 0
      for (let n = 0; n < 2 && pos + 12 < value.length; n++) {
        const h = new DataView(value.buffer, value.byteOffset + pos, 12)
        // MediaCodec can mark AAC units as key frames. The high bits
        // are flags, not part of the presentation timestamp.
        const pts = (h.getUint32(0) & 0x1fffffff) * 4294967296 + h.getUint32(4)
        const size = h.getUint32(8)
        pos += 12
        if (h.getUint8(0) & 64 || !Number.isSafeInteger(pts) || !size || pos + size > value.length) break
        const copy = n === 0 && pos + size < value.length
        this.audio.feed(value.subarray(pos, pos + size), pts, false, copy)
        pos += size
      }
    }
  }

  async receiveAudio(reader) {
    while (!this.closed) {
      const h = await reader.take(12)
      if (!h) return
      const record = new DataView(h.buffer, h.byteOffset, 12)
      const size = record.getUint32(8)
      if (!size || size > 65536) return
      const data = await reader.take(size)
      if (!data || this.closed) return
      const pts = (record.getUint32(0) & 0x1fffffff) * 4294967296 + record.getUint32(4)
      this.audio?.feed(data, pts, Boolean(h[0] & 64))
    }
  }

  close() {
    this.closed = true
    clearTimeout(this.recovery)
    cancelAnimationFrame(this.refreshTick)
    retire(this.decoder)
    this.audio?.close()
  }
}
