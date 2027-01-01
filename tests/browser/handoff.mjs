// Drop both directions of one active UDP path. The relay and new sockets
// stay reachable. Also simulate a restarting HTTPS upstream on reconnect.
import assert from 'node:assert/strict'
import { createSocket } from 'node:dgram'
import { join } from 'node:path'
import { writeFileSync } from 'node:fs'
import { run, colors } from './fixture.mjs'

const device = process.env.LINK === 'device'

const path = {
  peers: new Map(),
  attach(front) {
    this.front = front
    const port = front.address().port
    front.on('message', (data, from) => {
      if (from.address !== '127.0.0.1') return
      let peer = this.peers.get(from.port)
      if (!peer) {
        peer = {socket: createSocket('udp6'), online:true}
        this.peers.set(from.port, peer)
        peer.socket.bind(0, '::1')
        peer.socket.on('message', (reply,remote) => {
          if (peer.online && remote.address === '::1' && remote.port === port) {
            front.send(reply,from.port,'127.0.0.1')
          }
        })
      }
      if (peer.online) peer.socket.send(data,port,'::1')
    })
  },
  close() {
    this.front?.close()
    for (const {socket} of this.peers.values()) socket.close()
  },
}

function prepare(options) {
  // A locked or idle screen produces no traffic to trip a video write deadline.
  if (device) writeFileSync(join(options.dir,'still'),'')
  colors(options)
}

