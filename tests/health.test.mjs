import assert from 'node:assert/strict'
import test from 'node:test'
import { PictureGuard, VideoTransfers, frameRates, LinkHistory, Cadence, MotionRun, signature } from '../web/health.js'
import { resultOf, touchSample, sourceNear60 } from '../web/insights.js'

test('the Android refresh hint requires sustained matching capture and draws below a 120 FPS request', () => {
  const tick = {durationMs: 995, source: 60, drawn: 59, over100Ms: 0}
  const steady = [tick, tick, tick]
  assert(sourceNear60(steady, 120))
  assert(!sourceNear60(steady, 60))
  assert(!sourceNear60([...steady, {...tick, source: 112, drawn: 111}], 120))
  for (const change of [{source: null}, {source: 0}, {drawn: 35}, {adjustments: 1}, {over100Ms: 1}]) {
    assert(!sourceNear60([tick, {...tick, ...change}, tick], 120))
  }
})

test('video transfers require three independent payload windows and forget idle capacity', () => {
  const t = new VideoTransfers()
  t.frame(0, 0, 0)
  for (let i = 1; i <= 3; i++) {
    t.frame(i * 200 - 100, 8000, 3)
    t.frame(i * 200, 8000, i === 2 ? 12 : 4)
    if (i < 3) assert.equal(t.rate(i * 200), 0)
  }
  assert.equal(t.rate(600), 8_000_000)
  assert.equal(t.rate(700), 0)
  t.partial = 46000
  assert.equal(t.rate(760), 2_300_000)
  t.frame(1000, 12000, 5)
  assert.equal(t.rate(1000), 0)
  for (let i = 1; i <= 5; i++) t.frame(1000 + i * 200, 1000, 0)
  assert.equal(t.rate(2000), 0)
  for (let i = 0; i < 30; i++) t.frame(2100, 100000, 0)
  assert.equal(t.rate(2100), 0)
})

test('batched refreshes use their own interval and count long gaps across samples', () => {
  const counters = {frames:0, received:0, decoded:0, updates:0, bytes:0, refreshAt:200}
  const rates = frameRates({...counters, frames:60, updates:56, refreshAt:1133}, counters, 1)
  assert.equal(rates.updates, 60)
  const c = new Cadence()
  for (const t of [0,17,33,67]) c.tick(t, true)
  const first = c.sample(rates, null, 1)
  assert.equal(first.updateP95Ms, 34)
  assert.equal(first.over25Ms, 1)
  c.tick(100, false)
  c.tick(134, true)
  const second = c.sample(rates, null, 1)
  assert.equal(second.updateMaxMs, 67)
  assert.equal(second.over42Ms, 1)
  assert.equal(second.ticks, 2)
  assert.equal(second.tickGaps, 2)
  c.reset()
  c.tick(1800, true)
  assert.equal(c.sample(rates, null, 1).updateMaxMs, null)
})

test('cadence captures cross-window stalls without confusing FPS stages or reusing old gaps', () => {
  const c = new Cadence()
  const sample = () => c.sample({received:59, decoded:58, fps:57, updates:56, drawnEdge:960, mbps:'1.6', rtt:28},
    {fps:60, bitrate:2000000, size:1024, captureQueueMs:11}, 1.02)
  for (let i = 0; i <= 60; i++) c.draw(i * 1000 / 60)
  sample()
  assert.deepEqual(c.points[0], {durationMs:1020, source:60, received:59, decoded:58, drawn:57, updated:56,
    mbps:1.6, targetBps:2000000, longEdge:1024, drawnEdge:960, captureQueueMs:11, rttMs:28, p95Ms:17, over100Ms:0,
    updateP95Ms:null, updateMaxMs:null, over25Ms:0, over42Ms:0,
    ticks:0, hostGaps:0, receiveGaps:0, drawGaps:0, tickGaps:0})
  c.arrive(10000, 1001)
  c.arrive(26000, 1033)
  c.arrive(58000, 1060)
  c.draw(1210)
  sample()
  assert.equal(c.points[1].over100Ms, 1)
  assert.equal(c.points[1].hostGaps, 1)
  assert.equal(c.points[1].receiveGaps, 2)
  assert.equal(c.points[1].drawGaps, 1)
  assert.equal(c.points[1].p95Ms, 210)
  for (let i = 0; i < 29; i++) sample()
  assert.equal(c.points.length, 30)
  assert.equal(c.points[0].p95Ms, 210)
  assert.equal(c.points.at(-1).p95Ms, null)
  c.reset()
  c.draw(34000)
  c.sample({mbps:0}, null, 1)
  assert.equal(c.points.length, 1)
  assert.equal(c.points[0].source, null)
  assert.equal(c.points[0].captureQueueMs, null)
  assert.equal(c.points[0].over100Ms, 0)
})

