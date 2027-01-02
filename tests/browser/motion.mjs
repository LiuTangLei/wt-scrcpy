// Loopback throughput check. A repeating sequence of distinct encoded frames
// replaces the phone. It cannot establish display scanout or hardware speed.
import assert from 'node:assert/strict'
import { indexFrames } from './sequence.mjs'
import { readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { run, observeStream } from './fixture.mjs'

const fps = Number(process.env.FPS || 60)
assert([60,120].includes(fps), 'Set FPS to 60 or 120')
const width = 448, height = 992, frameCount = 180

function generateMotion({generate, encoder, format, dir, codec}) {
  const bitrate = fps === 120 ? '13500k' : '10M'
  const options = codec === 'av1'
    ? ['-preset','11','-minrate',bitrate,'-maxrate',bitrate,'-bufsize',bitrate,
      '-svtav1-params','pred-struct=1:lp=2:rc=2']
    : ['-preset','ultrafast','-tune','zerolatency',
      ...(codec === 'h265'
        ? ['-x265-params','repeat-headers=1:aud=1:scenecut=0:bframes=0:pools=3:log-level=error']
        : ['-x264-params','repeat-headers=1:aud=1:scenecut=0:bframes=0'])]
  generate('-i','testsrc2=size=' + width + 'x' + height + ':rate=' + fps,
    '-frames:v',String(frameCount),'-pix_fmt','yuv420p','-an','-c:v',encoder,'-g','30',
    '-b:v',bitrate, ...options, '-f',format,'motion.bin')
  const frames = indexFrames(dir, format, 'motion.bin', frameCount)
  writeFileSync(join(dir,'motion.json'), JSON.stringify({fps,width,height,frames}))
}

const busy = process.env.MAIN_BUSY === '1'
const duration = busy ? 12000 : 30000
const holds = busy ? [[2000,140],[5000,300],[8500,600]] : []

await run(generateMotion, async ({page,origin,language,engine,codec,relay,read,token,errors}) => {
  await page.goto(origin + '/?lang=' + language)
  const worker = await observeStream(page)
  await page.selectOption('#codec',codec)
  await page.check('#audio')
  await page.check('#connect [name=quality][value=detail]', {force:true})
  await page.check('#connect [name=fps][value="' + fps + '"]', {force:true})
  await page.fill('#token',token)
  await page.press('#token','Enter')
  await page.locator('#display').waitFor()
  await page.waitForFunction(() => window.analysis.matches >= 8)
  const tap = selector => page.locator(selector).tap()
  const openMotion = async () => {
    if (!(await page.locator('#tools').isVisible())) await tap('#grip')
    await tap('#fps')
    await tap('#motionTab')
  }
  if (!busy) {
    await openMotion()
    await tap('#measureMotion')
    await page.locator('#motionBadge').waitFor()
    assert.equal(await page.locator('#motionBadge').evaluate(el => getComputedStyle(el).pointerEvents), 'none')
    await tap('#display')
    await page.waitForFunction(() => document.querySelector('#motionBadge b').textContent.endsWith(' s'))
  }
  const epoch = Date.now()+2000
  const timeUTC = new Date(epoch).toISOString()
  await worker.evaluate(s => self.startMonitor(s), {epoch,duration})
  await page.evaluate(({holds,epoch}) => {
    window.actualHolds = []
    for (const [ms,hold] of holds) setTimeout(() => {
      const begin = performance.now()
      while (performance.now()-begin < hold) { /* simulate a busy window */ }
      window.actualHolds.push([Math.round(performance.timeOrigin+begin-epoch), Math.round(performance.now()-begin)])
    },epoch + ms - Date.now())
    setTimeout(() => window.audioBefore = window.analysis.matches,epoch-Date.now())
  }, {holds,epoch})
  await page.waitForTimeout(epoch + duration - Date.now())
  const m = await worker.evaluate(() => self.stopMonitor())
  const [audioMatches, actualHolds] = await page.evaluate(() => [window.analysis.matches-window.audioBefore,window.actualHolds])
  assert.deepEqual(errors,[])
  assert.equal(read('events').split('start ').length - 1, 1, 'unexpected restart')
  const first = m.limits[0], latest = m.limits.at(-1)
  assert(m.frames.length && m.decoded && m.audio.length && audioMatches && latest?.clockUs > first?.clockUs, 'incomplete measurement')
  assert.equal(actualHolds.length, holds.length)
  const [badge, refresh, updateGap] = await page.evaluate(() =>
    ['fpsValue','refreshRate','updateGap'].map(id => document.getElementById(id).textContent))
  assert.equal(badge, '≈' + refresh)
  assert.match(updateGap, /^\d+ \/ \d+ ms$/)
  assert(await page.locator('body.live:not(.recovering)').count())
  if (!busy) {
    // The UI's timer started before our independent observation interval.
    // It must still hold its result while the live samples keep changing.
    const touches = () => read('events').split('touch 0 ').length - 1
    const before = touches()
    await tap('#motionResult')
    assert(await page.locator('#motionPanel').isVisible())
    assert(!(await page.locator('#motionResult').isVisible()))
    assert.equal(touches(), before, 'result tap leaked to Android')
    const samples = page.locator('#motionSwitch')
    await samples.waitFor()
    const measured = Number(await page.locator('#drawFps').textContent())
    await samples.tap()
    assert(!(await page.locator('#runMax').isVisible()))
    await samples.tap()
    const [file] = await Promise.all([page.waitForEvent('download'),tap('#motionSave')])
    const json = readFileSync(await file.path(),'utf8')
    assert(!json.includes(token) && !json.includes(new URL(origin).host))
    assert(!/"(?:audioSignal|signal|lastSignal|lastDecoded)"\s*:/.test(json), 'sound activity in export')
    const {motionTest:report, audioDropped, audioDropReasons} = JSON.parse(json)
    assert(report.cadence.some(p => p.updateP95Ms > 0 && p.updateMaxMs >= p.updateP95Ms))
    assert(Number.isInteger(audioDropReasons.startupOverflow))
    assert.equal(audioDropped, Object.values(audioDropReasons).reduce((sum,n) => sum+n, 0))
    assert.equal(report.audioDropped, report.cadence.reduce((n,v) => n + v.audioDropped, 0))
    assert.equal(report.audioRecovered, report.cadence.reduce((n,v) => n + v.audioRecovered, 0))
    assert(report.durationMs >= 30000 && report.frames > 0 && report.cadence.length >= 2)
    assert(report.sourceWindowMs > 0 && report.source > 0)
    assert.equal(report.drawn, measured)
    assert(report.audioPlayedMs > 0 && report.audioPlayedMs <= report.audioWindowMs)
    assert(report.finalDrawAgeMs >= 0)
    assert.equal(report.audioUnderruns, report.cadence.reduce((n,v) => n + v.audioUnderruns, 0))
    const longest = Math.max(...report.cadence.map(v => v.longestAudioGap?.durationMs ?? 0))
    assert.equal(report.longestAudioGapMs, Math.round(longest))
    assert.equal(await page.locator('#runGaps').textContent(), report.audioUnderruns + ' / ' + report.longestAudioGapMs + ' ms')
    assert.equal(Math.round(report.frames*1000/report.durationMs), measured)
    const pairs = report.cadence.map(p => p.longestFrameGap)
    const index = pairs.findIndex(v => v?.drawMs === report.longestMs)
    assert(index >= 0 && pairs.some(v => v?.receiveMs != null && v.hostMs != null))
    const slider = page.locator('#motionRange')
    assert.equal(await slider.inputValue(), '-1')
    const first = report.cadence[0]
    assert.equal(first.drawnEdge, height)
    await slider.press('ArrowRight')
    assert.equal(await slider.inputValue(), '0')
    assert.equal(await page.locator('#motionEdges').textContent(), (first.longEdge ?? '–') + ' / ' + height + ' px')
    assert.equal(Number(await page.locator('#drawFps').textContent()), first.drawn)
    await slider.press('Home')
    assert.equal(await slider.inputValue(), '-1')
    assert.equal(Number(await page.locator('#drawFps').textContent()), measured)
    await tap('#gapPick')
    assert.equal(await slider.inputValue(), String(index))
    for (const [label,k] of [['hostGap','hostMs'], ['receiveGap','receiveMs'], ['drawGap','drawMs']]) {
      const value = pairs[index][k]
      assert.equal(await page.locator('#' + label).textContent(), value == null ? '–' : value + ' ms')
    }
    const box = await slider.boundingBox()
    const y = box.y + box.height / 2
    await page.mouse.move(box.x + box.width * .2, y)
    await page.mouse.down()
    assert(Number(await slider.inputValue()) < pairs.length * .3)
    await page.mouse.move(box.x + box.width * .8, y)
    assert(Number(await slider.inputValue()) > pairs.length * .7)
    await page.mouse.move(box.x - 8, y)
    await page.mouse.up()
    assert.equal(await slider.inputValue(), '0')
    await slider.press('End')
    assert.equal(await slider.inputValue(), String(pairs.length - 1))
    await tap('#gapPick')
    assert.equal(Number(await page.locator('#drawFps').textContent()), measured)
    assert.deepEqual(errors,[])
  }
  const round = n => Math.round(n*100)/100
  const rate = n => round(n*1000/duration)
  const gaps = m.frames.map(f=>f.gap).sort((a,b) => a-b)
  console.log(JSON.stringify({
    timeUTC, engine, browserVersion:page.context().browser().version(),
    route:relay ? 'relay' : 'direct', source:'synthetic loopback', codec, width, height,
    requestedFps:fps, durationMs:duration, mainThreadHoldsMs:actualHolds, startup:m.startup,
    sourceFps:round((latest.frames-first.frames)*1e6/(latest.clockUs-first.clockUs)),
    decodedFps:rate(m.decoded), drawnFps:rate(m.frames.length), updatedFps:rate(m.updated),
    animationCallbacksPerSecond:rate(m.callbacks), matchingAudioWindows:audioMatches, audioBuffers:m.audio.length,
    longestAudioGapMs:round(Math.max(0,...m.gaps.map(g=>g.gap))), audioUnderruns:m.gaps.length,
    drawGapP95Ms:round(gaps[Math.ceil(gaps.length * .95) - 1]),
    longestDrawGapMs:round(gaps.at(-1)), gapsOver100Ms:gaps.filter(g => g > 100).length, finalDrawAgeMs:round(m.tail),
  }, null, 2))
})
