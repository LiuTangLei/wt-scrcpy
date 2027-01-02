import assert from 'node:assert/strict'
import test from 'node:test'
import { availableDecoders, decoderOffers } from '../web/codecs.js'
import { Player } from '../web/media.js'

test('the decoder probe requests hardware first and excludes unsupported formats', async () => {
  const probes = []
  globalThis.VideoDecoder = {
    async isConfigSupported(config) {
      const {codec, hardwareAcceleration} = config
      probes.push([codec.split('.')[0], hardwareAcceleration])
      assert.equal(config.optimizeForLatency, true)
      return {supported: codec.startsWith('hvc1') ||
        (codec.startsWith('avc1') && hardwareAcceleration === 'no-preference')}
    },
  }
  const offers = await decoderOffers('auto', 'fast', 120)
  assert.deepEqual(offers.map(o => [o.codec, o.preferHardware]), [['h265', true], ['h264', false]])
  const tried = id => probes.filter(item => item[0] === id).map(item => item[1])
  assert.deepEqual(tried('hvc1'), ['prefer-hardware'])
  assert.deepEqual(tried('avc1'), ['prefer-hardware', 'no-preference'])
  assert.deepEqual(await decoderOffers('av1', 'fast', 120), [])
  assert.deepEqual(await availableDecoders(), ['h265','h264'])
})

test('AV1 efficiency probes use a level that covers the preset and FPS', async t => {
  const saved = Object.getOwnPropertyDescriptor(globalThis, 'navigator')
  t.after(() => {
    if (saved) Object.defineProperty(globalThis, 'navigator', saved)
    else delete globalThis.navigator
    delete globalThis.VideoDecoder
  })
  globalThis.VideoDecoder = {isConfigSupported: async () => ({supported:true})}
  const probes = []
  const mediaCapabilities = {
    async decodingInfo({video}) {
      probes.push([video.contentType, video.height, video.framerate])
      return {supported:true, smooth:true, powerEfficient:true}
    },
  }
  Object.defineProperty(globalThis, 'navigator', {value:{mediaCapabilities}, configurable:true})
  for (const [quality, fps, level, height] of [
    ['detail', 0, '14', 3200], ['detail', 60, '13', 3200],
    ['balanced', 120, '14', 1600], ['fast', 60, '09', 1024],
  ]) {
    const [offer] = await decoderOffers('av1', quality, fps)
    assert.equal(offer.efficient, true)
    assert.deepEqual(probes.pop(), [`video/mp4; codecs="av01.0.${level}M.08"`, height, fps || 120])
  }
})

function video(...groups) {
  const chunks = [Uint8Array.of(1)]
  for (const [group, ...frames] of groups) {
    const h = new DataView(new ArrayBuffer(12))
    h.setUint32(0, group + 0x80000000)
    h.setUint32(4, 480)
    h.setUint32(8, 1024)
    const name = new TextEncoder().encode('hvc1.1.6.L90.B0')
    chunks.push(new Uint8Array(h.buffer), Uint8Array.of(name.length), name)
    for (const pts of frames) {
      const record = new DataView(new ArrayBuffer(12))
      record.setUint32(4, pts)
      record.setUint32(8, 1)
      chunks.push(new Uint8Array(record.buffer), Uint8Array.of(0))
    }
  }
  return {take(size) {
    const data = chunks.shift()
    if (data) assert.equal(data.length, size)
    return data
  }}
}