await run(prepare, async ({page,origin,token,read,errors,dir}) => {
  await page.addInitScript(() => {
    window.outputs = []
    window.modulesLoaded = 0
    const load = Worklet.prototype.addModule
    Worklet.prototype.addModule = function(...args) {
      window.modulesLoaded++
      return load.apply(this,args)
    }
    window.AudioContext = new Proxy(AudioContext, {
      construct(Target, args) {
        const output = new Target(...args)
        window.outputs.push(output)
        return output
      },
    })
  })
  await page.goto(origin+'/?lang=en')
  await page.selectOption('#codec','h264')
  await page.check('#audio')
  await page.fill('#token',token)
  if (device) {
    // Lose the waiting host's mapping before the very first request.
    // Only a new device socket can restore it. Keep the original login.
    await page.locator('#submit:enabled').waitFor()
    assert.equal(path.peers.size, 1)
    path.peers.values().next().value.online = false
  }
  await page.press('#token','Enter')
  await page.locator('#display').waitFor({timeout:17000})
  await page.waitForFunction(() => window.analysis.matches >= 8)
  const established = device ? 3 : 2
  assert.equal(path.peers.size, established)
  const old = [...path.peers.values()].at(-1)
  if (!device) {
    // The same access key in another tab must not evict this session.
    await page.waitForFunction(() => !document.querySelector('#forgetLive').hidden)
    const rival = await page.context().newPage()
    // Auto-connect can start before the worker is ready. Hold the codec
    // probe until we cancel and explicitly retry the saved key.
    await rival.addInitScript(() => {
      const gate = new Promise(resolve => { window.proceed = resolve })
      const probe = VideoDecoder.isConfigSupported.bind(VideoDecoder)
      VideoDecoder.isConfigSupported = async config => {
        await gate
        return probe(config)
      }
    })
    await rival.goto(origin+'/?lang=en')
    await rival.locator('#cancel').waitFor()
    assert(await rival.isVisible('#rememberedKey'))
    assert.equal(await rival.inputValue('#token'), '')
    await rival.click('#cancel')
    await rival.press('#submit', 'Enter')
    assert(await rival.isVisible('#cancel'))
    assert.equal(path.peers.size, 2)
    await rival.evaluate(() => window.proceed())
    await rival.locator('#error').waitFor()
    assert.match(await rival.locator('#error').textContent(), /Another window/)
    await rival.close()
    await page.bringToFront()
    const matches = await page.evaluate(() => window.analysis.matches)
    await page.waitForFunction(n => window.analysis.matches >= n+5, matches)
  }
  const r = await page.locator('#display').boundingBox()
  if (!device) {
    // A short disruption can recover on the original connection. A tap
    // queued during the outage must not be replayed on a later picture.
    old.online = false
    await page.touchscreen.tap(r.x+r.width/2, r.y+r.height/2)
    await page.waitForTimeout(750)
    old.online = true
    const matches = await page.evaluate(() => window.analysis.matches)
    await page.waitForFunction(n => window.analysis.matches >= n+8, matches)
    await page.waitForTimeout(320)
    assert(!read('events').includes('touch '), 'delayed tap reached Android after the path recovered')
    assert.equal(path.peers.size,3,'a short loss should keep the session')
  }
  // Ignore two confirmations, then continue holding even when the
  // device has stopped producing frames. Only fresh packets may renew it.
  const worker = page.workers().find(w => w.url().endsWith('/transport.js'))
  await worker.evaluate(() => {
    const proto = WritableStreamDefaultWriter.prototype
    const write = proto.write
    self.heldSamples = {total:0, still:0}
    self.reading = []
    const decode = new TextDecoder()
    proto.write = function(chunk) {
      if (chunk[0] === 123 && chunk.at(-1) === 10) {
        const line = decode.decode(chunk)
        if (line.startsWith('{"type":"ping"')) self.reading.push(JSON.parse(line).stillUs || 0)
      }
      if (chunk.byteLength === 56) {
        const view = new DataView(chunk.buffer, chunk.byteOffset, chunk.byteLength)
        if (view.getUint32(40)) {
          if (!view.getBigUint64(0)) self.heldSamples.still++
          if (++self.heldSamples.total <= 2) return Promise.resolve()
        }
      }
      return write.call(this, chunk)
    }
  })
  if (device) {
    // A confirmed still frame can regain detail. Using local controls
    // should suspend the permission even if Android shows the same frame.
    const until = performance.now()+6500
    while (!await worker.evaluate(() => self.reading.some(Boolean))) {
      assert(performance.now() < until, 'idle canvas never confirmed a drawn frame')
      await page.waitForTimeout(100)
    }
    if (!(await page.locator('#tools').isVisible())) await page.tap('#grip')
    await page.tap('#fps')
    await page.locator('#infoDialog').waitFor()
    await worker.evaluate(() => { self.reading.length = 0 })
    await page.waitForTimeout(1350)
    const pings = await worker.evaluate(() => self.reading)
    assert(pings.length && pings.every(stamp => stamp === 0), 'local interaction allowed a resize')
    await page.tap('#infoDialog .close')
    // A stalled reader can hold a reply behind the next two probes.
    // Keep the confirmed still image, but give no input to either session
    // until a post-stall probe has confirmed its timestamp.
    await worker.evaluate(() => {
      const proto = ReadableStreamDefaultReader.prototype
      const read = proto.read
      const decoder = new TextDecoder()
      proto.read = async function(...args) {
        const result = await read.apply(this,args)
        if (!self.stalled && result.value instanceof Uint8Array &&
            result.value[0] === 123 && decoder.decode(result.value).startsWith('{"type":"pong"')) {
          self.stalled = performance.now()
          proto.read = read
          await new Promise(resolve => setTimeout(resolve, 1680))
        }
        return result
      }
    })
    const paused = page.locator('body.recovering #viewport[inert]')
    await paused.waitFor({state:'attached',timeout:5500})
    await page.touchscreen.tap(r.x+r.width/2, r.y+r.height/2)
    await paused.waitFor({state:'detached',timeout:4200})
    assert.equal(path.peers.size, established, 'a late reply restarted the capture')
    assert(!read('events').includes('touch '), 'tap while verifying a stale picture reached Android')
  }
  await page.mouse.move(r.x+r.width/2,r.y+r.height/2)
  await page.mouse.down()
  await page.waitForTimeout(device ? 2150 : 1300)
  const count = await worker.evaluate(() => self.heldSamples)
  assert(count.total > 8 && (!device || count.still >= 5))
  assert.match(read('events'), /touch 0 1/)
  assert.doesNotMatch(read('events'), /touch [13] 0/, 'a valid long press expired')
  let badGateway = false
  if (!device) {
    await page.route('**/config', route => {
      badGateway = true
      return route.fulfill({status:502, body:'Bad Gateway'})
    }, {times:1})
    await page.evaluate(() => {
      Object.defineProperty(navigator,'onLine',{value:false,configurable:true})
      window.dispatchEvent(new Event('offline'))
    })
  }
  const cut = performance.now()
  const elapsed = () => Math.round(performance.now()-cut)
  old.online = false
  // Lose both copies of a held movement, followed by its reliable
  // release. The replacement session must start with no contact.
  await page.mouse.move(r.x+r.width*.75,r.y+r.height/2)
  await page.waitForTimeout(75)
  await page.mouse.up()
  let released, locked, resumed
  while (elapsed() < 15000) {
    if (!released && read('events').includes('touch 3 0')) released = elapsed()
    if (!locked && await page.locator('body.recovering #viewport[inert]').count()) locked = elapsed()
    if (!device && !resumed && await page.isVisible('#retryNow')) {
      assert.equal(await page.textContent('#recoverLabel'), 'Waiting for network')
      assert(await page.locator('#viewport[inert]').count())
      assert.equal(path.peers.size,3,'spent a reconnect while the browser reported offline')
      resumed = elapsed()
      await page.evaluate(() => {
        delete navigator.onLine
        window.dispatchEvent(new Event('online'))
      })
    }
    if (await page.locator('#error:visible').count()) break
    if (locked && await page.locator('body.live.immersive:not(.recovering)').count()) break
    await page.waitForTimeout(40)
  }
  const recovered = elapsed()
  const reason = await page.locator('#error').textContent()
  const outputs = await page.evaluate(() => window.outputs.map(c => c.state))
  console.log(JSON.stringify({released,locked,resumed,recovered,reason,outputs,paths:path.peers.size}))
  assert.equal(reason,'')
  if (!device) assert(badGateway && resumed && recovered - resumed < 3200)
  assert(released < 1200 && locked < 2600 && recovered < 7000)
  assert(!read('events').includes('touch 1 0'), 'an interrupted press committed a tap')
  assert.deepEqual(outputs,['running'])
  assert.equal(await page.evaluate(() => window.modulesLoaded),1,'loaded the worklet twice on the same output')
  assert(!read('events').includes('touch 2 '), 'a lost move leaked through the handoff')
  assert.equal(read('events').split('start ').length-1,2)
  const matches = await page.evaluate(() => window.analysis.matches)
  await page.waitForFunction(n => window.analysis.matches >= n+5, matches)
  if (device) {
    // An independent audio EOF must still release the sound output while
    // video and controls remain usable.
    writeFileSync(join(dir,'drop-audio'),'')
    await page.waitForFunction(() => window.outputs[0].state === 'closed', null, {timeout:4000})
    assert.equal(await page.locator('#mute').evaluate(el => el.hidden),true)
  }
  await page.touchscreen.tap(r.x+r.width/2,r.y+r.height/2)
  assert(await page.locator('body.live.immersive:not(.recovering)').count())
  const end = elapsed()+1600
  while (read('events').split('touch 1 0').length < 2 && elapsed()<end) await page.waitForTimeout(30)
  assert.equal(read('events').split('touch 1 0').length,2)
  if (!device) {
    // Cancel while the next profile waits for /config. There is no new
    // worker port yet, but the old canvas must still be erased.
    if (!(await page.locator('#tools').isVisible())) await page.tap('#grip')
    await page.tap('#moreButton')
    await page.tap('#tuneButton')
    await page.tap('#tune [name=fps][value="120"]')
    let resume
    const gate = new Promise(resolve => { resume = resolve })
    await page.route('**/config', async route => {
      await gate
      await route.abort()
    })
    try {
      const pending = page.waitForRequest('**/config')
      await page.tap('#applyTune')
      await pending
      await page.tap('#stopRetry')
      await page.locator('#connect').waitFor()
      await page.waitForFunction(() => document.querySelector('#display').width === 1, null, {timeout:2000})
    } finally { resume() }
  } else await page.evaluate(() => window.dispatchEvent(new Event('pagehide')))
  await page.waitForFunction(() => window.outputs.every(c => c.state === 'closed'))
  assert.deepEqual(errors,[])
}, {network:path})
