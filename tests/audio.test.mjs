import assert from 'node:assert/strict'
import test from 'node:test'
import { AudioOutput } from '../web/output.js'
import { AudioSink, supportsAAC } from '../web/audio.js'

test('AAC capture requires a working decoder for the actual format', async () => {
  globalThis.AudioDecoder = { isConfigSupported: async cfg => {
    assert.equal(cfg.codec, 'mp4a.40.2')
    assert.equal(cfg.sampleRate, 48000)
    assert.equal(cfg.numberOfChannels, 2)
    assert.deepEqual([...cfg.description], [0x11, 0x90])
    return {supported: true}
  }}
  try {
    assert.equal(await supportsAAC(), true)
    AudioDecoder.isConfigSupported = async () => ({supported: false})
    assert.equal(await supportsAAC(), false)
    AudioDecoder.isConfigSupported = async () => { throw new Error('not available') }
    assert.equal(await supportsAAC(), false)
  } finally {
    delete globalThis.AudioDecoder
  }
})

// Run the same processor against a deterministic 48 kHz render clock.
let Playout
globalThis.AudioWorkletProcessor = class {
  port = {postMessage: data => { this.stats = data }}
}
globalThis.registerProcessor = (name, type) => {
  assert.equal(name,'wt-playout')
  Playout = type
}
await import('../web/playout.js')
delete globalThis.AudioWorkletProcessor
delete globalThis.registerProcessor

function setup() {
  globalThis.currentFrame = 0
  const queue = new Playout()
  const feed = (v=1) => {
    const pcm = new Float32Array(2048)
    pcm.fill(v,0,1024)
    pcm.fill(-v,1024)
    queue.port.onmessage({data:{pcm,period:0}})
  }
  const play = (n=128) => {
    const channels = [new Float32Array(n), new Float32Array(n)]
    assert(queue.process([], [channels]))
    globalThis.currentFrame += n
    return channels
  }
  return {queue,feed,play}
}

test('audio starts with a short lead, stays stereo and resumes after a quantum-aligned gap', () => {
  const {queue,feed,play} = setup()
  feed(.5)
  assert(play(1152)[0].every(x => !x))
  const [left,right] = play(1024)
  assert.equal(left[63],.5)
  assert.equal(right[63],-.5)
  assert(left.at(-1) < .01)
  assert(play()[0].every(x => !x))
  assert.equal(queue.underruns,0)
  feed()
  assert.equal(queue.underruns,0)
  assert.equal(queue.lead,1536)
  play(1536)
  const [resumed] = play()
  assert.equal(resumed[63],1)
  assert.equal(queue.underruns,1)
  assert.equal(queue.stats.dryMs,128/48)
  assert.equal(queue.stats.gapMs,1536/48)
})

test('a decoder burst shortens refill after a gap without moving the deadline later', () => {
  for (const wait of [0, 1152]) {
    const {queue,feed,play} = setup()
    feed(.25)
    play(1152 + 1024 + 304)
    feed(.5)
    if (wait) play(wait)
    feed(.75)
    // After 6.33 ms dry, the second packet leaves at most the original
    // 32 ms gap, or 12 ms more to buffer when the pair arrived together.
    const remaining = wait ? 1536 - 304 - wait : 576
    const [left,right] = play(remaining + 2048)
    assert(left.subarray(0,remaining).every(x => x === 0))
    assert.equal(left[remaining + 63],.5)
    assert.equal(right[remaining + 1024 + 63],-.75)
    assert.equal(queue.underruns,1)
    assert.equal(queue.stats.dryMs,304/48)
    assert.equal(queue.stats.gapMs,(304 + wait + remaining)/48)
    assert.equal(queue.dropped,0)
  }
})

test('a sustained burst can resume at the learned lead with a full packet in reserve', () => {
  for (const mode of ['ready', 'attack', 'late', 'depleted']) {
    const {queue,feed,play} = setup()
    feed(.25)
    play(1152 + 1024 + 304)
    feed(.5)
    play(mode === 'late' ? 1024 : 384)
    if (mode === 'depleted') queue.reserve = 0
    const prior = queue.extended
    queue.push(new Float32Array(2048).fill(.5), 48, mode !== 'attack')
    const [left] = play()
    if (mode === 'ready') {
      assert.equal(left[63], .5)
      assert.equal(queue.stats.gapMs, (304 + 384) / 48)
    } else {
      assert(left.every(v => v === 0))
    }
    assert.equal(queue.extended, prior)
    assert.equal(queue.dropped, 0)
  }
})