test('a timed motion test excludes prior idle time and stays frozen after the screen stops', () => {
  let underruns = 2, dropped = 63, recovered = 7, played = 4800, renderFrame = 9600
  const player = {canvas:{width:480,height:960}, frames:1800, received:1900, decoded:1899, updates:900, bytes:500,
    audio:{snapshot:()=>({underruns,dropped,recovered,queuedMs:42,played,renderFrame})}}
  const limits = {changes:4, lastAdjustment:'preset', size:1024, bitrate:3000000, fps:120, captureQueueMs:5}
  const run = new MotionRun(4500, player, limits)
  // The cached count preceded the touch. The first in-window update
  // covers 250 ms, of which only 100 ms came after this run started.
  run.audioReport(4600, {played:16800,renderFrame:21600})
  let result
  for (let i = 1; i <= 30; i++) {
    for (let j = 1; j <= 120; j++) run.draw(4500 + (i-1)*1000 + j*1000/120)
    player.frames += 120
    player.received += 120
    player.decoded += 120
    player.updates += 60
    played += 48000
    renderFrame += 48000
    player.bytes += 250000
    if (i === 16) {
      underruns += 2
      dropped++
      recovered += 3
      played -= 2995
      run.audioReport(19600,{gapMs:33.34,dryMs:9.34})
      run.audioReport(20020,{gapMs:29.06,dryMs:3.5})
      limits.changes++
      limits.lastAdjustment = 'capture'
      player.canvas = {width:768,height:384}
      limits.size = 800
      limits.captureQueueMs = 10
    }
    result = run.sample(4500 + i*1000, player, {id:4400+i*1000, clockUs:850000+i*1e6, frames:100+i*120}, limits, 12)
    if (i < 30) assert.equal(result, null)
  }
  player.frames++
  limits.size = 640
  limits.lastAdjustment = 'delivery'
  assert.equal(result.durationMs, 30000)
  assert.equal(result.frames, 3600)
  assert.equal(result.sourceWindowMs,29000)
  assert.equal(result.cadence[0].source,null)
  assert.equal(result.cadence[1].source,120)
  assert.deepEqual([result.source,result.received,result.decoded,result.drawn,result.updated], [120,120,120,120,60])
  assert.equal(result.cadence.length,30)
  assert.equal(result.mbps,2)
  assert.equal(result.changes,1)
  assert.equal(result.lastAdjustment,'capture')
  assert.deepEqual(result.cadence.flatMap((p,i) => p.adjustments ? [[i, p.adjustments, p.lastAdjustment]] : []),
    [[15, 1, 'capture']])
  assert.equal(result.longEdge,800)
  assert.equal(result.drawnEdge,768)
  assert.equal(result.cadence[14].drawnEdge,960)
  assert.equal(result.cadence[15].drawnEdge,768)
  assert.equal(result.cadence[0].captureQueueMs,null)
  assert.equal(result.captureQueueMs,10)
  assert.equal(result.audioWindowMs,29750)
  assert.equal(result.audioPlayedMs,29688)
  assert.equal(result.audioUnderruns,2)
  assert.equal(result.longestAudioGapMs,33)
  assert.equal(result.audioDropped,1)
  assert.equal(result.audioRecovered,3)
  assert.equal(result.cadence[0].audioDropped,0)
  assert.equal(result.cadence[15].audioDropped,1)
  assert.equal(result.cadence[15].audioRecovered,3)
  assert.equal(result.cadence[16].audioDropped,0)
  assert.equal(result.cadence[15].audioQueuedMs,42)
  assert.equal(result.cadence[15].audioUnderruns,2)
  assert.deepEqual(result.cadence[15].longestAudioGap,{observedMs:15100,durationMs:33.3,dryMs:9.3})
  assert.equal(result.cadence[16].audioUnderruns,0)
  assert.equal(result.cadence[16].longestAudioGap,undefined)
  assert.equal(result.longestMs,8)
  assert.equal(result.over100Ms,0)
})