test('only complete frame buffers move to WebCodecs across split and coalesced transport reads', async () => {
  const received = []
  globalThis.EncodedVideoChunk = class {
    constructor(init) {
      this.own = Boolean(init.transfer)
      this.bytes = structuredClone(init.data, {transfer: init.transfer})
    }
  }
  let resolve, fail
  const done = new Promise((ok,no) => { resolve=ok; fail=no })
  globalThis.VideoDecoder = class {
    static async isConfigSupported() { return {supported:true} }
    decodeQueueSize = 0
    configure() {}
    decode({own,bytes}) {
      received.push([own, ...bytes])
      if (received.length === 3) resolve()
    }
  }
  const header = pts => [0,0,0,0,0,0,0,pts,0,0,0,3]
  const payload = Uint8Array.of(7,8,9)
  const input = new ReadableStream({start(c) {
    c.enqueue(Uint8Array.of(1,128,0,0,1,0,0,1,224,0,0,4,0,1,97, ...header(1),1))
    c.enqueue(Uint8Array.of(2,3, ...header(2),4,5,6, ...header(3)))
    c.enqueue(payload)
    c.close()
  }})
  const player = new Player({getContext() {}}, null, {fail})
  await player.listen({incomingUnidirectionalStreams:new ReadableStream({start(c) {
    c.enqueue(input)
    c.close()
  }})})
  await done
  assert.deepEqual(received, [[true,1,2,3],[false,4,5,6],[true,7,8,9]])
  assert.equal(payload.byteLength, 0)
})

test('a burst that drains after a few milliseconds keeps its reference frame', async () => {
  const accepted = []
  globalThis.EncodedVideoChunk = class { constructor(data) { Object.assign(this, data) } }
  globalThis.VideoDecoder = class extends EventTarget {
    static async isConfigSupported() { return {supported: true} }
    decodeQueueSize = 0
    configure() {}
    reset() { assert.fail('reset a draining decoder') }
    decode(c) {
      accepted.push(c.timestamp)
      if (++this.decodeQueueSize !== 5) return
      // An earlier notification may already be queued when the burst
      // fills the decoder. Only the second event actually makes room.
      setTimeout(() => this.dispatchEvent(new Event('dequeue')), 0)
      setTimeout(() => {
        this.decodeQueueSize = 0
        this.dispatchEvent(new Event('dequeue'))
      }, 3)
    }
  }
  const player = new Player({getContext() {}}, null, {})
  const frames = Array.from({length:13}, (_,i) => i+1)
  await player.receive(video([1, ...frames]))
  assert.deepEqual(accepted, frames)
})

test('decoder backlog skips dependent frames, resumes on a key and ignores late groups', async () => {
  const accepted = []
  let resets = 0, refreshes = 0, syncs = 0
  globalThis.EncodedVideoChunk = class { constructor(data) { Object.assign(this, data) } }
  globalThis.VideoDecoder = class extends EventTarget {
    static async isConfigSupported() { return {supported: true} }
    decodeQueueSize = 0
    configure() { this.state = 'configured' }
    async flush() {}
    close() { this.state = 'closed' }
    reset() { resets++; this.state = 'unconfigured' }
    decode(c) {
      assert.equal(this.state, 'configured')
      accepted.push([c.type, c.timestamp])
      if (c.timestamp === 1 || c.timestamp === 5) this.decodeQueueSize = 5
    }
  }
  const player = new Player({getContext() {}}, null, {sync() { syncs++ }, refresh() { refreshes++ }})
  await player.receive(video([1, 1, 2, 3], [3, 4, 5], [4, 6]))
  await player.receive(video([2, 7, 8]))
  assert.deepEqual(accepted, [['key', 1], ['key', 4], ['delta', 5], ['key', 6]])
  assert.equal(resets, 2)
  assert.equal(syncs, 1)
  await new Promise(resolve => setTimeout(resolve, 600))
  assert.equal(refreshes, 0)
})

test('AAC recovers one missing unit, ignores reordered originals and drops muted copies', async () => {
  const player = new Player({getContext: () => ({})}, {postMessage() {}}, {})
  const played = []
  const sink = player.audio
  globalThis.AudioDecoder = class {
    configure() { this.state = 'configured' }
    decode(chunk) { played.push(chunk.timestamp) }
  }
  const unit = n => {
    const data = new Uint8Array(13)
    const h = new DataView(data.buffer)
    h.setBigUint64(0, (1n << 61n) | BigInt(n))
    h.setUint32(8, 1)
    data[12] = n
    return data
  }
  const pair = (a,b) => Uint8Array.of(...unit(a), ...unit(b))
  const send = (...packets) => player.soundPackets({readable:new ReadableStream({
    start(controller) {
      for (const packet of packets) controller.enqueue(packet)
      controller.close()
    },
  })})
  globalThis.EncodedAudioChunk = class { constructor(data) { Object.assign(this,data) } }
  try {
    sink.feed(Uint8Array.of(0x11,0x90),0,true)
    await send(unit(0),pair(1,2),pair(0,1),pair(2,3),unit(4).subarray(0,12))
    assert.deepEqual(played,[0,1,2,3])
    assert.equal(sink.recovered,1)
    sink.setPaused(true)
    await send(pair(3,4))
    sink.setPaused(false)
    await send(pair(4,5))
    assert.deepEqual(played,[0,1,2,3,5])
    assert.equal(sink.recovered,1)
  } finally {
    delete globalThis.EncodedAudioChunk
    delete globalThis.AudioDecoder
  }
})

