import assert from 'node:assert/strict'
import { existsSync, rmSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { run, pageTimeout } from './fixture.mjs'
import { indexFrames } from './sequence.mjs'

function generateColors({generate, encoder, format, dir, codec}) {
  // The four registration marks and the blue/pink center of the Android
  // response pad must survive a real encode, worker draw and DOM commit.
  // Match Android's max-bframes=0. A decoder waiting for reordering would
  // leave the last color buffered indefinitely on an idle screen.
  const marks = [16,48,112,144].map(x => {
    const color = x === 16 || x === 144 ? '0x008979' : '0xefa62a'
    return 'drawbox=x=' + (x-6) + ':y=154:w=12:h=12:color=' + color + ':t=fill'
  }).join(',')
  for (const [name,color] of [['sky','0x246be3'],['pink','0xe83768']]) {
    generate('-i', 'color=c=' + color + ':size=160x320,' + marks,
      '-frames:v','1','-c:v',encoder,'-bf','0','-pix_fmt','yuv420p','-threads','2','-f',format,'160-'+name)
  }
  // Use an inter-coded second per state, like a live capture. Feeding
  // 24 identical keyframes/s continuously opens fresh QUIC groups and
  // never tests decoding the deltas between independent pictures.
  const clips = {}
  const options = codec === 'av1' ? ['-preset','11','-svtav1-params','pred-struct=1:lp=2']
    : ['-preset','ultrafast','-tune','zerolatency', ...(codec === 'h265' ? ['-x265-params','pools=2'] : [])]
  for (const [w,h] of [[160,320], [320,160]]) {
    for (const color of ['blue', 'green']) {
      const name = w + '-' + color
      generate('-i', 'color=c=' + (color === 'green' ? 'lime' : 'blue') + ':size=' + w + 'x' + h + ':rate=24',
        '-frames:v','24','-c:v',encoder,'-bf','0','-g','24','-pix_fmt','yuv420p','-threads','2',
        ...options, '-f',format,name)
      clips[name] = indexFrames(dir, format, name, 24)
    }
  }
  writeFileSync(join(dir,'colors.json'), JSON.stringify(clips))
}

await run(generateColors, async fixture => {
  try {
    await exercise(fixture)
  } catch (error) {
    // A picture lock can end long before an assertion times out. Keep the
    // last media samples even when the transport failed outside the tap test.
    const {page, errors} = fixture
    if (existsSync(join(fixture.dir,'events'))) {
      const contacts = fixture.read('events').split('\n').filter(line => /^touch [0-3] /.test(line))
      console.error('Last simulated device contacts', contacts.slice(-8))
    }
    const worker = page.workers().find(w => w.url().endsWith('/transport.js'))
    console.error('UI', errors, await page.evaluate(() => ({
      time: Math.round(performance.now()), origin: performance.timeOrigin, visibility: document.visibilityState,
      state: document.body.className, dialog: document.querySelector('dialog[open]')?.id,
      online: navigator.onLine, recovery: document.getElementById('recoverLabel')?.textContent,
      tab: document.querySelector('.info-switch [aria-pressed=true]')?.id,
      source: document.getElementById('sourceFps')?.textContent,
      drawn: document.getElementById('drawFps')?.textContent,
    })).catch(() => 'closed'))
    if (worker) {
      console.error('Time, event, values, draw age and largest gap in ms. Stats show received, decoded, drawn, repairs, RTT, bitrate and adjustment.')
      console.error(JSON.stringify(await worker.evaluate(() => ({origin:performance.timeOrigin, samples:self.streamLog})).catch(() => 'closed')))
    }
    throw error
  }
})

async function exercise({page, origin, language, engine, codec, relay, dir, read, token, errors, restartRelay}) {
  const checkRestore = codec === 'h264' && engine === 'chromium'
  const checkLock = checkRestore || (engine === 'webkit' && !relay)
  const delayTimers = checkRestore && !relay
  if (checkRestore) {
    const missing = await page.context().newPage()
    try {
      await missing.addInitScript(() => {
        const api = globalThis.WebTransportDatagramDuplexStream
        if (api) delete api.prototype.createWritable
      })
      await missing.goto(origin + '/?lang=' + language)
      await missing.locator('#error').waitFor()
      assert.match(await missing.textContent('#error'), /Chrome 159/)
      assert(await missing.locator('#submit').isDisabled())
    } finally {
      await missing.close()
    }
  }
  if (checkRestore) await page.addInitScript(() => {
    const gate = new Promise(resolve => { window.proceed = resolve })
    const probe = VideoDecoder.isConfigSupported.bind(VideoDecoder)
    VideoDecoder.isConfigSupported = async config => {
      await gate
      return config.codec.startsWith('hvc1') ? {supported:false} : probe(config)
    }
  })
  await page.goto(origin + '/?lang=' + language)
  const capabilities = await page.evaluate(() => ({
    visible: document.visibilityState === 'visible', secure: isSecureContext, transport: Boolean(window.WebTransport),
    datagrams: typeof globalThis.WebTransportDatagramDuplexStream?.prototype.createWritable === 'function',
    decoder: Boolean(window.VideoDecoder), offscreen: Boolean(HTMLCanvasElement.prototype.transferControlToOffscreen),
  }))
  assert.deepEqual(capabilities, {visible:true, secure:true, transport:true, datagrams:true, decoder:true, offscreen:true})
  const media = page.workers().find(worker => worker.url().endsWith('/transport.js'))
    || await page.waitForEvent('worker', worker => worker.url().endsWith('/transport.js'))
  // Keep frames and page messages flowing while the worker's feedback
  // and heartbeat timers are delayed. Leave other cases untouched.
  if (delayTimers) await media.evaluate(() => {
    const interval = self.setInterval
    self.setInterval = (fn, ms, ...args) => {
      if (ms !== 50) return interval(fn, ms, ...args)
      self.setInterval = interval
      return interval(() => {
        if (performance.now() < self.delayUntil) self.missedTicks++
        else fn(...args)
      }, ms)
    }
    self.missedTicks = 0
    const later = self.setTimeout
    self.setTimeout = (fn, ms, ...args) => {
      if (ms !== 1000) return later(fn, ms, ...args)
      self.setTimeout = later
      self.delayedSample = true
      return later(() => {
        self.delayedSample = false
        fn(...args)
      }, 3800)
    }
  })
  if (checkLock) await media.evaluate(() => {
    // Drop decoded output while transport and heartbeats remain healthy.
    self.outputs = 0
    self.VideoDecoder = new Proxy(VideoDecoder, {
      construct(Decoder, [callbacks]) {
        return new Decoder({...callbacks, output(frame) {
          self.outputs++
          if (self.holdVideo) frame.close()
          else callbacks.output(frame)
        }})
      },
    })
  })
  // Collect a bounded timeline in the worker. A surface lock and a
  // transport failure look identical once the recovery overlay disappears.
  await media.evaluate(() => {
    const post = MessagePort.prototype.postMessage
    const log = self.streamLog = []
    let drawnAt, longestGap = 0, probe, lastStats = performance.now()
    self.unsteadyMs = 0
    const parse = JSON.parse
    JSON.parse = function(...args) {
      const message = parse.apply(this, args)
      if (message?.type === 'pong') {
        const gap = message.id - probe?.id
        if (gap >= 400 && gap < 800 && message.frames > probe.frames) self.motionProbe = true
        probe = message
      }
      return message
    }
    const draw = OffscreenCanvasRenderingContext2D.prototype.drawImage
    OffscreenCanvasRenderingContext2D.prototype.drawImage = function(frame, ...args) {
      const result = draw.call(this, frame, ...args)
      if (frame instanceof VideoFrame) {
        const now = performance.now()
        if (drawnAt != null) longestGap = Math.max(longestGap, now - drawnAt)
        drawnAt = now
        self.nextDraw?.(frame.timestamp, probe, now)
      }
      return result
    }
    MessagePort.prototype.postMessage = function(msg, ...args) {
      if (['stats','target','locked','failed'].includes(msg?.op)) {
        const now = performance.now()
        const state = msg.op === 'stats'
          ? [msg.metrics.received, msg.metrics.decoded, msg.metrics.frames, msg.metrics.repairs, msg.value.rtt,
            msg.metrics.limits?.bitrate, msg.metrics.limits?.lastAdjustment]
          : [msg.color ?? msg.value ?? msg.reason]
        log.push([Math.round(now), msg.op, ...state, Math.round(now - drawnAt), Math.round(longestGap)])
        if (msg.op === 'stats') {
          const steady = msg.value.fps >= 18 && Number.isFinite(msg.value.rtt) && msg.value.rtt <= 125 &&
            longestGap <= 125 && now - drawnAt <= 125
          // One bad sample accounts for at most one reporting interval.
          // A silent or wedged worker cannot keep extending recovery.
          if (!steady) self.unsteadyMs += Math.min(1000, now - lastStats)
          lastStats = now
          self.onPlaying?.(steady, msg.metrics.frames)
          longestGap = 0
        }
        if (log.length > 18) log.shift()
      }
      return post.call(this, msg, ...args)
    }
  })
  const loc = query => page.locator(query)
  const click = query => loc(query).click()
  const tap = query => loc(query).tap()
  async function duringRefresh(check) {
    await media.evaluate(() => { self.holdVideo = true })
    await loc('body.recovering #recovery:not([hidden])').waitFor({state:'attached'})
    assert(await loc('#viewport').evaluate(el => el.inert))
    await check()
    await media.evaluate(() => { self.holdVideo = false })
    await wait(() => !document.body.classList.contains('recovering'))
  }
  const showControls = async () => {
    // A temporarily locked toolbar can be expanded but invisible.
    if (await loc('#grip').getAttribute('aria-expanded') !== 'true') await tap('#grip')
    await loc('#tools').waitFor()
  }
  const dragHandle = async (dx, dy, retract = false) => {
    const r = await loc('#grip').boundingBox()
    assert(r.width >= 44 && r.height >= 44)
    const x = r.x+r.width/2, y = r.y+r.height/2
    await page.mouse.move(x, y)
    await page.mouse.down()
    await page.mouse.move(x+dx, y+dy, {steps:6})
    if (retract) await page.mouse.move(x, y, {steps:4})
    await page.mouse.up()
  }
  async function expectKeys(expected) {
    // Completing the local animation does not acknowledge the input
    // stream. Observe the device without repeating any gesture.
    const keys = () => read('events').match(/^key \d+$/gm) || []
    const end = performance.now() + 900
    let actual = keys()
    while (actual.length < expected.length && performance.now() < end) {
      await page.waitForTimeout(10)
      actual = keys()
    }
    assert.deepEqual(actual, expected)
  }
  const wait = fn => page.waitForFunction(fn)
  const color = i => page.waitForFunction(channel => {
    const c = document.querySelector('#display')
    const ctx = window.probePixel ??= new OffscreenCanvas(1,1).getContext('2d', {willReadFrequently:true})
    ctx.drawImage(c,c.width / 2,c.height / 2,1,1,0,0,1,1)
    const rgba = ctx.getImageData(0,0,1,1).data
    return rgba[channel] > 185 && rgba[3-channel] < 80
  },i)
  // After a scheduler stall a burst of queued frames can be newer than
  // the last pong but still far behind the live picture. Wait for two
  // current draws on separate ticks of the 24 Hz fixture. The time since
  // the probe was sent bounds frame age without synchronizing clocks.
  async function freshPicture() {
    await loc('body.live:not(.recovering) #display').waitFor()
    await media.evaluate(() => new Promise((resolve,reject) => {
      const timer = setTimeout(() => reject(new Error('No host-confirmed test picture')), 2800)
      let first
      self.nextDraw = (stamp, probe, now) => {
        const elapsed = now - probe?.id
        if (!probe?.frameUs || stamp < probe.frameUs || elapsed > 1000 ||
            elapsed + (probe.clockUs - stamp) / 1000 > 125) {
          first = undefined
          return
        }
        if (first == null || now - first > 125) first = now
        if (now - first < 20) return
        self.nextDraw = null
        clearTimeout(timer)
        resolve()
      }
    }))
  }
  // Let the browser send a complete tap without waiting for an Android
  // round trip between down and up. Use a held finger for layout changes.
  async function touchAt(x, y, whileHeld, cancel = false) {
    if (whileHeld) await page.mouse.move(x,y)
    await freshPicture()
    const start = read('events').length
    const touches = () => read('events').slice(start).split('\n').filter(line => line.startsWith('touch '))
    if (whileHeld) {
      await page.mouse.down()
      for (let i=0; i<100 && !touches().length; i++) await page.waitForTimeout(10)
      const down = touches()
      assert.equal(down.length,1,JSON.stringify(down))
      assert.match(down[0],/^touch 0 1 /)
      await whileHeld()
      await page.mouse.up()
    } else {
      await page.touchscreen.tap(x,y)
    }
    for (let i=0; i<100 && touches().length<2; i++) await page.waitForTimeout(10)
    const all = touches()
    assert.equal(all.length,2,JSON.stringify(all))
    assert.match(all[0],/^touch 0 1 /)
    assert.equal(all[1],all[0].replace('touch 0 1 ', cancel ? 'touch 3 0 ' : 'touch 1 0 '))
    return all[0]
  }
  assert.equal(await loc('html').getAttribute('lang'), language === 'en' ? 'en' : 'zh-CN')
  const manifest = await page.evaluate(async () => (await fetch(document.querySelector('link[rel=manifest]').href)).json())
  assert.equal(manifest.start_url, '/?lang=' + language)
  assert.equal(manifest.display, 'fullscreen')
  assert.equal(await loc('#connect input[name=fps]:checked').inputValue(), '0')
  assert.equal(await loc('#connect input[name=quality]:checked').inputValue(), 'detail')
  assert.equal(await loc('#connect [value=detail] + span small').textContent(), '20–30 Mbps')
  // Exercise the live upgrade from Fast later in the same session.
  await tap('#connect [name=quality][value=fast]')
  assert(await loc('#startFull').isChecked())
  assert.equal(await loc('#remember').isVisible(), relay)
  if (relay) await loc('#remember').uncheck()
  if (checkRestore) {
    // A cancelled request must not come back when the probe completes.
    await loc('#token').fill(token)
    await loc('#token').press('Enter')
    await click('#cancel')
    await page.evaluate(() => window.proceed())
    await wait(() => !document.getElementById('audio').disabled)
    assert.equal(await loc('#token').inputValue(), '')
    assert(await loc('#cancel').isHidden())
    assert(!existsSync(join(dir, 'events')))
    for (const menu of ['#codec', '#tuneCodec']) {
      const unsupported = loc(menu + ' option[value=h265]')
      assert(await unsupported.isDisabled())
      assert.match(await unsupported.textContent(), language === 'en' ? /Unavailable/ : /不可用/)
    }
  }
  await loc('#codec').selectOption(codec)
  await loc('#audio').check()
  // Even a valid key in the form must never start mirroring when
  // checking an Internet-facing relay's UDP port.
  await loc('#token').fill(token)
  await tap('#help')
  await tap('#runCheck')
  await loc('#checkNote[data-state="ok"], #checkNote[data-state="error"]').waitFor()
  assert.equal(await loc('#checkNote').getAttribute('data-state'), 'ok', await loc('#checkNote').textContent())
  assert.match(await loc('#checkPort').textContent(), /^UDP \d+$/)
  const address = process.env.IPV6_MEDIA === '1' && restartRelay ? '[::1]' : new URL(origin).hostname
  assert.equal(await loc('#checkHost').textContent(), address)
  assert.match(await loc('#handshake').textContent(), /^\d+ ms$/)
  assert.equal(await loc('#checkRoute').textContent(), relay
    ? language === 'zh' ? '中继配置' : 'Relay config'
    : language === 'zh' ? '网关配置' : 'Gateway config')
  await tap('#guideDialog .close')
  assert(!existsSync(join(dir, 'events')))
  await loc('#token').fill('intentionally-wrong-browser-access-key')
  // Boot a new process while the user is on the form. The browser
  // should reach authentication with the new transport identity.
  if (restartRelay) await restartRelay()
  await click('#submit')
  await loc('#error').waitFor()
  assert.match(await loc('#error').textContent(), language === 'en' ? /Incorrect access key/ : /连接密钥不正确/)
  await wait(() => !document.fullscreenElement)
  assert(!existsSync(join(dir, 'events')))
  if (relay) {
    const pick = loc('#accessFile')
    assert(await loc('#loadAccess').isVisible())
    const pasteSetup = text => loc('#token').evaluate((input, text) => {
      const event = new Event('paste', {cancelable:true})
      Object.defineProperty(event,'clipboardData',{value:{files:[],getData:() => text}})
      return input.dispatchEvent(event)
    }, text)
    assert.equal(await pasteSetup('https://other.example.org\n' + token),false)
    assert.equal(await loc('#token').inputValue(),'')
    const fileText = ['wt-scrcpy browser',origin,token,''].join('\r\n')
    assert.equal(await pasteSetup(fileText),false)
    assert(await loc('#token').evaluate((el,key) => el.value === key && el.type === 'password', token))
    await loc('#token').fill('')
    assert(await loc('#manualKey').evaluate((box,text) => {
      const file = new File([text],'browser.wt-browser')
      for (const action of ['dragover','drop']) {
        const event = new Event(action,{bubbles:true,cancelable:true})
        Object.defineProperty(event,'dataTransfer',{value:{types:['Files'],files:[file]}})
        if (box.dispatchEvent(event) || box.classList.contains('drop') !== (action === 'dragover')) return false
      }
      return true
    },fileText))
    await loc('#loadAccess[data-state=loaded]').waitFor()
    assert(await loc('#token').evaluate((el,key) => el.value === key && el.type === 'password', token))
    assert(!existsSync(join(dir,'events')))
    await pick.setInputFiles(join(dir,'relay','device.wt-device'))
    await wait(() => document.querySelector('#error').textContent.includes('browser.wt-browser'))
    assert.equal(await loc('#token').inputValue(),'')
    await pick.setInputFiles({name:'browser.wt-browser', mimeType:'text/plain',
      buffer:Buffer.from('wt-scrcpy browser\nhttps://other.example.org\n' + token + '\n')})
    await wait(() => /domain|域名/.test(document.querySelector('#error').textContent))
    assert.equal(await loc('#token').inputValue(),'')
    // Simulate a provider fetching an iCloud file. Tapping Reveal
    // during the wait must not reveal the key when it arrives.
    const deferSelection = () => page.evaluate(() => {
      const read = File.prototype.text
      File.prototype.text = function() {
        File.prototype.text = read
        return new Promise(resolve => { window.resumeFile = () => read.call(this).then(resolve) })
      }
    })
    await deferSelection()
    await pick.setInputFiles(join(dir,'relay','browser.wt-browser'))
    await loc('#loadAccess[data-state=reading]').waitFor()
    assert(await loc('#submit').isDisabled())
    await tap('#loadAccess')
    assert(await loc('#submit').isEnabled())
    await loc('#token').fill('typed after cancel')
    await page.evaluate(() => window.resumeFile())
    assert.equal(await loc('#token').inputValue(), 'typed after cancel')
    await deferSelection()
    await pick.setInputFiles(join(dir,'relay','browser.wt-browser'))
    await loc('#loadAccess[data-state=reading]').waitFor()
    await tap('#reveal')
    await page.evaluate(() => window.resumeFile())
    await loc('#loadAccess[data-state=loaded]').waitFor()
    assert(await loc('#submit').isEnabled())
    assert(await loc('#error').isHidden())
    assert(await loc('#token').evaluate((el,key) => el.value===key && el.type==='password',token))
    assert.equal(await pick.inputValue(),'')
    assert(!existsSync(join(dir,'events')))
  } else {
    assert(await loc('#loadAccess').isHidden())
    await loc('#token').fill(token)
  }
  // iOS shrinks the visual viewport without moving the layout viewport.
  const beside = await page.evaluate(() => {
    Object.defineProperty(visualViewport, 'height', {configurable:true, value:innerHeight-340})
    visualViewport.dispatchEvent(new Event('resize'))
    const key = document.querySelector('#token').getBoundingClientRect()
    const button = document.querySelector('#submit').getBoundingClientRect()
    return button.width >= 44 && button.height >= 44 && button.left > key.right &&
      Math.abs(button.top-key.top) < 4 && button.right <= innerWidth
  })
  assert(beside, 'keyboard left no visible action beside the key')
  await loc('#token').press('Enter')
  await page.evaluate(() => {
    delete visualViewport.height
    visualViewport.dispatchEvent(new Event('resize'))
  })
  await loc('#display').waitFor()
  await color(2)
  assert(!(await loc('#token').inputValue()), 'access key field was not cleared')
  // The first smooth second can precede a startup stall. Observe
  // six GOPs' worth of draws and two consecutive paced samples within
  // the original startup budget. Keep the whole timeline, including gaps.
  const [, startup] = await Promise.all([
    wait(() => window.analysis.matches >= 8),
    media.evaluate(timeout => new Promise((resolve, reject) => {
      const timer = setTimeout(() => reject(new Error('No steady playback at startup')), timeout)
      let paced = 0
      self.onPlaying = (steady, frames) => {
        paced = steady ? paced + 1 : 0
        if (frames < 6 * 24 || paced < 2) return
        clearTimeout(timer)
        self.onPlaying = null
        resolve(self.streamLog.filter(row => row[1] === 'stats' || row[1] === 'locked'))
      }
    }), pageTimeout),
  ])
  console.log('Startup samples including draw age and max gap (ms)', JSON.stringify(startup))
  assert.equal(read('events').split('start ').length - 1, 1, 'device restarted during startup')
  // Exercise a standalone window with insets even on headless desktop runners.
  assert(await loc('[name=screen][value=edge]').isChecked())
  await page.evaluate(() => {
    document.body.style.setProperty('--top','59px')
    document.body.style.setProperty('--bottom','34px')
    document.querySelector('[name=screen][value=safe]').click()
  })
  assert(await loc('[name=screen][value=safe]').isChecked())
  await wait(() => {
    const r = document.querySelector('#display').getBoundingClientRect()
    return r.top >= 58.9 && r.bottom <= innerHeight - 35.9 && Math.abs(r.width * 2 - r.height) < 1
  })
  // The fake safe-area change triggers a ResizeObserver that releases
  // contacts. Finish that layout before starting a fresh gesture.
  await page.evaluate(() => new Promise(done => requestAnimationFrame(() => requestAnimationFrame(done))))
  const box = await loc('#display').boundingBox()
  // Drop every movement datagram. The last point of a held drag must
  // arrive on the action stream before pointerup, without a new expiry.
  await media.evaluate(delay => {
    const writer = WritableStreamDefaultWriter.prototype
    const write = writer.write
    self.finishMove = () => {
      writer.write = write
      return {datagrams:self.moveSamples, settled:self.confirmations}
    }
    if (delay) {
      const later = self.setTimeout
      self.setTimeout = (fn, ms, ...args) => {
        if (ms !== 9) return later(fn, ms, ...args)
        self.setTimeout = later
        return later(fn, 620, ...args)
      }
    }
    self.moveSamples = []
    self.confirmations = []
    const start = performance.now()
    const events = self.moveEvents = []
    const record = type => events.push([Math.round(performance.now()-start), type])
    const decoder = new TextDecoder()
    writer.write = function(chunk) {
      if (chunk[0] === 123 && chunk.at(-1) === 10) {
        const event = JSON.parse(decoder.decode(chunk))
        record(event.type)
        if (event.type === 'settle') {
          const {id,seq,x,y,w,h,untilUs,atMs} = event
          self.confirmations.push({id,seq,x,y,w,h,untilUs,atMs})
        }
      } else if (chunk.byteLength === 56 && new DataView(chunk.buffer,chunk.byteOffset).getUint32(40)) {
        record('hold')
      }
      if (chunk.byteLength === 59 && chunk[0] === 0) {
        record('drop')
        const view = new DataView(chunk.buffer,chunk.byteOffset)
        self.moveSamples.push({
          id:view.getUint32(0), seq:view.getUint32(4), x:view.getUint16(8), y:view.getUint16(10),
          w:view.getUint16(12), h:view.getUint16(14), untilUs:Number(view.getBigInt64(16)), atMs:view.getUint32(24),
        })
        if (delay) self.delayUntil = performance.now() + 520
        return Promise.resolve()
      }
      return write.call(this, chunk)
    }
  }, delayTimers)
  // Exercise the drag before synchronously reading pixels from the GPU.
  // A stalled main thread during a quiet hold deliberately cancels it.
  await page.mouse.move(box.x+box.width/2,box.y+box.height/2)
  await freshPicture()
  await page.mouse.down()
  await page.mouse.move(box.x+box.width*.75,box.y+box.height/2)
  for (let i=0; i<50 && !read('events').includes('touch 2 1'); i++) await page.waitForTimeout(10)
  if (!read('events').includes('touch 2 1')) {
    console.error('Missing held movement. Worker writes in ms', await media.evaluate(() => self.moveEvents))
  }
  assert.match(read('events'), /touch 2 1 (119|120) (159|160) 160 320/)
  if (delayTimers) {
    await page.waitForTimeout(680)
    assert(await media.evaluate(() => self.missedTicks > 0))
    assert(!read('events').includes('touch 3 0'), 'live page lost its contact during timer delay')
  }
  const {datagrams, settled} = await media.evaluate(() => self.finishMove())
  assert(datagrams.length === 1 || datagrams.length === 2)
  if (delayTimers) assert.equal(datagrams.length, 1, 'late timer replayed a settled point')
  if (datagrams.length === 2) assert.deepEqual(datagrams[1], datagrams[0])
  assert.deepEqual(settled, [datagrams[0]])
  // A second thumb at the handle's height must still land on the
  // picture. Inspect hit testing while the first contact is captured.
  assert(await loc('#grip').evaluate(grip => {
    const panel = document.querySelector('#display').getBoundingClientRect()
    const r = grip.getBoundingClientRect()
    return r.left < panel.right && document.elementFromPoint(panel.right-2,r.top+r.height/2)?.id === 'display'
  }))
  await color(1)
  await page.mouse.move(box.x+box.width/3,box.y+box.height/3,{steps:6})
  await page.mouse.up()
  await color(2)
  assert(read('events').includes('touch 2 1'))
  // A stream interrupted by the OS must not click the pressed button.
  // Simulate pointercancel while the browser still owns a real pointer.
  const lifts = () => read('events').split('touch 1 0').length
  const beforeCancel = lifts()
  await loc('#display').evaluate(canvas => {
    canvas.addEventListener('pointerdown', e => {
      canvas.dispatchEvent(new PointerEvent('pointercancel', {pointerId:e.pointerId}))
    }, {once:true})
  })
  await page.mouse.down()
  await page.mouse.up()
  await color(2)
  for (let i=0; i<50 && !read('events').includes('touch 3 0'); i++) await page.waitForTimeout(10)
  assert.match(read('events'), /touch 0 1 [^\n]+\ntouch 3 0 /)
  assert.equal(lifts(),beforeCancel)
  assert.equal(await loc('#grip').evaluate(el => getComputedStyle(el).pointerEvents), 'auto')
  const startGrip = await loc('#grip').boundingBox()
  await page.mouse.move(startGrip.x + 14, startGrip.y + 20)
  await page.mouse.down()
  await loc('#restoreSize').waitFor()
  await page.mouse.up()
  const reach = await loc('#display').boundingBox()
  assert(reach.height < box.height * .7 && reach.x > box.x && reach.y > box.y)
  assert(reach.x + reach.width <= startGrip.x + .5, 'handle covers the one-handed picture')
  const reachTap = await touchAt(reach.x + reach.width * .5, reach.y + reach.height * .5)
  assert.match(reachTap, /touch 0 1 (79|80) (159|160) 160 320/)
  await color(2)
  await tap('#restoreSize')
  await wait(() => !document.body.classList.contains('reach'))
  if (checkRestore) {
    // A trusted pointer immediately after a foreground transition must
    // not reach a retained image, even before the recovery UI appears.
    const visibility = hidden => page.evaluate(value => {
      if (value) Object.defineProperty(document, 'hidden', {configurable:true, value:true})
      else delete document.hidden
      document.dispatchEvent(new Event('visibilitychange'))
    }, hidden)
    await media.evaluate(() => { self.holdVideo = true })
    await visibility(true)
    await page.waitForTimeout(130)
    const previousActivity = read('activity')
    const beforeReturn = read('events').split('touch 0').length
    await visibility(false)
    await page.touchscreen.tap(165, 262)
    await loc('#recovery').waitFor()
    assert.equal(read('events').split('touch 0').length, beforeReturn)
    assert.notEqual(read('activity'), previousActivity, 'return did not renew Android activity')
    await media.evaluate(() => { self.holdVideo = false })
    await wait(() => !document.body.classList.contains('recovering'))
    assert.equal(read('events').split('start ').length-1,1)
    await media.evaluate(() => { self.holdVideo = true })
    await loc('#recovery').waitFor()
    assert(await loc('#viewport').evaluate(el => el.inert))
    const n = read('events').split('touch 0').length
    await page.touchscreen.tap(165, 262)
    await media.evaluate(() => { self.holdVideo = false })
    await wait(() => !document.body.classList.contains('recovering'))
    assert.equal(read('events').split('touch 0').length, n)
    assert(read('events').indexOf('sync ') >= 0)
    assert(read('events').indexOf('repair') > read('events').indexOf('sync '))

    // A longer switch keeps audio and the session alive, but does not
    // waste bandwidth decoding a moving display behind another app.
    await visibility(true)
    await page.waitForTimeout(2100)
    const outputs = () => media.evaluate(() => self.outputs)
    const paused = await outputs()
    const lastActivity = read('activity')
    const heard = await page.evaluate(() => window.analysis.matches)
    await page.waitForFunction(n => window.analysis.matches >= n + 15, heard)
    assert.equal(await outputs(), paused)
    const syncs = () => read('events').split('sync ').length
    const priorSyncs = syncs()
    assert.equal(read('activity'), lastActivity, 'hidden page refreshed Android activity')
    await visibility(false)
    for (let i=0; i<80 && await outputs() === paused; i++) await page.waitForTimeout(15)
    assert(await outputs() > paused && syncs() > priorSyncs)
    assert.equal(read('activity'), lastActivity + ' resume')
    assert.equal(read('events').split('start ').length-1,1)
  }
  const firstY = (await loc('#grip').boundingBox()).y
  await dragHandle(1, -90)
  assert(Math.abs((await loc('#grip').boundingBox()).y - firstY + 90) < 2)
  await dragHandle(-68, 0, true)
  await dragHandle(-68, 0)
  await dragHandle(-68, -56)
  await dragHandle(-68, 56)
  assert(!(await loc('#tools').isVisible()))
  if (engine === 'chromium') {
    await loc('#display').focus()
    await page.keyboard.press('Tab')
    assert(await loc('#grip').evaluate(el => el === document.activeElement))
    await page.keyboard.press('Enter')
    await page.keyboard.press('Tab')
    assert(await loc('#tools button').first().evaluate(el => el === document.activeElement))
  } else {
    // A completed tap in mobile Safari can lack the follow-up click.
    await loc('#grip').evaluate(el => el.addEventListener('click',
      e => e.stopImmediatePropagation(), {capture:true, once:true}))
    await showControls()
  }
  for (const button of await loc('#tools button').all()) {
    const rect = await button.boundingBox()
    assert(rect.width >= 44 && rect.height >= 44)
    assert(rect.x >= 0 && rect.x + rect.width <= 390)
  }
  const navigationKeys = ['key 4', 'key 3', 'key 187']
  await expectKeys(navigationKeys)
  // The viewport can change while Android keeps the same frame size.
  // Do not reinterpret a held portrait contact in landscape coordinates.
  const insets = values => page.evaluate(v => {
    for (const [side, px] of Object.entries(v)) document.body.style.setProperty('--'+side, px+'px')
  },values)
  const held = await touchAt(box.x+box.width*.34,box.y+box.height*.42, async () => {
    await insets({left:47,right:47,top:0,bottom:21})
    await page.setViewportSize({width:874,height:402})
    await wait(() => document.querySelector('#workspace.side-controls'))
  }, true)
  assert.match(held, /touch 0 1 (53|54|55) (133|134|135) 160 320/)
  await color(2)
  await showControls()
  const portrait = await loc('#display').boundingBox()
  const keys = await loc('#tools').boundingBox()
  const info = await loc('#stats').boundingBox()
  assert(keys.x > portrait.x + portrait.width && info.x + info.width < portrait.x)
  async function checkTargets() {
    // A picture lock intentionally intercepts the whole screen. Check
    // readiness and hit targets together, so an intervening lock cannot
    // be mistaken for an overlapping button. Fail any bad live layout.
    const result = await page.waitForFunction(() => {
      if (document.body.classList.contains('recovering')) return false
      const buttons = document.querySelectorAll('#tools button, #lens:not([hidden]) button, #mute, #fps, #grip')
      if (!buttons.length) throw new Error('No landscape controls')
      return [...buttons].flatMap(el => {
        const r = el.getBoundingClientRect()
        const hit = document.elementFromPoint(r.left+r.width/2,r.top+r.height/2)
        // A translated 44px button can measure 43.99998 during reveal.
        // Check the layout size and hit-test its actual screen position.
        if (el.offsetWidth >= 44 && el.offsetHeight >= 44 && r.left >= 47 && r.right <= innerWidth-47 &&
            r.top >= 0 && r.bottom <= innerHeight-21 && el.contains(hit)) return []
        return [[el.id || el.dataset.key, r.x, r.y, r.width, r.height, hit?.id || hit?.tagName]]
      })
    }, null, {timeout:2800})
    const clipped = await result.jsonValue()
    await result.dispose()
    assert.deepEqual(clipped, [], 'landscape controls must be tappable within the safe area')
  }
  await checkTargets()
  const beforePan = read('events').split('touch 0 ').length
  await tap('#moreButton')
  await tap('#lensButton')
  const map = await loc('#lensMap').boundingBox()
  assert.equal(await loc('#lensMap').getAttribute('aria-label'), language === 'zh' ? '移动视野' : 'Pan the view')
  const twice = await loc('#display').boundingBox()
  async function checkGutters() {
    const box = await loc('#display').boundingBox()
    const panel = await loc('#lens').boundingBox()
    const stats = await loc('#stats').boundingBox()
    const tools = await loc('#tools').boundingBox()
    const handle = await loc('#grip').boundingBox()
    assert(stats.y >= 0 && stats.y + stats.height < panel.y)
    if (handle.x > box.x) {
      assert(panel.x + panel.width < box.x && stats.x + stats.width < box.x)
      assert(tools.x > box.x + box.width && tools.x + tools.width <= handle.x)
    } else {
      assert(panel.x > box.x + box.width && stats.x > box.x + box.width)
      assert(tools.x >= handle.x + handle.width && tools.x + tools.width < box.x)
    }
    await checkTargets()
  }
  await checkGutters()
  assert(map.width >= 44 && map.height >= 44 && Math.abs(twice.height/portrait.height-2) < .01)
  await page.mouse.move(map.x + map.width/2, map.y + map.height/2)
  await page.mouse.down()
  await page.mouse.move(map.x + map.width/2, map.y + map.height + 8, {steps:6})
  await page.mouse.up()
  const panned = await loc('#display').boundingBox()
  assert(Math.abs(panned.y + panned.height - portrait.y - portrait.height) < 1)
  const frame = await loc('#lensFrame').boundingBox()
  const grab = Math.round(frame.y + frame.height*.28)
  await page.mouse.move(map.x + map.width/2,grab)
  await page.mouse.down()
  assert(Math.abs((await loc('#display').boundingBox()).y - panned.y) < 1)
  await page.mouse.move(map.x + map.width/2,grab-11)
  assert(Math.abs((await loc('#lensFrame').boundingBox()).y - frame.y + 11) < 1)
  await page.mouse.move(map.x + map.width/2,grab+4)
  await page.mouse.up()
  assert.equal(read('events').split('touch 0 ').length, beforePan)
  const zoomTap = await touchAt(portrait.x + portrait.width / 2,portrait.y + portrait.height / 2)
  assert.match(zoomTap, /touch 0 1 (79|80) (239|240) 160 320/)
  await color(2)
  assert(await loc('#lensMap').isHidden())
  await showControls()
  await tap('#lensScale')
  assert.equal(await loc('#lensScale').textContent(),'3×')
  await checkGutters()
  await tap('#moreButton')
  if (checkLock && !relay) {
    // A stall can start between opening More and moving the handle.
    await duringRefresh(async () => {
      assert(await loc('#moreDialog').isVisible(), 'picture refresh dismissed local settings')
      assert(await loc('#moreDialog .stream-pause').isVisible())
      assert(await loc('#moreDialog [data-key=Power]').isDisabled())
      assert(await loc('#moreDialog [data-action=rotate]').isDisabled())
      assert(await loc('#moreDialog [name=side][value=left]').isEnabled())
    })
    assert(await loc('#moreDialog [data-key=Power]').isEnabled())
    assert(await loc('#moreDialog .stream-pause').isHidden())
  }
  await tap('[name=side][value=left]')
  await tap('#moreDialog .close')
  await showControls()
  await checkGutters()
  const longPress = async () => {
    // A refresh can hide the handle without changing its layout box.
    // Raw mouse input skips Playwright actionability checks, so wait for
    // live frames and verify the handle itself before timing a hold.
    await freshPicture()
    await loc('#grip').waitFor({state:'visible'})
    assert(!await loc('#edge').evaluate(el => el.inert))
    const grip = await loc('#grip').boundingBox()
    await page.mouse.move(grip.x + grip.width/2,grip.y + grip.height/2)
    await page.mouse.down()
    await page.waitForTimeout(500)
    await page.mouse.up()
  }
  if (delayTimers) {
    assert(await media.evaluate(() => self.delayedSample && self.streamLog.some(e => e[1] === 'stats')),
      'the first heartbeat waited for a delayed timer despite live video')
    assert(await media.evaluate(() => self.motionProbe), 'moving video missed the intermediate heartbeat')
    // A 67 ms tap delivered after the hold timer must preserve zoom and pan.
    const zoomed = await loc('#display').boundingBox()
    await loc('#grip').evaluate(el => {
      let started
      el.addEventListener('pointerdown', e => { started = e.timeStamp }, {once:true, capture:true})
      el.addEventListener('pointerup', e => Object.defineProperty(e, 'timeStamp', {value:started+67}), {once:true, capture:true})
    })
    await longPress()
    assert(await loc('#tools').isHidden())
    await showControls()
    assert.equal(await loc('#lensScale').textContent(), '3×')
    assert.deepEqual(await loc('#display').boundingBox(), zoomed)
  }
  await tap('#lensClose')
  assert(Math.abs((await loc('#display').boundingBox()).height - portrait.height) < 1)
  await longPress()
  assert(await loc('#lensMap').isVisible())
  await longPress()
  assert(await loc('#lensMap').isHidden())
  assert(Math.abs((await loc('#display').boundingBox()).height - portrait.height) < 1)
  await insets({top:59,left:0,right:0,bottom:34})
  await page.setViewportSize({width:390,height:844})
  await wait(() => !document.querySelector('#workspace.side-controls'))
  await showControls()
  if (checkLock) {
    // The user just opened the controls to inspect a stutter. A picture
    // refresh must lock them, then restore them without another gesture.
    await duringRefresh(async () => {
      assert(await loc('#stats').evaluate(el => el.inert))
      assert(await loc('#tools').isHidden())
      // The old disconnect button occupied the center of the image and
      // accepted Enter or Space intended for the remote application.
      const stop = await loc('#stopRetry').boundingBox()
      assert(stop.x > 195 && stop.y >= 59 && stop.y + stop.height < 211 && stop.height >= 44)
      await page.keyboard.press('Enter')
      await page.keyboard.press('Space')
      await page.touchscreen.tap(195,464)
      assert(await loc('#recovery').isVisible())
    })
    assert(await loc('#fps').isVisible(), 'open controls lost on a picture refresh')
  }
  await tap('#fps')
  const route = relay ? ['云端中继', 'Cloud relay'] : ['直连网关', 'Direct']
  assert.equal(await loc('#route').textContent(), route[language === 'zh' ? 0 : 1])
  assert.equal(await loc('#infoDialog dd[data-relay]:visible').count(), relay ? 2 : 0)
  if (relay) {
    await wait(() => ['browserRtt', 'deviceRtt'].every(id => /^\d+ ms$/.test(document.getElementById(id).textContent)))
  }
  assert.equal(await loc('#codecBadge').textContent(), {av1:'AV1',h264:'H.264',h265:'H.265'}[codec])
  assert((await loc('#soundInfo').textContent()).includes('AAC'))
  await wait(() => document.querySelector('#audioSignal[data-state=present]:not([hidden])'))
  const tabBar = () => loc('.info-switch').boundingBox()
  const tabs = await tabBar()
  await tap('#motionTab')
  // The last complete second can still be the forced picture stall.
  // Wait for one sample showing progress across the whole video path.
  await wait(() => ['sourceFps', 'inFps', 'decodedFps', 'drawFps'].every(id =>
    Number(document.getElementById(id).textContent) > 0))
  assert.match(await loc('#captureQueue').textContent(), /^\d+ ms$/)
  assert.deepEqual(await tabBar(), tabs)
  const priorTouches = read('events').split('touch 0').length
  await tap('#measureMotion')
  await loc('#motionBadge').waitFor()
  assert.equal(await loc('#motionBadge b').textContent(), '')
  assert.equal(read('events').split('touch 0').length,priorTouches)
  await showControls()
  await tap('#fps')
  assert.equal(await loc('#measureMotion').textContent(), language === 'zh' ? '取消测量' : 'Cancel test')
  await tap('#measureMotion')
  assert(!(await loc('#motionBadge').isVisible()))
  assert(!(await loc('#motionMode').isVisible()))
  await tap('#healthTab')
  await wait(() => document.querySelector('#medianRtt').textContent.includes('ms'))
  assert.deepEqual(await tabBar(), tabs)
  assert.match(await loc('#firstFrameTime').textContent(), /^[1-9]\d* ms$/)
  assert.match(await loc('#audioGaps').textContent(), /^\d+ \/ \d+ ms$/)
  await tap('#openTrial')
  await tap('#beginTrial')
  await loc('#testNotice').waitFor()
  assert(!(await loc('#touchTrial').isVisible()))
  if (checkLock) {
    // A picture refresh while switching to the test page must not dismiss its setup.
    await duringRefresh(async () => {
      assert(await loc('#responseDialog').isVisible(), 'test setup disappeared on a picture refresh')
      assert(await loc('#beginTrial').isDisabled())
    })
    assert(await loc('#testNotice').isVisible())
    assert(await loc('#beginTrial').isEnabled())
  }
  writeFileSync(join(dir,'test-pad'), '')
  await wait(() => {
    const ctx = new OffscreenCanvas(1,1).getContext('2d')
    ctx.drawImage(document.querySelector('#display'),16,160,1,1,0,0,1,1)
    return ctx.getImageData(0,0,1,1).data[1] > 100
  })
  await tap('#beginTrial')
  await loc('#touchTrial').waitFor()
  const pad = await loc('#display').boundingBox()
  const initialTouches = read('events').split('touch 0').length
  // A brief picture lock, app switch or surface resize can cancel a trial
  // before the next Playwright call. Keep just those transitions for diagnosis.
  await page.evaluate(() => {
    window.trialEvents = []
    const watch = new MutationObserver(changes => {
      for (const {target, attributeName, oldValue} of changes) {
        window.trialEvents.push([target.id, attributeName, oldValue, target.getAttribute(attributeName)])
      }
    })
    for (const id of ['recovery','display','touchTrial','workspace']) {
      watch.observe(document.getElementById(id), {attributeFilter:['width','height','hidden'], attributeOldValue:true})
    }
    document.addEventListener('visibilitychange', () => window.trialEvents.push(document.visibilityState), {once:true})
    window.endTrialWatch = () => watch.disconnect()
  })
  await page.touchscreen.tap(pad.x+20,pad.y+20)
  // Resolve the visible center after layout settles on each tap. Stop as
  // soon as the trial exits, including when the target guard rejected it.
  for (let i=1; i<=10; i++) {
    try {
      if (checkRestore && i === 3) {
        // A press already past its host deadline never reached Android.
        // Keep the successful samples and let the next tap proceed.
        await page.waitForTimeout(250)
        await page.evaluate(() => {
          window.addEventListener('pointerdown', e => {
            Object.defineProperty(e, 'timeStamp', {value:e.timeStamp - 1200})
          }, {once:true, capture:true})
        })
        await tap('#display')
        await wait(() => /Try again|请再点一次/.test(document.querySelector('#touchPrompt').textContent))
        assert.equal(await loc('#touchBar').evaluate(el => el.value), i-1)
        assert.equal(read('events').split('touch 0').length, initialTouches+i-1)
      }
      if (checkRestore && i === 5) {
        // Lose video while the control channel stays healthy. Keep the pad
        // guard active across the lock, with no delivery or replay behind it.
        await media.evaluate(() => { self.holdVideo = true })
        writeFileSync(join(dir,'animate-pad'), '')
        await loc('#recovery').waitFor()
        assert(await loc('#viewport').evaluate(el => el.inert))
        await page.touchscreen.tap(pad.x + pad.width/2, pad.y + pad.height/2 - 32)
        await media.evaluate(() => { self.holdVideo = false })
        await wait(() => !document.body.classList.contains('recovering'))
        rmSync(join(dir,'animate-pad'))
        assert.equal(await loc('#touchBar').evaluate(el => el.value), i-1)
        assert.equal(read('events').split('touch 0').length, initialTouches+i-1)
      }
      // Separate single taps as a person following the color prompt would.
      // Every physical tap must be counted on the first attempt.
      await page.waitForTimeout(250)
      assert(await loc('#touchTrial').isVisible(), 'touch trial stopped before tap')
      await tap('#display')
      await page.waitForFunction(n => document.querySelector('#touchTrial').hidden ||
        document.querySelector('#touchBar').value === n, i, {timeout:3500})
      if (i < 10) assert.equal(await loc('#touchBar').evaluate(el => el.value), i)
      else {
        assert(await loc('#testResult').isVisible())
        assert((await loc('#touchCount').textContent()).includes('10 / 10'))
        if (checkRestore) assert.match(await loc('#touchCount').textContent(), /(?:timeouts|超时) 1$/i)
      }
      assert.equal(read('events').split('touch 0').length, initialTouches+i)
    } catch (error) {
      const state = await page.evaluate(() => ({
        done: document.querySelector('#touchBar').value,
        prompt: document.querySelector('#touchPrompt').textContent,
        notice: document.querySelector('#responseDialog').open ? document.querySelector('#testNotice').innerText : null,
        transitions: window.trialEvents.slice(-12),
        recovery: document.querySelector('#recoverLabel').textContent,
        trial: !document.querySelector('#touchTrial').hidden,
        recovering: document.body.classList.contains('recovering'),
      }))
      const events = read('events')
      console.error('Touch trial', {i, ...state, errors, delivered:events.split('touch 0').length-initialTouches})
      console.error('Host', events.trim().split('\n').slice(-8))
      throw error
    }
  }
  await page.evaluate(() => window.endTrialWatch())
  for (const id of ['touchDispatch','touchDrawn','touchCommit']) {
    assert.match(await loc('#'+id).textContent(), /^\d+ ms$/)
  }
  assert.equal(await loc('#touchSeries i').count(),10)
  // If Android leaves the test activity, stop even before the next tap.
  await tap('#beginTrial')
  await loc('#touchTrial').waitFor()
  rmSync(join(dir,'test-pad'))
  await loc('#testNotice').waitFor()
  assert(!(await loc('#touchTrial').isVisible()))
  assert.equal(read('events').split('touch 0').length, initialTouches+10)
  await tap('#responseDialog .close')
  await showControls()
  await tap('#fps')
  await tap('#infoTitle')
  await click('#infoDialog .close')
  await click('#mute')
  const mutedTitle = await loc('#mute').getAttribute('title')
  await tap('#keyboardButton')
  const small = await loc('#display').boundingBox()
  await tap('#zoom')
  const enlarged = await loc('#display').boundingBox()
  assert(enlarged.width > small.width && Math.abs(enlarged.width - 390) < 1)
  await loc('#pan').evaluate(el => {
    el.value = '900'
    el.dispatchEvent(new Event('input'))
  })
  assert((await loc('#display').boundingBox()).y < enlarged.y)
  await tap('#zoom')
  assert(!(await loc('#pan').isVisible()))
  const draft = '你好 🪁'
  await loc('#text').dispatchEvent('compositionstart')
  await loc('#text').fill(draft)
  assert(await loc('#paste').isDisabled())
  await loc('#text').dispatchEvent('compositionend')
  assert(!read('events').includes('paste'))
  if (checkLock) {
    // Keep unsent text and keyboard focus. An attempted send during the
    // lock must not clear the draft or reach Android, even on recovery.
    await duringRefresh(async () => {
      assert.equal(await loc('#text').inputValue(), draft, 'refresh discarded a draft')
      assert(await loc('#text').evaluate(el => document.activeElement === el))
      assert(await loc('#paste').isDisabled())
      assert(await loc('#composer [data-key=Enter]').isDisabled())
      const overlay = await loc('#recovery').boundingBox()
      assert(overlay.y + overlay.height <= (await loc('#composer').boundingBox()).y + 1)
      await page.keyboard.press('Control+Enter')
    })
    assert.equal(await loc('#text').inputValue(), draft)
    assert(await loc('#paste').isEnabled())
    assert(!read('events').includes('paste'))
    // The device host rejects a delayed reliable paste. Retain the text,
    // report the rejection and wait for an explicit send from the user.
    await loc('#text').evaluate(el => {
      const stale = new KeyboardEvent('keydown', {key:'Enter', ctrlKey:true, bubbles:true})
      Object.defineProperty(stale, 'timeStamp', {value:performance.now() - 1200})
      el.dispatchEvent(stale)
    })
    assert.equal(await loc('#text').inputValue(), draft, 'draft disappeared before the host accepted it')
    await wait(() => /not sent|文字未发送/i.test(document.querySelector('#toast:not([hidden])')?.textContent))
    // A second picture lock can overlap the receipt. The pending paste
    // ends immediately, but sending must stay disabled until input resumes.
    assert.equal(await loc('#paste').getAttribute('aria-busy'), null)
    await loc('body.live:not(.recovering) #paste:enabled').waitFor()
    assert.equal(await loc('#text').inputValue(), draft)
    assert(!read('events').includes('paste'))
  }
  await tap('#paste')
  await wait(() => !document.querySelector('#text').value)
  assert(await loc('#text').evaluate(el => document.activeElement === el))
  await tap('#composer [data-key=Enter]')
  await tap('#composer [data-key=Backspace]')
  if (checkLock) {
    // Edit locally before the reply has a chance to arrive. The next
    // draft must survive the reply, and a repeated shortcut sends once.
    await loc('#text').fill('previous draft')
    const pending = await loc('#text').evaluate(el => {
      const width = el.getBoundingClientRect().width
      for (let i = 0; i < 2; i++) el.dispatchEvent(new KeyboardEvent('keydown', {key:'Enter', ctrlKey:true, bubbles:true}))
      el.value = 'new draft'
      el.dispatchEvent(new Event('input'))
      return [document.querySelector('#paste').ariaBusy, el.getBoundingClientRect().width - width]
    })
    assert.deepEqual(pending, ['true', 0])
    await wait(() => !document.querySelector('#paste').disabled)
    assert.equal(await loc('#text').inputValue(), 'new draft')
  }
  await loc('#text').fill('unsent draft')
  await tap('#done')
  assert.equal(await loc('#text').inputValue(), '')
  // A paste on the focused display opens a local draft. Nothing leaves
  // the page until Send. Never interact with the test machine's clipboard.
  await loc('#display').evaluate(canvas => {
    canvas.focus()
    const paste = new Event('paste', {cancelable:true})
    Object.defineProperty(paste,'clipboardData',{value:{getData:()=>'private draft'}})
    canvas.dispatchEvent(paste)
  })
  assert.equal(await loc('#text').inputValue(), 'private draft')
  await tap('#done')
  await showControls()
  await tap('#moreButton')
  await tap('[data-key=VolumeDown]')
  await tap('[data-key=VolumeUp]')
  await tap('[name=side][value=left]')
  await tap('[name=screen][value=edge]')
  await tap('#turn')
  await tap('#moreDialog .close')
  await wait(() => {
    const rect = document.querySelector('#display').getBoundingClientRect()
    return rect.width >= innerWidth - .1 && Math.abs(rect.top) < 1 && Math.abs(rect.width * 2 - rect.height) < 1
  })
  assert((await loc('#grip').boundingBox()).x < 5)
  await dragHandle(69, 0)
  await showControls()
  await expectKeys([...navigationKeys, 'key 66','key 67','key 25','key 24','key 4'])
  assert(read('events').includes('paste ' + Buffer.from(draft).toString('hex')))
  assert.equal(read('events').match(/paste /g).length, checkLock ? 2 : 1)
  if (checkLock) assert(read('events').includes('paste ' + Buffer.from('previous draft').toString('hex')))
  assert.deepEqual(await page.evaluate(() => Object.keys(localStorage).sort()),
    relay ? ['wt-scrcpy.remember','wt-scrcpy.view'] : ['wt-scrcpy.view'])
  if (relay) assert.equal(await page.evaluate(() => localStorage.getItem('wt-scrcpy.remember')), 'off')
  const prefs = JSON.parse(await page.evaluate(() => localStorage.getItem('wt-scrcpy.view')))
  assert.deepEqual(Object.keys(prefs).sort(), ['codec','fps','preset','screen','side','startFull','turn','y'])
  assert.equal(prefs.codec, codec)
  assert.equal(prefs.preset, 'fast')
  assert.equal(prefs.fps, 0)
  assert.equal(prefs.startFull, true)
  assert.equal(prefs.side, 'left')
  assert.equal(prefs.screen, 'edge')
  assert.equal(prefs.turn, true)
  await tap('#moreButton')
  await tap('#tuneButton')
  assert(await loc('#applyTune').isDisabled())
  assert.match(await loc('#tuneLive').textContent(), /(?:160 × 320|320 × 160).*1024 px/)
  await tap('#tune [name=quality][value=detail]')
  // The selection is still a draft. This line describes the active stream.
  assert.match(await loc('#tuneLive').textContent(), /1024 px/)
  if (checkLock && !relay) {
    await duringRefresh(async () => {
      assert(await loc('#tuneDialog').isVisible(), 'picture refresh discarded the quality draft')
      assert(await loc('#tuneDialog .stream-pause').isVisible())
      assert(await loc('#applyTune').isDisabled())
    })
    assert(await loc('#tune [name=quality][value=detail]').isChecked())
    assert(await loc('#applyTune').isEnabled())
    assert.match(await loc('#tuneLive').textContent(), /1024 px/)
  }
  // This assertion exercises an immediate, healthy-link upgrade. A rate
  // cut during the earlier video stalls deliberately survives a preset
  // change (TestPresetRespectsPressure). Wait for actual encoder recovery.
  const fastRate = Number(read('events').match(/^start \w+ \d+ true 1024 (\d+)$/m)[1])
  const currentRate = () => Number([...read('events').matchAll(/^limits (\d+) \d+$/gm)].at(-1)?.[1] ?? fastRate)
  let rate = currentRate()
  const unsteadyMs = () => media.evaluate(() => self.unsteadyMs)
  let accounted = rate < fastRate ? await unsteadyMs() : 0
  const recoveryStart = performance.now()
  let recoveryDeadline = recoveryStart + 20_000
  while (rate < fastRate && performance.now() < recoveryStart + 40_000) {
    await page.waitForTimeout(100)
    const next = currentRate()
    const now = performance.now()
    if (next < rate) {
      recoveryDeadline = now + 20_000
      accounted = await unsteadyMs()
      console.error('Encoder rate cut during recovery', {from:rate, to:next, elapsedMs:Math.round(now - recoveryStart)})
    } else if (next < fastRate && now >= recoveryDeadline) {
      // At minimum bitrate another stall cannot cause a cut. Credit only
      // the measured time below the same playback bar used at startup.
      const total = await unsteadyMs()
      if (total <= accounted) break
      recoveryDeadline += total - accounted
      console.error('Unsteady playback during recovery (ms)', Math.round(total - accounted))
      accounted = total
    }
    rate = next
  }
  assert.equal(rate, fastRate, 'encoder did not recover to the fast preset')
  await tap('#applyTune')
  await showControls()
  await tap('#fps')
  await tap('#motionTab')
  try {
    await wait(() => document.querySelector('#changeReason').textContent ===
      (document.documentElement.lang.startsWith('zh') ? '手动调整画质' : 'Manual preset'))
    assert(await loc('#changeReason').isVisible())
    assert.equal(await loc('#motionEdges').textContent(), '3200 / 320 px')
  } catch (error) {
    console.error('Live quality', {
      reason:await loc('#changeReason').textContent(),
      edges:await loc('#motionEdges').textContent(),
      rates:await loc('#targetActual').textContent(),
      updates:read('events').match(/limits \d+ \d+/g),
    })
    throw error
  }
  await tap('#infoDialog .close')
  await showControls()
  await tap('#moreButton')
  assert.match(read('events'), /limits 6000000 3200/)
  assert.equal(read('events').split('start ').length - 1, 1)
  await tap('#tuneButton')
  assert.match(await loc('#tuneLive').textContent(), /3200 px/)
  if (checkRestore) {
    writeFileSync(join(dir,'avc-only'), '')
    await loc('#tuneCodec').selectOption('av1')
    await tap('#applyTune')
    await wait(() => document.querySelector('body.live.immersive:not(.recovering) #toast:not([hidden])'))
    rmSync(join(dir,'avc-only'))
    assert.equal(await loc('#codec').inputValue(), 'h264')
    assert.equal(await loc('#mute').getAttribute('title'), mutedTitle)
    await showControls()
    await tap('#moreButton')
    await tap('#tuneButton')
  }
  await tap('#tune [name=quality][value=balanced]')
  await tap('#tune [name=fps][value="120"]')
  assert.equal(await loc('#tune [value=balanced] + span small').textContent(), '6 Mbps')
  await tap('#applyTune')
  await loc('#tuneDialog').waitFor({state:'hidden'})
  await wait(() => document.querySelector('body.live.immersive:not(.recovering) #fpsCap')?.textContent === '120 FPS')
  assert(!(await loc('#pairing').isVisible()))
  assert.equal(await loc('#token').inputValue(), '')
  assert.match(read('events'), /start \w+ 120 true 1600 6000000/)
  await showControls()
  assert.equal(await loc('#mute').getAttribute('title'), mutedTitle)
  await tap('#fps')
  assert.equal(await loc('#videoDimensions').textContent(), '160 × 320')
  await tap('#infoDialog .close')
  for (let i=0; i<2; i++) {
    await tap('#moreButton')
    if (i === 0) writeFileSync(join(dir,'hold-first-picture'), '')
    await tap('[data-action=rotate]')
    await wait(() => document.querySelector('#display.turned')?.width === 320)
    assert.equal(read('events').match(/surface-reset/g)?.length, 1)
    const b = await loc('#display').boundingBox()
    assert(Math.abs(b.width - 390) < 1 && Math.abs(b.width * 2 - b.height) < 1)
    // Test each tap on a fresh picture, including the first rotation
    // after a reconnect. The device must see its own matching lift.
    const turnedTap = await touchAt(b.x+b.width*.25, b.y+b.height*.75)
    assert.match(turnedTap, /^touch 0 1 (239|240) (119|120) 320 160$/)
    if (i === 1) {
      // Extra height changes only the gutter below this top-aligned
      // picture. Neither window resize nor ResizeObserver may cancel it.
      const held = await touchAt(b.x+b.width*.5, b.y+b.height*.5, async () => {
        await page.setViewportSize({width:390,height:866})
        await page.evaluate(() => new Promise(done => requestAnimationFrame(() => requestAnimationFrame(done))))
        assert.deepEqual(await loc('#display').boundingBox(), b)
      })
      assert.match(held, /^touch 0 1 (159|160) (79|80) 320 160$/)
      await page.setViewportSize({width:390,height:844})
    }
    await color(2)
    await showControls()
    await tap('#moreButton')
    if (i === 1) {
      await tap('#tuneButton')
      await tap('#tune [name=quality][value=detail]')
    }
    const sheet = i === 0 ? '#moreDialog' : '#tuneDialog'
    // Pause only the public lookup so a fast reconnect cannot outrun
    // inspection of the locked surface. Both drops follow a working frame.
    await page.evaluate(() => {
      const request = window.fetch
      const wait = new Promise(resolve => { window.resumeConfig = resolve })
      window.fetch = async (url, init) => {
        if (url === '/config') {
          window.fetch = request
          await wait
        }
        return request(url, init)
      }
    })
    try {
      writeFileSync(join(dir,'drop'), '')
      await loc('body.recovering #recovery:not([hidden])').waitFor({state:'attached'})
      assert(await loc('body.live.immersive #viewport[inert]').count())
      assert(!(await loc('#pairing').isVisible()))
      assert(await loc('#retryNow').isHidden(), 'a new outage inherited a failed attempt’s delay')
      assert(await loc(sheet + ' .stream-pause').isVisible(), 'reconnect dismissed local settings')
      assert(await loc('#recovery').isHidden(), 'duplicate recovery overlay behind settings')
      assert(await loc(i === 0 ? '#moreDialog [data-key=Power]' : '#applyTune').isDisabled())
      assert.equal(await loc('#display').evaluate(c => c.width), 320, 'reconnect cleared the last picture')
    } finally { await page.evaluate(() => window.resumeConfig()) }
    await wait(() => document.querySelector('body.live.immersive:not(.recovering) #display:not(.turned)')?.width === 160)
    assert(await loc(sheet).isVisible())
    if (i === 0) assert(await loc('#moreDialog [data-key=Power]').isEnabled())
    else {
      assert(await loc('#tune [name=quality][value=detail]').isChecked())
      assert(await loc('#applyTune').isEnabled())
      assert.match(await loc('#tuneLive').textContent(), /160 × 320.*1600 px/)
      assert.equal(await loc('#connect [name=quality]:checked').inputValue(), 'balanced')
    }
    await tap(sheet + ' .close')
    assert(await loc('#fps').isVisible(), 'open controls lost on a foreground reconnect')
    assert.equal(await loc('#mute').getAttribute('title'), mutedTitle)
  }
  const before = await page.evaluate(() => window.analysis.frames)
  await page.waitForTimeout(220)
  assert.equal(await page.evaluate(() => window.analysis.frames), before)
  await click('#mute')
  await page.waitForFunction(n => window.analysis.frames > n+3, before)
  await click('#full')
  await page.setViewportSize({width:852,height:393})
  await page.evaluate(() => {
    for (const [side,px] of Object.entries({top:0,left:59,right:59,bottom:21})) {
      document.body.style.setProperty('--'+side, px+'px')
    }
  })
  await wait(() => document.querySelector('#display').classList.contains('turned'))
  for (const button of await loc('#tools button, #mute, #fps').all()) {
    assert(await button.evaluate(el => {
      const r = el.getBoundingClientRect()
      return r.left >= 59 && r.right <= innerWidth-59 && r.bottom <= innerHeight-21 &&
        r.width >= 44 && r.height >= 44 && el.contains(document.elementFromPoint(r.left+r.width/2,r.top+r.height/2))
    }), 'landscape control is clipped or covered')
  }
  await tap('#moreButton')
  await tap('#moreDialog .close')
  await click('#disconnect')
  await loc('#connect').waitFor()
  await wait(() => document.getElementById('display').width === 1 && document.getElementById('display').height === 1)
  await page.reload()
  assert(await loc('#token').isVisible())
  assert(!await loc('#remember').isChecked())
  assert(await loc('[name=side][value=left]').isChecked())
  assert(await loc('#turn').isChecked())
  assert.equal(await loc('#connect [name=quality]:checked').inputValue(), 'balanced')
  assert.equal(await loc('#connect [name=fps]:checked').inputValue(), '120')
  assert.equal(await loc('#codec').inputValue(), codec)
  assert(await loc('#startFull').isChecked())
  assert.equal(await loc('#token').inputValue(), '')
  assert(!(await loc('#audio').isChecked()))
  assert.equal(await loc('#text').inputValue(), '')
  assert(!(await loc('#token').inputValue()), 'access key field was not cleared')
  assert.equal(read('events').split('start ').length-1,checkRestore ? 5 : 4)
  assert.equal(read('events').match(/start \w+ 120 true 1600 6000000/g).length,3)
  assert.deepEqual(errors,[])
  console.log(engine, codec, language, relay ? 'relay' : 'direct', 'auth, audio, gestures, reach, paste, health, live quality, stalled surface, rotation, reconnect and disconnect passed')
}