test('an idle measurement preserves a real stall without inventing source or audio data', () => {
  const p = {frames:0, received:0, decoded:0, updates:0, bytes:0}
  const run = new MotionRun(0,p,null)
  run.draw(1200)
  run.draw(4600)
  p.frames = 2
  const result = run.sample(30020,p,null,null,null)
  assert.equal(result.source,null)
  assert.equal(result.audioUnderruns,null)
  assert.equal(result.longestAudioGapMs,null)
  assert.equal(result.p95Ms,3400)
  assert.equal(result.longestMs,3400)
  assert.equal(result.over100Ms,1)
  assert.equal(result.durationMs,30020)
  assert.equal(result.finalDrawAgeMs,25420)
})

test('the longest interval follows the same two pictures through a decode burst and a sample boundary', () => {
  const p = {frames:0, received:0, decoded:0, updates:0, bytes:0}
  const run = new MotionRun(500, p)
  // The gateway and browser have unrelated clocks. A third frame is
  // already at the decoder when it outputs the second one.
  run.arrive(40000000, 1484)
  run.draw(1490, 40000000)
  run.sample(1500, p)
  run.arrive(40008000, 1591)
  run.arrive(40016000, 1593)
  run.draw(1597, 40008000)
  run.draw(1600, 40016000)
  run.sample(2500, p)
  // The decoder may skip ahead. Compare frames actually drawn.
  run.arrive(40816000, 2507)
  run.arrive(40916000, 2510)
  run.draw(2512, 40916000)
  const result = run.sample(30500,p)
  assert.equal(result.cadence[0].longestFrameGap,undefined)
  assert.deepEqual(result.cadence[1].longestFrameGap,
    {observedMs:1097, hostMs:8, receiveMs:107, drawMs:107})
  assert.deepEqual(result.cadence[2].longestFrameGap,
    {observedMs:2012, hostMs:900, receiveMs:917, drawMs:912})
  assert.equal(result.longestMs,912)
  assert.equal(result.over100Ms,2)
})

test('a frame already at the decoder on touch has no invented arrival time', () => {
  const p = {frames:0, received:0, decoded:0, updates:0, bytes:0}
  const run = new MotionRun(0,p)
  run.draw(12, 5400)
  run.arrive(28400, 189)
  run.draw(193, 28400)
  const gap = run.sample(30000,p).cadence[0].longestFrameGap
  assert.deepEqual(gap, {observedMs:193, hostMs:23, receiveMs:null, drawMs:181})
})

test('a muted output cannot claim uninterrupted sound', () => {
  const player = {frames:0,received:0,decoded:0,updates:0,bytes:0,audio:{snapshot:()=>({underruns:3,dropped:0,recovered:0,played:4800})}}
  const run = new MotionRun(0, player)
  run.audioReport(240,player.audio.snapshot())
  const result = run.sample(30000, player)
  assert.equal(result.audioWindowMs,null)
  assert.equal(result.audioPlayedMs,null)
  assert.equal(result.audioUnderruns,null)
  assert.equal(result.longestAudioGapMs,null)
  assert.equal(result.finalDrawAgeMs,null)
})

function watch(t) {
  t.mock.timers.enable({apis:['setTimeout']})
  const events = []
  const guard = new PictureGuard({
    sync() { events.push('sync') },
    refresh() { events.push('refresh') },
    locked(on) { events.push(on ? 'lock' : 'unlock') },
    expired() { events.push('expired') },
  })
  return {guard, events, advance: ms => t.mock.timers.tick(ms)}
}

test('an idle Android screen and a late in-flight frame do not block touches', t => {
  const {guard, events, advance} = watch(t)
  guard.draw(200)
  guard.probe(200, 8)
  advance(60000)
  guard.probe(300, 260)
  advance(500)
  guard.probe(500, 260)
  guard.draw(350)
  advance(5000)
  assert.deepEqual(events, [])
})

test('foreground input waits for the new probe, including on a still screen', t => {
  const {guard, events, advance} = watch(t)
  guard.draw(200)
  guard.resume()
  guard.draw(250)
  assert(guard.blocked)
  advance(50)
  guard.probe(250, 25)
  assert(!guard.blocked)
  advance(2000)
  assert.deepEqual(events, ['unlock'])

  guard.resume()
  advance(230)
  guard.probe(300, 200)
  guard.draw(299)
  assert(guard.blocked)
  guard.draw(300)
  advance(3000)
  assert.deepEqual(events, ['unlock','lock','unlock'])
  assert.equal(guard.repairs,0)
})