test('one stereo crossfade joins a whole overflow burst and mute cancels it', () => {
  const {queue,feed,play} = setup()
  feed(.5)
  play(1152 + 128)
  for (let i = 0; i < 40; i++) feed(-.5)
  assert.equal(queue.dropped,36)
  assert.equal(queue.startupDropped,0)
  const [left,right] = play()
  assert.equal(left[0],.5)
  assert.equal(left[63],-.5)
  for (let i = 1; i < left.length; i++) {
    assert(Math.abs(left[i] - left[i-1]) < .017)
    assert.equal(right[i],-left[i])
  }
  for (let i = 0; i < 4; i++) feed(.75)
  queue.port.onmessage({data:'clear'})
  feed(.25)
  const [fresh] = play(1152 + 128)
  assert(fresh.subarray(0,1152).every(v => v === 0))
  assert.equal(fresh[1152],.25/64)
  assert.equal(fresh.at(-1),.25)
})

test('render handles partial gaps and limits queue growth after a burst', () => {
  const {queue,feed,play} = setup()
  for (let i=1;i<=50;i++) feed(i/64)
  assert.equal(queue.dropped,45)
  assert.equal(queue.startupDropped,45)
  assert(queue.length <= 5760)
  assert.equal(queue.start, 0) // the burst already covered the desired lead
  const [tail] = play(5120+128)
  assert.equal(queue.stats.startupDropped,45)
  assert.equal(tail[64],46/64)
  assert.equal(tail[4100],50/64)
  assert.equal(tail.at(-1),0)
  for(let i=0;i<6;i++) {
    play(576)
    feed()
    play(queue.lead + 1024 + 128)
  }
  assert.equal(queue.lead,3072)
  assert.equal(queue.underruns,6)
  queue.port.onmessage({data:'clear'})
  assert.equal(queue.lead,1152)
  assert.equal(queue.length,0)
  queue.port.onmessage({data:'end'})
  assert.equal(queue.process([], [[]]),false)
})

test('the playout clock tolerates a varying render quantum without skipping samples', () => {
  const {queue,feed,play} = setup()
  feed(.75)
  feed(.5)
  const samples = []
  for (const n of [480,480,480,256,512,384,256,352]) samples.push(...play(n)[0])
  assert.equal(samples.length,3200)
  assert.equal(samples[1151],0)
  assert.equal(samples[1152+64],.75)
  assert.equal(samples[1152+1023],.75)
  assert.equal(samples[1152+1024],.5)
  assert.equal(queue.underruns,0)
})

test('recent input distinguishes a silent stream, either channel, mute and missing units', () => {
  const sink = new AudioSink({postMessage(){}})
  const push = (l,r) => sink.forward({numberOfFrames:32, numberOfChannels:2, sampleRate:48000,
    copyTo(out,{planeIndex}) { out[31] = planeIndex ? r : l }})
  assert.equal(sink.signal(performance.now()),'waiting')
  push(0,-.00005)
  assert.equal(sink.signal(performance.now()),'quiet')
  push(0,-.1)
  assert.equal(sink.signal(performance.now()),'present')
  const at = sink.lastDecoded
  assert.equal(sink.signal(at+5001),'waiting')
  sink.setPaused(true)
  sink.setPaused(false)
  assert.equal(sink.signal(performance.now()),'waiting')
  push(.005,0)
  assert.equal(sink.signal(performance.now()),'present')
  assert(!('lastSignal' in sink.snapshot()))
})

