// A listed encoder can fail before its codec tag, while dequeuing the
// first picture, or when WebCodecs sees the actual stream configuration.
import assert from 'node:assert/strict'
import { writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { observeStream, run } from './fixture.mjs'

const first = process.env.BROWSER === 'webkit' ? 'h265' : 'av1'
function pictures({generate}) {
  for (const [name, encoder, format] of [
    ['h264', 'libx264', 'h264'],
    first === 'h265' ? ['h265', 'libx265', 'hevc'] : ['av1', 'libsvtav1', 'obu'],
  ]) {
    generate('-i', 'color=c=blue:size=160x320', '-frames:v', '1', '-c:v', encoder, '-bf', '0',
      '-pix_fmt', 'yuv420p', '-threads', '2', '-f', format, name)
  }
}

await run(pictures, async ({page, origin, read, token, dir, errors, engine, relay}) => {
  await page.goto(origin)
  if (relay) await page.uncheck('#remember')
  const worker = await observeStream(page)
  // Family detection on the page succeeds. Only reject the real configuration
  // of the preferred codec in the decoder worker.
  await worker.evaluate(() => {
    const probe = VideoDecoder.isConfigSupported.bind(VideoDecoder)
    VideoDecoder.isConfigSupported = config => config.codec.startsWith('avc1')
      ? probe(config) : Promise.resolve({supported:false})
  })
  const expected = []
  await page.uncheck('#startFull')
  await page.check('#audio')
  await page.check('#connect [name=fps][value="120"]', {force:true})
  for (const stage of ['manual', 'metadata', 'capture', 'decode']) {
    const manual = stage === 'manual'
    const mode = manual ? first : 'auto'
    // QUIC does not order the bidirectional control stream relative to
    // the independent picture streams. Deliver the rejection of the real
    // codec configuration before the ready message would normally arrive.
    if (stage === 'decode') await worker.evaluate(() => {
      const create = WebTransport.prototype.createBidirectionalStream
      WebTransport.prototype.createBidirectionalStream = async function(...args) {
        const stream = await create.apply(this, args)
        const reader = stream.readable.getReader()
        stream.readable.getReader = () => ({
          async read() {
            const packet = await reader.read()
            if (!packet.done) await new Promise(resolve => setTimeout(resolve, 140))
            return packet
          },
        })
        return stream
      }
    })
    writeFileSync(join(dir, 'startup'), first + ' ' + (manual ? 'metadata' : stage))
    await page.selectOption('#codec', mode)
    await page.fill('#token', token)
    await page.evaluate(() => { window.analysis.matches = 0 })
    await page.tap('#submit')
    expected.push(first + ' 120 true')
    if (manual) {
      await page.locator('#error').waitFor()
      assert.match(await page.innerText('#error'), /视频编码|Video encoding/)
    } else {
      expected.push('h264 120 true')
      await page.locator('body.live #display, #error:not([hidden])').first().waitFor()
      assert(!(await page.isVisible('#error')), await page.textContent('#error'))
      const startup = await worker.evaluate(() => self.stopMonitor().startup)
      assert(startup.firstDrawMs >= startup.preparedMs + startup.transportMs - 1)
      assert.equal(await page.textContent('#liveCodec'), 'H.264')
      assert.equal(await page.textContent('#fpsCap'), '120 FPS')
      await page.waitForFunction(() => window.analysis.matches >= 5)
      await page.tap('#disconnect')
      await page.locator('#connect').waitFor()
      console.log(engine, relay ? 'relay' : 'direct', first, stage, 'to h264, first draw', startup.firstDrawMs, 'ms')
    }
    assert.deepEqual(read('attempts').split('\n'), expected)
    assert.equal(await page.inputValue('#codec'), mode)
    assert.equal(await page.inputValue('#token'), '')
    assert.deepEqual(errors, [])
  }
})