test('returning to a lost connection has a short deadline and hiding cancels it', t => {
  const {guard, events, advance} = watch(t)
  guard.resume()
  advance(100)
  guard.reset()
  advance(3000)
  guard.resume()
  advance(1800)
  assert.deepEqual(events, ['unlock','lock','expired'])
})

test('a late key frame repairs the display without locking or resetting the encoder', t => {
  const {guard, events, advance} = watch(t)
  guard.draw(10)
  guard.probe(11, 8)
  advance(160)
  guard.probe(13, 8)
  guard.draw(14)
  advance(4000)
  assert.deepEqual(events, ['sync'])
  assert.equal(guard.repairs, 0)
})

test('a missing tail frame locks once, refreshes and unlocks only on a new frame', t => {
  const {guard, events, advance} = watch(t)
  guard.draw(200)
  guard.probe(250, 10)
  advance(450)
  guard.probe(300, 10)
  guard.draw(240)
  advance(1000)
  assert.deepEqual(events, ['sync', 'lock', 'refresh'])
  assert(guard.blocked)
  guard.draw(310)
  advance(5000)
  assert.deepEqual(events, ['sync', 'lock', 'refresh', 'unlock'])
  assert.equal(guard.repairs, 1)
})

test('a reset lost during resize gets one confirmed retry without extending the deadline', t => {
  const {guard, events, advance} = watch(t)
  let now = 450
  t.mock.method(performance, 'now', () => now)
  guard.draw(100)
  guard.probe(200, 20)
  advance(450)
  now += 999
  advance(999)
  guard.probe(300, 20)
  assert.deepEqual(events, ['sync', 'lock', 'refresh'])
  now += 501
  advance(501)
  guard.probe(400, 20)
  now += 1000
  advance(1000)
  guard.probe(500, 20)
  assert.deepEqual(events, ['sync', 'lock', 'refresh', 'refresh'])
  advance(500)
  assert.equal(events.at(-1), 'expired')
  assert.equal(guard.repairs, 1)
})

test('the refresh deadline is bounded and reset clears timers', t => {
  const {guard, events, advance} = watch(t)
  guard.probe(210, 3000)
  advance(1800)
  advance(3000)
  assert.deepEqual(events, ['lock', 'refresh', 'expired'])
  guard.reset()
  guard.probe(310, 10)
  guard.reset()
  advance(10000)
  assert.equal(events.length, 4)
})

test('frame estimates use a nearby low-RTT exchange and bounded rolling samples', () => {
  const history = new LinkHistory()
  history.draw(1, 500)
  assert.equal(history.snapshot().samples, 0)
  history.probe(780, 800, 290000, 15)
  history.probe(1200, 1300, 720000, 90)
  history.draw(800000, 1340)
  assert.deepEqual(history.snapshot(), {
    values:[20,100],p50:20,p95:100,device50:15,draw50:40,draw95:40,samples:1,
  })
  for (let i=1;i<=800;i++) history.draw(900000+i*1000, 1411+i)
  assert.equal(history.snapshot().draw95, 11)
  assert.equal(history.snapshot().samples, 720)
  for (let i=0;i<33;i++) history.probe(0, 28, 50)
  assert.equal(history.snapshot().values.length, 30)
  assert.equal(history.snapshot().p95, 28)
  history.reset()
  assert.equal(history.snapshot().draw50, null)
})

test('touch samples include event dispatch and account for every millisecond exactly once', () => {
  assert.deepEqual(touchSample(10, 16.4, 58.8, 77.2), {dispatchMs:6, drawMs:43, commitMs:18, totalMs:67})
  assert.deepEqual(touchSample(0, 17, 57, 72), {dispatchMs:null, drawMs:40, commitMs:15, totalMs:55})
  assert.deepEqual(touchSample(20.2, 20, 19, 64), {dispatchMs:0, drawMs:0, commitMs:44, totalMs:44})
})

test('the response test requires the full five-point Android pattern', () => {
  const teal = [0,137,121], yellow = [239,166,42], blue = [36,107,227], pink = [232,55,104]
  assert.equal(signature([teal, yellow, blue, yellow, teal]), 'blue')
  assert.equal(signature([teal, yellow, pink, yellow, teal]), 'pink')
  assert.equal(signature([teal, yellow, pink, blue, teal]), null)
  assert.equal(signature([teal, yellow, yellow, yellow, teal]), null)
  assert.equal(resultOf([]), null)
  assert.deepEqual(resultOf([51,24,60,37]),{median:44,max:60})
})