test('a sustained backlog drains without changing stereo phase or steady tone frequency', () => {
  const {queue,play} = setup()
  const port = {postMessage:data => queue.port.onmessage({data})}
  const sink = new AudioSink(port)
  queue.port.postMessage = data => port.onmessage({data})
  let unit = 0
  function send() {
    const base = 1024 * unit++
    sink.forward({numberOfFrames:1024, numberOfChannels:2, sampleRate:48000, timestamp:0,
      copyTo(out,{planeIndex}) {
        for (let i=0; i<out.length; i++) out[i] = (planeIndex ? -.5 : 1) * Math.sin(2*Math.PI*931*(base+i)/48000)
      }})
  }
  // Five units ready at once, then exactly one every 1024 frames.
  for (let i=0;i<4;i++) send()
  let crossings = 0, previous = 0, maxStep = 0
  for (let i=0;i<1500;i++) {
    if (i%8 === 0) send()
    const [left,right] = play()
    for (let j=0;j<left.length;j++) {
      assert.equal(left[j]+2*right[j],0)
      if (previous <= 0 && left[j] > 0) crossings++
      maxStep = Math.max(maxStep,Math.abs(left[j]-previous))
      previous = left[j]
    }
  }
  assert.equal(queue.underruns,0)
  assert.equal(queue.dropped,0)
  assert(sink.snapshot().shortenedMs >= 48)
  assert(sink.snapshot().queuedMs <= 60)
  assert(Math.abs(crossings/4 - 931) < 1)
  assert(maxStep < .14)
})

test('repeated packet gaps keep the learned lead until delivery settles', () => {
  const {queue,play} = setup()
  const port = {postMessage:data => queue.port.onmessage({data})}
  const sink = new AudioSink(port)
  queue.port.postMessage = data => port.onmessage({data})
  // A short transient cannot use tone extension to mask a late packet.
  const samples = {numberOfFrames:1024, numberOfChannels:1, sampleRate:48000,
    copyTo(out) {out[600] = .25}}
  let due = 0
  function run(until, jitter) {
    while (currentFrame < until * 48000) {
      // Delay one packet by 35 ms every 750 ms. Its successors wait
      // behind it and arrive together in presentation order.
      while (due <= currentFrame) {
        if (jitter && due > 96000 && (due - 96000) % 36000 < 1024 && currentFrame < due + 1680) break
        sink.forward(samples)
        due += 1024
      }
      play()
    }
  }
  run(8, true)
  assert.equal(queue.underruns, 1)
  assert.equal(queue.dropped, 0)
  run(20, false)
  assert.equal(queue.underruns, 1)
  assert.equal(queue.lead, 1152)
})

test('late packets use a bounded matched tail without a pitch jump or stereo drift', () => {
  const {queue,play} = setup()
  const sink = new AudioSink({postMessage:data => queue.port.onmessage({data})})
  let base=0, previous=0, largest=0, crossings=0
  for (let i=0; i<192; i++) {
    // A 48 ms delivery gap on top of the usual 21.33 ms packet interval.
    if (i < 80 ? i%8 === 0 : i >= 98 && (i-98)%8 === 0) {
      sink.forward({numberOfFrames:1024,numberOfChannels:2,sampleRate:48000,timestamp:0,
        copyTo(out,{planeIndex}) {
          for (let j=0;j<1024;j++) out[j] = (planeIndex ? -.5 : 1) * Math.sin(2*Math.PI*931*(base+j)/48000)
        }})
      base+=1024
    }
    const [left,right]=play()
    for(let j=0;j<left.length;j++) {
      assert.equal(left[j]+2*right[j],0)
      if (previous <= 0 && left[j] > 0) crossings++
      largest=Math.max(largest,Math.abs(left[j]-previous))
      previous=left[j]
    }
  }
  assert.equal(queue.underruns,0)
  assert(queue.extended > 0 && queue.extended <= 1920)
  const prior = queue.extended, remaining = queue.reserve
  assert(Math.abs(crossings - 931*(192*128-1152)/48000) < 2)
  assert(largest < .15)
  for(let i=0;i<80;i++)play()
  assert.equal(queue.length,0)
  assert(queue.extended - prior <= remaining + 1024)
  assert(play()[0].every(x => x===0))
})

