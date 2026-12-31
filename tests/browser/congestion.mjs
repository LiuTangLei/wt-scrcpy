// Run the real relay and USB host against a synthetic encoder and a private
// loopback bottleneck. No system network settings, root privileges or phone.
import assert from 'node:assert/strict'
import { createSocket } from 'node:dgram'
import { writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { run, observeStream } from './fixture.mjs'
import { indexFrames } from './sequence.mjs'

// A second topology puts the bottleneck on the home uplink while a
// simulated contact stays pressed through the bandwidth change.
const fps = Number(process.env.FPS || 60)
assert([60,120].includes(fps), 'Set FPS to 60 or 120')
const gop = fps / 4
const mode = process.env.LINK || 'downlink'
// Each step contains its end time (seconds), downstream or upstream cap (Mbit/s),
// and optional independent loss probability. All other limits are in ms.
const lossSteps = [[5,14,0], [14,14,.004], [25,14,.012], [30,14,0]]
const plans = {
  downlink: {oneWayMs:8, steps:[[5,14], [18,1.75], [30,14]]},
  uplink: {uplink:true, oneWayMs:24, queueMs:90, steps:[[5,14], [18,2.4], [30,14]]},
  delay: {uplink:true, oneWayMs:24, queueMs:90, steps:[[5,14], [18,14], [30,14]]},
  variable: {oneWayMs:8, steps:[[5,14], [12,1.75], [20,14], [27,1.45], [30,14]]},
  narrow: {oneWayMs:20, steps:[[5,14], [14,1.15], [25,.94], [30,14]]},
  recovery: {oneWayMs:14, steps:[[5,14], [14,1.6], [21,3], [30,14]]},
  loss: {oneWayMs:20, steps:lossSteps},
  'loss-uplink': {uplink:true, oneWayMs:24, steps:lossSteps},
}
assert(Object.hasOwn(plans, mode), 'Unknown LINK test')
const {uplink, oneWayMs, queueMs = 110, steps:schedule} = plans[mode]
const delayOnly = mode === 'delay'
const lossTest = schedule === lossSteps
const scheduledOnly = process.env.SYNC === 'scheduled'
const steps = schedule.map(([end, mbps, loss], i) => ({
  start:i ? schedule[i-1][0] : 0, end, mbps, loss,
}))

function prepare({generate, encoder, format, dir, codec}) {
  assert.equal(codec,'h264','The congestion fixture uses H.264')
  if (scheduledOnly) writeFileSync(join(dir,'scheduled-only'), '')
  const ladder = []
  const rates = [550,800,1000,1250,1500,1750,2000,2500,3000,3500,4000]
  if (fps === 120) rates.push(4500,5000,5500,6000)
  for (const height of [960,800,640]) {
    for (const kbps of rates) {
      const width = height * 9 / 20
      const name = height + '-' + kbps + '.h264'
      const rate = kbps + 'k'
      generate('-i','testsrc2=size=' + width + 'x' + height + ':rate=' + fps,
        '-frames:v',String(fps),'-pix_fmt','yuv420p','-an','-c:v',encoder,
        '-preset','veryfast','-tune','zerolatency','-threads','1','-g',String(gop),
        '-b:v',rate,'-maxrate',rate,'-bufsize', Math.floor(kbps/3) + 'k',
        '-x264-params','repeat-headers=1:aud=1:scenecut=0:bframes=0:nal-hrd=cbr:force-cfr=1',
        '-f',format,name)
      const frames = indexFrames(dir,format,name,fps)
      assert(frames.every(([key], i) => key === (i % gop === 0)))
      ladder.push({name, height, bitrate:kbps*1000, frames})
    }
  }
  writeFileSync(join(dir,'ladder.json'), JSON.stringify({fps,gop,ladder}))
}

// Keep both endpoints on the relay's advertised port. Each IPv4 client gets
// a distinct IPv6 socket on ::1, so encrypted datagrams remain unmodified.
class LoopbackLink {
  peers = new Map()
  drops = steps.map(() => 0)
  trials = steps.map(() => 0)
  losses = steps.map(() => 0)
  seed = 8421
  free = 0
  attach(front) {
    this.front = front
    const port = front.address().port
    front.on('message', (data, from) => {
      if (from.address !== '127.0.0.1') return
      let peer = this.peers.get(from.port)
      if (!peer) {
        if (this.peers.size >= 2) return
        // The fixture brings up the outbound host before launching Chromium.
        const host = this.peers.size === 0
        const back = createSocket('udp6')
        back.bind(0,'::1')
        back.on('message', (packet, remote) => {
          if (remote.address !== '::1' || remote.port !== port) return
          const send = () => front.send(packet,from.port,'127.0.0.1')
          if (host && uplink) this.later(send,oneWayMs)
          else if (host || uplink) send()
          else this.shape(packet.length,send)
        })
        peer = {host,back}
        this.peers.set(from.port,peer)
      }
      const send = () => peer.back.send(data,port,'::1')
      if (peer.host && uplink) this.shape(data.length, send)
      else if (peer.host || uplink) send()
      else this.later(send,oneWayMs)
    })
  }
  later(send, ms) {
    // Change propagation time without reducing capacity. A gradual
    // transition preserves datagram order when the path shortens.
    if (delayOnly && this.start) {
      const t = (performance.now()-this.start)/1000
      ms += 32 * Math.max(0, Math.min(1, (t-5)*4, (18.25-t)*4))
    }
    setTimeout(() => { if (this.front) send() }, Math.round(ms))
  }
  shape(size,send) {
    const now = performance.now()
    const t = this.start ? (now - this.start)/1000 : 0
    let i = steps.findIndex(s => t < s.end)
    if (i < 0) i = steps.length-1
    this.free = Math.max(now,this.free)
    if (this.free-now > queueMs) {
      this.drops[i]++
      return
    }
    this.free += 8*size/(1000*steps[i].mbps)
    // Loss is on the media leg after serialization. QUIC will recover
    // stream bytes, but a datagram may need its in-band copy.
    if (lossTest && this.start && t >= 0 && t < 30) {
      this.trials[i]++
      if (steps[i].loss) {
        this.seed = (Math.imul(this.seed,1664525) + 1013904223) >>> 0
        if (this.seed / 2**32 < steps[i].loss) {
          this.losses[i]++
          return
        }
      }
    }
    this.later(send,oneWayMs + this.free-now)
  }
  close() {
    this.front?.close()
    this.front = null
    for (const {back} of this.peers.values()) back.close()
  }
}

const link = new LoopbackLink()
await run(prepare, async ({page,origin,token,read,errors}) => {
  await page.goto(origin)
  const worker = await observeStream(page)
  await page.selectOption('#codec','h264')
  await page.check('#audio')
  await page.check('#connect [name=quality][value=balanced]',{force:true})
  await page.check('#connect [name=fps][value="' + fps + '"]',{force:true})
  await page.fill('#token',token)
  await page.press('#token','Enter')
  await page.locator('#display').waitFor()
  await page.waitForFunction(() => window.analysis.matches >= 8)
  // Start at a full loop boundary. Varying browser launch times should
  // not change which part of the GOP encounters the bandwidth drop.
  const source = Number(read('source-ms'))
  const firstFrame = Math.ceil((Date.now()+2000-source)/1000) * fps
  const epoch = source + firstFrame * 1000/fps
  const timeUTC = new Date(epoch).toISOString()
  link.start = performance.now() + epoch - Date.now()
  await worker.evaluate(ms => self.startMonitor({epoch:ms,duration:30000}),epoch)
  if (uplink) {
    const r = await page.locator('#display').boundingBox()
    await page.waitForTimeout(epoch+4000-Date.now())
    await page.mouse.move(r.x+r.width/2,r.y+r.height/2)
    await page.mouse.down()
    await page.waitForTimeout(epoch+9000-Date.now())
    await page.mouse.move(r.x+r.width*.62,r.y+r.height*.6,{steps:8})
    await page.mouse.up()
  }
  await page.waitForTimeout(epoch + 30000 - Date.now())
  const {frames,limits,audio,gaps:silences,padding,tail,startup} = await worker.evaluate(() => self.stopMonitor())
  assert.deepEqual(errors,[])
  const events = read('events').split('\n')
  assert.equal(events.filter(s => s.startsWith('start ')).length,1,'unexpected restart')
  assert(await page.locator('body.live:not(.recovering)').count())
  assert(frames.length && limits.length && link.peers.size === 2,'incomplete run')
  const round = n => Math.round(n*100)/100
  const p95 = a => a.length ? round(a.sort((x,y) => x-y)[Math.ceil(.95*a.length)-1]) : null
  const baseline = Math.min(...frames.map(f => f.offset))
  // Assign cross-boundary gaps to the window when drawing resumes. Preserve
  // the final wait separately in case the session ends during a freeze.
  const windows = steps.map((s,i) => {
    const sample = frames.filter(f => f.ms >= s.start*1000 && f.ms < s.end*1000)
    const gaps = sample.map(f => f.gap)
    const sound = audio.filter(ms => ms >= s.start*1000 && ms < s.end*1000)
    const interruptions = silences.filter(a => a.ms >= s.start*1000 && a.ms < s.end*1000)
    const loss = lossTest ? {attempts:link.trials[i], randomDrops:link.losses[i]} : {}
    return {...s, ...loss, droppedDatagrams:link.drops[i] + link.losses[i], drawnFps:round(sample.length/(s.end-s.start)),
      drawGapP95Ms:p95(gaps), longestDrawGapMs:gaps.length ? round(Math.max(...gaps)) : null,
      gapsOver100Ms:gaps.filter(g => g > 100).length,
      excessDelayP95Ms:p95(sample.map(f => f.offset-baseline)),
      audioBuffers:sound.length, audioUnderruns:interruptions.length,
      audioExtendedMs:padding.filter(a => a.ms >= s.start*1000 && a.ms < s.end*1000).reduce((n,a) => n+a.extra,0),
      longestAudioGapMs:sound.length ? round(Math.max(0,...interruptions.map(a => a.gap))) : null}
  })
  if (uplink) {
    const down = events.findIndex(s => s.startsWith('touch 0 '))
    const up = events.findIndex(s => s.startsWith('touch 1 '))
    assert(down >= 0 && up > down, 'contact did not reach the test device')
    const during = events.slice(down,up)
    if (!delayOnly && !lossTest) assert(during.some(s => s.startsWith('limits ')), 'no live rate change while holding')
    assert(!during.some(s => s.startsWith('limits ') && !s.endsWith(' 0')), 'resized mid-gesture')
  }
  const tracks = events.filter(s => s.startsWith('track ')).map(s => {
    const [,frame,bps,height] = s.split(' ').map(Number)
    return {frame,bps,height}
  })
  const requests = events.filter(s => s.startsWith('sync ')).map(s => Number(s.split(' ')[1]))
  const stalls = frames.filter(f => f.gap > 80).map(f => ({
    ms:round(f.ms), gapMs:round(f.gap), excessDelayMs:round(f.offset-baseline),
  }))
  const audioAgeMs = audio.length ? round(30000 - audio.at(-1)) : null
  console.log(JSON.stringify({timeUTC, browserVersion:page.context().browser().version(),
    source:'synthetic H.264, ' + fps + ' FPS, AAC', route:'relay', link:uplink ? 'device uplink' : 'browser downlink', mode, oneWayMs, queueMs,
    extraOneWayMs:delayOnly ? 32 : 0, rampMs:delayOnly ? 250 : 0,
    startup, firstFrame, scheduledOnly, requests, stalls, windows, finalDrawAgeMs:round(tail), finalAudioBufferAgeMs:audioAgeMs, tracks, limits},null,2))
}, {network:link})