test('an occupied decoder still paints while a burst drains', async t => {
  let time = 0, emit, closed = 0
  const painted = []
  t.mock.method(performance, 'now', () => time)
  t.after(() => { delete globalThis.VideoDecoder })
  globalThis.VideoDecoder = class {
    static async isConfigSupported() { return {supported:true} }
    constructor({output}) { emit = output }
    configure() {}
    decodeQueueSize = 3
  }
  const surface = {width:1080, height:2400, getContext:() => ({
    drawImage(frame) { painted.push(frame.timestamp) },
  })}
  const player = new Player(surface, null, {resize() {}, firstFrame() {}})
  await player.configure('av01.0.08M.08', 1080, 2400, 0)
  const output = timestamp => emit({timestamp, close() { closed++ }})
  output(1)
  time = 1
  output(2)
  time = 9
  output(3)
  time = 18
  output(4)
  output(5)
  player.decoder.decodeQueueSize = 0
  output(6)
  time = 30
  output(5)
  assert.equal(closed, 7)
  assert.deepEqual(painted, [1, 3, 4, 6])
  assert.equal(player.drawnAt, 6)
})


test('page callbacks count a burst once and leave later draws for their own tick', () => {
  const changed = []
  const player = new Player({getContext() {}}, null, {tick:(t, update) => { if (update) changed.push(t) }})
  player.paints.push(20, 26, 44, 81)
  player.refresh([17, 33, 50, 67].map(t => performance.timeOrigin + t))
  assert.deepEqual(changed, [33, 50])
  assert.deepEqual(player.paints, [81])
  player.resetRefresh()
  player.refresh([1300 + performance.timeOrigin])
  assert.equal(player.updates, 2)
})

test('60 FPS pacing holds at most one early frame, clears on contact and releases on close', async t => {
  t.mock.timers.enable({apis:['setTimeout']})
  let now = 0, emit, active = false, released = 0
  t.mock.method(performance, 'now', () => now)
  t.after(() => { delete globalThis.VideoDecoder })
  globalThis.VideoDecoder = class {
    static async isConfigSupported() { return {supported:true} }
    constructor({output}) { emit = output }
    configure() {}
    close() {}
    decodeQueueSize = 0
  }
  const painted = []
  const canvas = {width:1080, height:2400, getContext:() => ({drawImage:f => painted.push(f.timestamp)})}
  const player = new Player(canvas, null, {resize() {}, firstFrame() {}, interactive:() => active})
  await player.configure('av01.0.08M.08', 1080, 2400, 0)
  const output = (n, ms) => {
    now = ms
    emit({timestamp:Math.round(n*1e6/60), close() { released++ }})
  }
  for (let i = 1; i <= 12; i++) output(i, i*1000/60)
  player.refresh([150,167,183,200].map(t => t + performance.timeOrigin))
  output(13, 207)
  assert.equal(painted.length, 12)
  now = 219
  t.mock.timers.tick(12)
  assert.equal(painted.length, 12)
  now = 220
  t.mock.timers.tick(1)
  assert.equal(painted.length, 13)
  output(14, 226)
  assert.equal(released, 13)
  output(15, 228)
  assert.equal(released, 14)
  active = true
  player.flush()
  output(16, 232)
  assert.equal(released, 16)
  assert.equal(painted.length, 16)
  active = false
  output(17, 235)
  player.close()
  t.mock.timers.tick(50)
  assert.equal(released, 17)
  assert.equal(painted.length, 16)
})