test('two nearby late bursts share a reserve without sustaining the last packet', () => {
  const {queue,play} = setup()
  const pcm = new Float32Array(2048).fill(.1)
  // Model the 48 kHz render clock. Hit two 45 ms delivery slips in the
  // same half second, followed by an indefinitely stalled sender.
  let next = 0, packets = 0
  for (let tick=0; tick<176; tick++) {
    if (tick === next) {
      queue.push(pcm, 360, false)
      packets++
      next += 8
      if (packets === 6 || packets === 9) next += 17
    }
    play()
  }
  assert.equal(queue.underruns,0)
  assert(queue.extended > 1920)
  const before = queue.extended
  for (let i=0;i<400;i++) play()
  assert(queue.extended - before <= 1920)
  assert.equal(queue.length,0)
  assert(play()[0].every(x => !x))
})

test('only a sustained stereo packet can bridge a longer delay, within a shared limit', () => {
  for (const attack of [false,true]) {
    const {queue,play} = setup()
    const sink = new AudioSink({postMessage:data => queue.port.onmessage({data})})
    const send = start => sink.forward({numberOfFrames:1024,numberOfChannels:2,sampleRate:48000,
      copyTo(out,{planeIndex}) {
        for (let j=0;j<1024;j++) out[j] = .5 * Math.sin(2*Math.PI*931*(start+j)/48000)
        // Identical tails. A change near the beginning of just one
        // channel rules out borrowing time against the next unit.
        if (attack && planeIndex) out.fill(0,0,128)
      }})
    send(0)
    for (let i=0;i<8;i++) play()
    send(1024)
    for (let i=0;i<36;i++) play() // 96 ms between packets
    assert(queue.extended > 0 && queue.extended <= 1920 + 1024)
    if (attack) {
      assert(queue.extended <= 1920)
      assert.equal(queue.length,0)
    } else {
      assert(queue.length > 0)
      send(2048)
      for (let i=0;i<64;i++) play()
      assert.equal(queue.underruns,0)
      assert.equal(queue.length,0)
      assert(queue.reserve >= -1024 && queue.reserve < 0)
    }
  }
})

test('a sustained period can use the remaining reserve once across a long delivery gap', () => {
  for (const interrupted of [false, true]) {
    const {queue, play} = setup()
    const sink = new AudioSink({postMessage:data => queue.port.onmessage({data})})
    for (let k = 0; k < 10; k++) {
      const hz = interrupted && k === 7 ? 440 : 931
      sink.forward({numberOfFrames:1024, numberOfChannels:2, sampleRate:48000,
        copyTo(out) {
          for (let i = 0; i < 1024; i++) out[i] = .5 * Math.sin(2*Math.PI*hz*(k*1024+i)/48000)
        }})
      if (k < 9) for (let i = 0; i < 8; i++) play()
    }
    assert.equal(queue.extended, 0)
    for (let i = 0; i < 51; i++) play()
    assert.equal(queue.length === 0, interrupted)
    for (let i = 0; i < 40; i++) play()
    assert.equal(queue.length, 0)
    assert(queue.extended <= (interrupted ? 1920 : 3840) + 1024)
    assert(queue.reserve >= -1024)
    assert(play()[0].every(x => x === 0))
  }
})

test('a transient or silent packet does not become a repeating sound', () => {
  const sent=[]
  const sink=new AudioSink({postMessage:data=>sent.push(data)})
  for (const amplitude of [0,.7]) {
    sink.forward({numberOfFrames:1024,numberOfChannels:1,sampleRate:48000,timestamp:0,
      copyTo(out) {out[1003]=amplitude}})
  }
  assert.deepEqual(sent.map(x => x.period),[0,0])
})

