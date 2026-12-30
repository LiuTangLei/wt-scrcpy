import assert from 'node:assert/strict'
import { existsSync, rmSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { run } from './fixture.mjs'

function generateColors({generate, encoder, format}) {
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
  for (const [w,h] of [[160,320], [320,160]]) {
    for (const color of ['blue', 'green']) {
      generate('-i', 'color=c=' + (color === 'green' ? 'lime' : 'blue') + ':size=' + w + 'x' + h,
        '-frames:v', '1', '-c:v', encoder, '-bf', '0', '-pix_fmt', 'yuv420p', '-threads', '2',
        '-f', format, w + '-' + color)
    }
  }
}

await run(generateColors, async ({page, origin, language, engine, codec, relay, dir, read, token, errors}) => {
  const checkRestore = codec === 'h264' && engine === 'chromium'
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
    secure: isSecureContext, transport: Boolean(window.WebTransport),
    datagrams: typeof globalThis.WebTransportDatagramDuplexStream?.prototype.createWritable === 'function',
    decoder: Boolean(window.VideoDecoder), offscreen: Boolean(HTMLCanvasElement.prototype.transferControlToOffscreen),
  }))
  assert.deepEqual(capabilities, {secure:true, transport:true, datagrams:true, decoder:true, offscreen:true})
  const media = page.workers().find(worker => worker.url().endsWith('/transport.js'))
    || await page.waitForEvent('worker', worker => worker.url().endsWith('/transport.js'))
  if (checkRestore) await media.evaluate(() => {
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
    let drawnAt, longestGap = 0
    const draw = OffscreenCanvasRenderingContext2D.prototype.drawImage
    OffscreenCanvasRenderingContext2D.prototype.drawImage = function(frame, ...args) {
      const result = draw.call(this, frame, ...args)
      if (frame instanceof VideoFrame) {
        const now = performance.now()
        if (drawnAt != null) longestGap = Math.max(longestGap, now - drawnAt)
        drawnAt = now
      }
      return result
    }
    MessagePort.prototype.postMessage = function(msg, ...args) {
      if (['stats','target','locked','failed'].includes(msg?.op)) {
        const now = performance.now()
        const state = msg.op === 'stats'
          ? [msg.metrics.received, msg.metrics.decoded, msg.metrics.frames, msg.metrics.repairs, msg.value.rtt]
          : [msg.color ?? msg.value ?? msg.reason]
        log.push([Math.round(now), msg.op, ...state, Math.round(now - drawnAt), Math.round(longestGap)])
        if (msg.op === 'stats') longestGap = 0
        if (log.length > 18) log.shift()
      }
      return post.call(this, msg, ...args)
    }
  })
  const loc = query => page.locator(query)
  const click = query => loc(query).click()
  const tap = query => loc(query).tap()
  const showControls = async () => {
    if (!(await loc('#tools').isVisible())) await tap('#grip')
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
  const wait = fn => page.waitForFunction(fn)
  const color = i => page.waitForFunction(channel => {
    const c = document.querySelector('#display')
    const ctx = document.createElement('canvas').getContext('2d')
    ctx.drawImage(c,c.width / 2,c.height / 2,1,1,0,0,1,1)
    const rgba = ctx.getImageData(0,0,1,1).data
    return rgba[channel] > 185 && rgba[3-channel] < 80
  },i)
  assert.equal(await loc('html').getAttribute('lang'), language === 'en' ? 'en' : 'zh-CN')
  const manifest = await page.evaluate(async () => (await fetch(document.querySelector('link[rel=manifest]').href)).json())
  assert.equal(manifest.start_url, '/?lang=' + language)
  assert.equal(manifest.display, 'standalone')
  assert.equal(await loc('#connect input[name=fps]:checked').inputValue(), '0')
  assert(await loc('#startFull').isChecked())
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
  assert.match(await loc('#handshake').textContent(), /^\d+ ms$/)
  assert.equal(await loc('#checkRoute').textContent(), relay
    ? language === 'zh' ? '中继配置' : 'Relay config'
    : language === 'zh' ? '网关配置' : 'Gateway config')
  await tap('#guideDialog .close')
  assert(!existsSync(join(dir, 'events')))
  await loc('#token').fill('intentionally-wrong')
  await click('#submit')
  await loc('#error').waitFor()
  assert.match(await loc('#error').textContent(), language === 'en' ? /Incorrect access key/ : /连接密钥不正确/)
  await wait(() => !document.fullscreenElement)
  assert(!existsSync(join(dir, 'events')))
  await loc('#token').fill(token)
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
  await wait(() => window.analysis.matches >= 8)
  // Exercise a standalone window with insets even on headless desktop runners.
  await page.evaluate(() => {
    document.body.style.setProperty('--top','59px')
    document.body.style.setProperty('--bottom','34px')
  })
  await wait(() => {
    const r = document.querySelector('#display').getBoundingClientRect()
    return r.top >= 58.9 && r.bottom <= innerHeight - 33.9
  })
  const box = await loc('#display').boundingBox()
  await page.mouse.move(box.x+box.width/2,box.y+box.height/2)
  await page.mouse.down()
  await color(1)
  // Lose the one datagram for the new position. A held finger should
  // arrive before pointerup, with the same sequence and expiry.
  await media.evaluate(() => {
    const writer = WritableStreamDefaultWriter.prototype
    const write = writer.write
    self.moveSamples = []
    writer.write = function(chunk) {
      if (chunk.byteLength === 24 && chunk[0] === 0) {
        self.moveSamples.push([...chunk])
        if (self.moveSamples.length === 1) return Promise.resolve()
        writer.write = write
      }
      return write.call(this, chunk)
    }
  })
  await page.mouse.move(box.x+box.width*.75,box.y+box.height/2)
  for (let i=0; i<50 && !read('events').includes('touch 2 1'); i++) await page.waitForTimeout(10)
  assert.match(read('events'), /touch 2 1 (119|120) (159|160) 160 320/)
  const [lost, copy] = await media.evaluate(() => self.moveSamples)
  assert(lost)
  assert.deepEqual(copy, lost)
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
  const startGrip = await loc('#grip').boundingBox()
  await page.mouse.move(startGrip.x + 14, startGrip.y + 20)
  await page.mouse.down()
  await loc('#restoreSize').waitFor()
  await page.mouse.up()
  const reach = await loc('#display').boundingBox()
  assert(reach.height < box.height * .7 && reach.x > box.x && reach.y > box.y)
  await page.mouse.move(reach.x + reach.width * .5, reach.y + reach.height * .5)
  await page.mouse.down()
  await color(1)
  await page.mouse.up()
  await color(2)
  assert.match(read('events'), /touch 0 1 (79|80) (159|160) 160 320/)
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
    const beforeReturn = read('events').split('touch 0').length
    await visibility(false)
    await page.touchscreen.tap(165, 262)
    await loc('#recovery').waitFor()
    assert.equal(read('events').split('touch 0').length, beforeReturn)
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
    const heard = await page.evaluate(() => window.analysis.matches)
    await page.waitForFunction(n => window.analysis.matches >= n + 15, heard)
    assert.equal(await outputs(), paused)
    const syncs = () => read('events').split('sync ').length
    const priorSyncs = syncs()
    await visibility(false)
    for (let i=0; i<80 && await outputs() === paused; i++) await page.waitForTimeout(15)
    assert(await outputs() > paused && syncs() > priorSyncs)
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
    await showControls()
  }
  for (const button of await loc('#tools button').all()) {
    const rect = await button.boundingBox()
    assert(rect.width >= 44 && rect.height >= 44)
    assert(rect.x >= 0 && rect.x + rect.width <= 390)
  }
  assert.deepEqual(read('events').match(/key \d+/g), ['key 4', 'key 3', 'key 187'])
  // The viewport can change while Android keeps the same frame size.
  // Do not reinterpret a held portrait contact in landscape coordinates.
  const logStart = read('events').length
  await page.mouse.move(box.x+box.width*.34,box.y+box.height*.42)
  await page.mouse.down()
  await color(1)
  await page.setViewportSize({width:844,height:390})
  await wait(() => document.querySelector('#workspace.side-controls'))
  await color(2)
  await page.mouse.up()
  const resized = read('events').slice(logStart)
  assert.match(resized, /touch 0 1 [^\n]+\ntouch 3 0 /)
  assert.doesNotMatch(resized,/touch [12] /)
  await showControls()
  const portrait = await loc('#display').boundingBox()
  const keys = await loc('#tools').boundingBox()
  const info = await loc('#stats').boundingBox()
  assert(keys.x > portrait.x + portrait.width && info.x + info.width < portrait.x)
  assert(keys.x + keys.width <= 844 && keys.y >= 0 && keys.y + keys.height <= 390)
  await page.setViewportSize({width:390,height:844})
  await wait(() => !document.querySelector('#workspace.side-controls'))
  await showControls()
  await click('#fps')
  const route = relay ? ['云端中继', 'Cloud relay'] : ['直连网关', 'Direct']
  assert.equal(await loc('#route').textContent(), route[language === 'zh' ? 0 : 1])
  assert.equal(await loc('#infoDialog dd[data-relay]:visible').count(), relay ? 2 : 0)
  if (relay) {
    await wait(() => ['browserRtt', 'deviceRtt'].every(id => /^\d+ ms$/.test(document.getElementById(id).textContent)))
  }
  assert.equal(await loc('#codecBadge').textContent(), {av1:'AV1',h264:'H.264',h265:'H.265'}[codec])
  assert((await loc('#soundInfo').textContent()).includes('AAC'))
  const tabBar = () => loc('.info-switch').boundingBox()
  const tabs = await tabBar()
  await tap('#motionTab')
  await wait(() => Number(document.querySelector('#sourceFps').textContent) > 0)
  assert(Number(await loc('#drawFps').textContent()) > 0)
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
      console.error('Time, event, values, draw age and largest gap in ms. Stats show received, decoded, drawn, repairs and RTT.')
      console.error(JSON.stringify(await media.evaluate(() => self.streamLog)))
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
  await tap('#paste')
  assert.equal(await loc('#text').inputValue(), '')
  assert(await loc('#text').evaluate(el => document.activeElement === el))
  await tap('#composer [data-key=Enter]')
  await tap('#composer [data-key=Backspace]')
  await loc('#text').fill('unsent draft')
  await tap('#done')
  assert.equal(await loc('#text').inputValue(), '')
  await showControls()
  await tap('#moreButton')
  await tap('[data-key=VolumeDown]')
  await tap('[data-key=VolumeUp]')
  await tap('[name=side][value=left]')
  await tap('[name=fit][value=edge]')
  await tap('#turn')
  await tap('#moreDialog .close')
  await wait(() => document.querySelector('#display').getBoundingClientRect().width >= innerWidth - .1)
  assert((await loc('#grip').boundingBox()).x < 5)
  await dragHandle(69, 0)
  await showControls()
  assert(read('events').includes('paste ' + Buffer.from(draft).toString('hex')))
  assert.equal(read('events').match(/paste /g).length, 1)
  assert.deepEqual(read('events').match(/key \d+/g)?.slice(3), ['key 66','key 67','key 25','key 24','key 4'])
  assert.deepEqual(await page.evaluate(() => Object.keys(localStorage)), ['wt-scrcpy.view'])
  const prefs = JSON.parse(await page.evaluate(() => localStorage.getItem('wt-scrcpy.view')))
  assert.deepEqual(Object.keys(prefs).sort(), ['codec','fit','fps','quality','side','startFull','turn','y'])
  assert.equal(prefs.codec, codec)
  assert.equal(prefs.quality, 'fast')
  assert.equal(prefs.fps, 0)
  assert.equal(prefs.startFull, true)
  assert.equal(prefs.side, 'left')
  assert.equal(prefs.fit, 'edge')
  assert.equal(prefs.turn, true)
  await tap('#moreButton')
  await tap('#tuneButton')
  assert(await loc('#applyTune').isDisabled())
  assert.match(await loc('#tuneLive').textContent(), /(?:160 × 320|320 × 160).*1024 px/)
  await tap('#tune [name=quality][value=detail]')
  // The selection is still a draft. This line describes the active stream.
  assert.match(await loc('#tuneLive').textContent(), /1024 px/)
  // This assertion exercises an immediate, healthy-link upgrade. A rate
  // cut during the earlier video stalls deliberately survives a preset
  // change (TestPresetRespectsPressure). Wait for actual encoder recovery.
  const fastRate = Number(read('events').match(/^start \w+ \d+ true 1024 (\d+)$/m)[1])
  const currentRate = () => Number([...read('events').matchAll(/^limits (\d+) \d+$/gm)].at(-1)?.[1] ?? fastRate)
  const recoveryDeadline = Date.now() + 20000
  while (currentRate() < fastRate && Date.now() < recoveryDeadline) await page.waitForTimeout(100)
  assert.equal(currentRate(), fastRate, 'encoder did not recover to the fast preset')
  await tap('#applyTune')
  await showControls()
  await tap('#fps')
  await tap('#motionTab')
  try {
    await wait(() => document.querySelector('#changeReason').textContent ===
      (document.documentElement.lang.startsWith('zh') ? '手动调整画质' : 'Manual preset'))
    assert(await loc('#changeReason').isVisible())
    assert.equal(await loc('#motionEdges').textContent(), '2160 / 320 px')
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
  assert.match(read('events'), /limits (12000000|18000000) 2160/)
  assert.equal(read('events').split('start ').length - 1, 1)
  await tap('#tuneButton')
  assert.match(await loc('#tuneLive').textContent(), /2160 px/)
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
    assert(Math.abs(b.width * 2 - b.height) < 1)
    await page.touchscreen.tap(b.x+b.width*.25, b.y+b.height*.75)
    // The idle screen is already blue. Wait for this tap to reach the
    // remote fixture before forcing a transport failure on its next read.
    const taps = () => read('events').match(/touch 0 1 (239|240) (119|120) 320 160\ntouch 1 0 (239|240) (119|120) 320 160/g) || []
    const deadline = Date.now() + 2000
    while (taps().length < i+1 && Date.now() < deadline) await page.waitForTimeout(20)
    assert.equal(taps().length, i+1)
    await color(2)
    writeFileSync(join(dir,'drop'), '')
    await loc('#stopRetry').waitFor()
    assert(await loc('body.live.immersive #viewport[inert]').count())
    assert(!(await loc('#pairing').isVisible()))
    await wait(() => document.querySelector('body.live.immersive:not(.recovering) #display:not(.turned)')?.width === 160)
    await showControls()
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
})
