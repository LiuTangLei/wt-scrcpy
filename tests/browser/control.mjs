// Measure pointer event to synthetic ADB receipt on two real WebTransport
// connections. Drop browser-uplink traffic before or during the event.
import assert from 'node:assert/strict'
import { createSocket } from 'node:dgram'
import { writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { run } from './fixture.mjs'

const now = () => performance.timeOrigin + performance.now()
const path = {
  peers: new Map(),
  attach(front) {
    this.front = front
    const port = front.address().port
    front.on('message', (data, from) => {
      if (from.address !== '127.0.0.1' || this.finished) return
      let peer = this.peers.get(from.port)
      if (!peer) {
        // The device connects before launching the browser.
        assert(this.peers.size < 2, 'unexpected reconnection')
        const back = createSocket('udp6')
        const device = !this.peers.size
        const delay = device ? 12 : 20
        peer = {device, back, delay}
        this.peers.set(from.port, peer)
        back.bind(0, '::1')
        back.on('message', (reply, src) => {
          if (src.address === '::1' && src.port === port) {
            setTimeout(() => this.front?.send(reply, from.port, '127.0.0.1'), delay)
          }
        })
      }
      const w = this.window, time = now()
      if (!peer.device && w && time >= w.start && time < w.end) {
        w.packets++
        if (w.condition !== 'normal') return
      }
      setTimeout(() => { if (this.front) peer.back.send(data, port, '::1') }, peer.delay)
    })
  },
  close() {
    this.front?.close()
    this.front = null
    for (const {back} of this.peers.values()) back.close()
  },
}

function prepare({generate, encoder, format, dir, codec}) {
  assert.equal(codec, 'h264')
  writeFileSync(join(dir,'control-clock'), '')
  for (const color of ['blue', 'green']) generate('-i', 'color=c='+color+':size=160x320',
    '-frames:v', '1', '-pix_fmt', 'yuv420p', '-c:v', encoder, '-tune', 'zerolatency', '-f', format, '160-'+color)
}

await run(prepare, async ({page, origin, token, errors, read}) => {
  await page.goto(origin+'/?lang=en')
  const worker = page.workers().find(w => w.url().endsWith('/transport.js')) || await page.waitForEvent('worker')
  // Record when the worker submits each edge. Keep only timestamps.
  await worker.evaluate(() => {
    self.probes = []
    self.actions = []
    const decoder = new TextDecoder()
    const proto = WritableStreamDefaultWriter.prototype
    const write = proto.write
    proto.write = function(chunk) {
      if (chunk[0] === 123) {
        const stamp = performance.timeOrigin + performance.now()
        const prefix = decoder.decode(chunk.subarray(0,16))
        if (prefix.startsWith('{"type":"ping",')) self.probes.push(stamp)
        if (prefix.startsWith('{"type":"down",') || prefix.startsWith('{"type":"up",')) self.actions.push(stamp)
      }
      return write.call(this, chunk)
    }
  })
  await page.selectOption('#codec','h264')
  await page.check('#audio')
  await page.check('#connect [name=fps][value="120"]', {force:true})
  await page.fill('#token',token)
  await page.press('#token','Enter')
  await page.locator('#display').waitFor()
  await page.waitForFunction(() => window.analysis.matches >= 8)
  await page.evaluate(() => {
    window.edges = []
    for (const type of ['pointerdown', 'pointerup', 'pointercancel']) {
      document.getElementById('display').addEventListener(type, () => {
        window.edges.push({type, at:performance.timeOrigin + performance.now()})
      }, {capture:true})
    }
  })
  const box = await page.locator('#display').boundingBox()
  const x = t => box.x + box.width*t
  const y = box.y + box.height/2
  const waitUntil = t => page.waitForTimeout(Math.max(0, t - now()))
  const windows = []
  const conditions = ['normal','before','during']
  for (let i=0; i<36; i++) {
    const kind = ['tap','hold','drag'][i%3]
    const last = await worker.evaluate(() => self.probes.at(-1))
    assert(Number.isFinite(last))
    const target = last + (now()-last < 600 ? 1000 : 2000)
    const condition = conditions[(i+Math.floor(i/3))%3]
    const w = path.window = {kind, condition, start:target-30, end:target+30, packets:0}
    windows.push(w)
    if (kind !== 'tap') {
      await page.mouse.move(x(.375),y)
      await waitUntil(target-270)
      await page.mouse.down()
      if (kind === 'drag') {
        for (let j=1; j<=8; j++) {
          await waitUntil(target-180+j*23)
          await page.mouse.move(x(.375+j*.375/8),y)
        }
      }
    }
    await waitUntil(w.end + (condition === 'during' ? -12 : 12))
    if (kind === 'tap') await page.touchscreen.tap(x(.5),y)
    else await page.mouse.up()
    await page.waitForTimeout(200)
  }
  path.finished = true
  const edges = await page.evaluate(() => window.edges)
  const [probes, actions] = await worker.evaluate(() => [self.probes, self.actions])
  assert.equal(actions.length, edges.length, 'pointer and input writer events differ')
  const events = read('events').split('\n').filter(s => s.startsWith('touch ')).map(s => s.split(' ').slice(1).map(Number))
  const samples = windows.map(({kind,condition,start,end,packets},i) => {
    const down = edges[2*i], up = edges[2*i+1]
    assert.equal(down.type, 'pointerdown')
    assert.equal(up.type, 'pointerup')
    const held = []
    while (events[0]?.[0] !== 1 && events.length) held.push(events.shift())
    const lift = events.shift()
    assert.equal(held[0]?.[0], 0)
    assert.equal(lift?.[1], 0)
    assert(held.slice(1).every(([action,,x],j) => action === 2 && x > held[j][2]))
    if (kind === 'drag') {
      assert(held.length > 1)
      assert(Math.abs(lift[2]-120) <= 1)
      assert.equal(held.at(-1)[2],lift[2])
    }
    const edge = kind === 'tap' ? down : up
    assert(packets > 0)
    const onTime = condition === 'during' ? edge.at >= start && edge.at < end : edge.at >= end
    const probe = probes.find(t => t >= start && t < end)
    const written = actions[2*i+(kind === 'tap' ? 0 : 1)]
    const arrival = (kind === 'tap' ? held[0] : lift).at(-1)
    const ms = v => Math.round(v*10)/10
    return {kind,condition,packets,onTime,probeInWindow:probe != null,afterWindowMs:Math.round(edge.at-end),
      moves:held.length-1, inputMs:ms(arrival-edge.at),
      toWriterMs:ms(written-edge.at), afterWriteMs:ms(arrival-written)}
  })
  const stats = conditions.map(condition => {
    const values = samples.filter(s => s.condition === condition && s.onTime && s.probeInWindow).map(s => s.inputMs).sort((a,b) => a-b)
    const n = values.length
    return {condition, count:n, medianMs:n ? Math.round((values[(n-1)>>1]+values[n>>1])*50)/100 : null, maxMs:values.at(-1)}
  })
  console.log(JSON.stringify({startUTC:new Date(windows[0].start).toISOString(),
    version:page.context().browser().version(), addedRTTMs:64, windowMs:60, stats, samples}))
  assert.deepEqual(errors,[])
  assert.equal(events.length,0)
  assert.equal(edges.length,windows.length*2)
  assert.equal(read('events').split('start ').length-1,1)
  assert(stats.every(s => s.count >= 8), 'too few windows aligned with both the heartbeat and the pointer event')
}, path)