test('redundant datagrams do not displace distinct AAC units before configuration', () => {
  const port = {postMessage() {}}
  const sink = new AudioSink(port)
  const sent = []
  globalThis.EncodedAudioChunk = class {constructor(data) {Object.assign(this,data)}}
  globalThis.AudioDecoder = class {
    constructor(callbacks) {this.callbacks = callbacks}
    configure() {}
    decode(chunk) {sent.push(chunk.timestamp)}
  }
  const input = Uint8Array.of(1)
  try {
    // Reorder two datagrams and deliver an older one last. A copy can
    // arrive before either the codec config or the primary.
    for (const i of [1,3,2,4,0]) {
      if (i) sink.feed(input,(i-1)*21000,false,true)
      sink.feed(input,i*21000,false)
    }
    sink.feed(Uint8Array.of(0x11,0x90),0,true)
    assert.deepEqual(sent,[21000,42000,63000,84000])
    for (let i=5;i<=10;i++) sink.feed(input,i*21000,false)
    let closed = false
    sink.decoder.callbacks.output({close(){closed=true}})
    assert(closed)
    port.onmessage({data:{dropped:3,startupDropped:2,queuedMs:90}})
    const {dropped,dropReasons}=sink.snapshot()
    assert.deepEqual(dropReasons, {beforeConfig:1,decoderBacklog:2,staleOutput:1,startupOverflow:2,playoutOverflow:1})
    assert.equal(dropped,7)
    assert.equal(sent.length,8)
  } finally {
    delete globalThis.EncodedAudioChunk
    delete globalThis.AudioDecoder
  }
})

test('late configuration, mute and decoder retirement cannot replay old audio', async () => {
  const sent = [], decoded = []
  const port = {postMessage(v) {sent.push(v)}, close() {this.closed = true}}
  globalThis.EncodedAudioChunk = class {constructor(data) {Object.assign(this,data)}}
  let drain
  globalThis.AudioDecoder = class {
    constructor(callbacks) { this.callbacks = callbacks }
    configure() {this.state='configured'}
    decode({timestamp}) {decoded.push(timestamp)}
    flush() {return new Promise(resolve=>{drain=resolve})}
    close() {this.state='closed'}
  }
  const sink = new AudioSink(port)
  const packet = Uint8Array.of(1)
  const output = (decoder,timestamp) => {
    let closed = false
    decoder.callbacks.output({timestamp, numberOfFrames:1024, numberOfChannels:2, sampleRate:48000,
      copyTo(a, options) {a.fill(options.planeIndex ? .5 : -.5)},
      close() {closed=true},
    })
    assert(closed)
  }
  try {
    for (let i=0;i<8;i++) sink.feed(packet,i*21000,false)
    sink.feed(Uint8Array.of(0x11,0x90),0,true)
    const decoder = sink.decoder
    assert.deepEqual(decoded,[84000,105000,126000,147000])
    output(decoder,84000)
    assert.equal(sent[0].pcm[0],-.5)
    assert.equal(sent[0].pcm[1024],.5)
    sink.setPaused(true)
    sink.feed(packet,168000,false)
    sink.setPaused(false)
    output(decoder,147000)
    sink.feed(packet,168000,false,true)
    assert.equal(sent[1],'clear')
    assert.equal(sent.length,2)
    assert.equal(decoded.length,4)
    output(decoder,168000)
    output(decoder,189000)
    assert.equal(sent.length,2)
    // A decoder can continue its output clock as if no packets were lost.
    // Input has advanced by a second and must immediately be audible again.
    sink.feed(packet,1176000,false)
    output(decoder,210000)
    assert.equal(sent[2].pcm[1024],.5)
    sink.close()
    output(decoder,231000)
    assert.equal(sent.at(-1),'end')
    assert(port.closed)
    assert.equal(decoder.state,'configured')
    drain()
    await Promise.resolve()
    assert.equal(decoder.state,'closed')
  } finally {
    delete globalThis.EncodedAudioChunk
    delete globalThis.AudioDecoder
  }
})

test('one audio context can switch sessions while respecting suspension and mute', async () => {
  const context = {
    state:'suspended',
    async resume() {this.state='running';this.onstatechange()},
    async close() {this.state='closed'},
  }
  const output = new AudioOutput(context,()=>{})
  await output.setMuted(true)
  output.resumeFromGesture()
  assert(output.paused)
  assert.equal(context.state,'suspended')
  await output.setMuted(false)
  assert(!output.paused)
  const next = new AudioOutput(output.takeContext(),()=>{})
  assert.equal(output.takeContext(),null)
  assert.equal(context.state,'running')
  context.state='interrupted'
  context.onstatechange()
  next.resumeFromGesture()
  assert.equal(context.state,'running')
  next.fail()
  assert.equal(context.state,'closed')
  assert(next.failed)
})