test('a draw just before composition survives the next refresh without buffering a second frame', () => {
  const player = new Player({getContext() {}}, null, {})
  const frame = (i, now, last) => player.pacer.delay(Math.round(i * 1e6 / 60), now, last, false)
  for (let i = 1; i <= 12; ++i) frame(i, i * 1000 / 60, (i - 1) * 1000 / 60)
  player.refresh([150, 167, 183, 200].map(t => t + performance.timeOrigin))
  assert.equal(frame(13, 202, 198), 17)
  assert.equal(frame(14, 226, 219), 10)
  assert.equal(frame(15, 252, 236), 1)
})

test('120 FPS on a slower page only holds nearby frames, and contact always paints immediately', () => {
  const player = new Player({getContext() {}}, null, {})
  const clock = ticks => player.refresh(ticks.map(t => t + performance.timeOrigin))
  const frame = (i, time, last, active = false) => player.pacer.delay(Math.round(i * 1e6 / 120), time, last, active)
  for (let i = 1; i <= 12; ++i) assert.equal(frame(i, i * 1000 / 120, (i - 1) * 1000 / 120), 0)
  clock([50, 67, 83, 100])
  assert.equal(frame(13, 102, 100), 10)
  assert.equal(frame(14, 111, 102), 0)
  clock([92, 100, 108, 117])
  assert.equal(frame(15, 120, 118), 6)
  assert.equal(frame(16, 128, 126, true), 0)
  // A previous draw already had a slot at 133.7 ms.
  assert.equal(frame(17, 138, 128), 0)
  assert.equal(frame(18, 144, 143), 6)
  assert.equal(frame(19, 280, 278), 0)
  clock([266, 275, 283, 291])
  player.resetRefresh()
  assert.equal(frame(20, 295, 292), 0)
})

test('video follows page refreshes, and contact or an expired clock cancels the wait', () => {
  for (const [fps, hz, ticks] of [
    [30, 60, [2, 2]], [24, 60, [2, 3, 2, 3]], [25, 60, [2, 2, 3, 2, 3]],
    [60, 120, [2, 2]], [30, 120, [4, 4]], [24, 120, [5, 5]],
  ]) {
    const { pacer } = new Player({getContext() {}}, null, {})
    const interval = 1000 / fps, step = 1000 / hz
    let count = 0
    const frame = (now, last, touch = false) =>
      pacer.delay(Math.round(++count * interval * 1000), now, last, touch)
    for (let i = 1; i <= 12; i++) frame(i * interval, (i - 1) * interval)
    let tick = 12 * interval
    for (const n of ticks) {
      pacer.clock([3, 2, 1, 0].map(i => performance.timeOrigin + tick - i * step))
      // The previous picture first becomes available one tick from here.
      const arrival = tick + n * step - 4
      assert.equal(frame(arrival, tick + 4), hz === 120 ? 6 : 7, fps + ' FPS on ' + hz + ' Hz')
      tick += n * step
    }
    assert.equal(frame(tick + 8, tick + 4, true), 0)
    if (fps < 60) assert.equal(frame(tick + 160, tick + 150), 0)
  }
})

test('pace the return to 60 FPS after a fling without mistaking a single missed frame for a cadence change', () => {
  const { pacer } = new Player({getContext() {}}, null, {})
  pacer.clock([50, 67, 83, 100].map(t => performance.timeOrigin + t))
  let pts = 0
  const frame = step => {
    pts += step
    return pacer.delay(Math.round(pts * 1000), pts - 7, pts - step, false)
  }
  for (let i = 0; i < 12; i++) frame(1000 / 120)
  assert.equal(frame(1000 / 60), 0)
  assert.equal(frame(1000 / 120), 10) // A close pair still uses the 120 FPS limit.
  for (let i = 0; i < 3; i++) assert.equal(frame(1000 / 60), 0)
  assert.ok(frame(1000 / 60) > 0)
})
