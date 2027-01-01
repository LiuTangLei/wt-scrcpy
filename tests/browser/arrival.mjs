// Start the browser first. A verified operator may wait for the phone,
// but cancelling or deliberately stopping a host must end the consent.
import assert from 'node:assert/strict'
import {once} from 'node:events'
import {run, colors, observeStream} from './fixture.mjs'

await run(colors, async ({page,origin,read,token,startDevice,errors}) => {
  let lookups = 0
  page.on('request', r => { if (r.url() === origin+'/config') lookups++ })
  await page.goto(origin+'/?lang=en')
  await page.locator('#loadAccess').waitFor()
  await page.uncheck('#remember')
  await page.selectOption('#codec','h264')
  const wait = async () => {
    await page.fill('#token', token)
    await page.press('#token','Enter')
    await page.waitForFunction(() => document.querySelector('#submit').textContent.includes('Waiting for the phone')
      || !document.querySelector('#error').hidden)
    assert(await page.isHidden('#error'), await page.textContent('#error'))
    assert.equal(await page.inputValue('#token'),'')
    assert(await page.isVisible('#cancel'))
  }
  await wait()
  assert.equal(lookups,1,'repeated the prepared endpoint request')
  await page.tap('#cancel')
  assert(!await page.isVisible('#cancel'))
  const phone = await startDevice()
  await page.waitForTimeout(500)
  assert(!await page.isVisible('#display'))
  const stop = async child => {
    const finished = once(child,'exit')
    child.kill('SIGTERM')
    await finished
  }
  await stop(phone)
  console.log('Idle host stopped')

  await wait()
  // The ready probe precedes the first picture. Hold both video lanes
  // beyond the foreground timeout while WebCodecs checks the first stream.
  const worker = await observeStream(page)
  await worker.evaluate(() => {
    const check = VideoDecoder.isConfigSupported.bind(VideoDecoder)
    let ready
    VideoDecoder.isConfigSupported = async config => {
      if (config.codedHeight === 320) {
        ready ??= new Promise(resolve => setTimeout(resolve, 3300))
        await ready
        self.checkedFirstPicture = true
      }
      return check(config)
    }
  })
  // Exceed the former relay wait window.
  await page.waitForTimeout(2700)
  const next = await startDevice()
  await page.locator('body.live #display, #error:not([hidden])').first().waitFor()
  assert(await page.isHidden('#error'), await page.textContent('#error'))
  assert(await worker.evaluate(() => self.checkedFirstPicture), 'first decoder was not held')
  assert.equal(read('events').split('start ').length-1,1)
  await stop(next)
  console.log('Active host stopped')
  await page.locator('#error').waitFor()
  assert.match(await page.textContent('#error'), /stopped on the device/)
  const idle = await startDevice()
  await page.waitForTimeout(600)
  assert(!await page.isVisible('#display'))
  assert.equal(read('events').split('start ').length-1,1)
  // A dead NAT path can outlive its process. Simulate losing power on
  // the idle test host without sending a QUIC close. A new explicit
  // connection must discover its replacement on the same relay.
  const gone = once(idle,'exit')
  idle.kill('SIGKILL')
  await gone
  await wait()
  await startDevice()
  await page.locator('#display').waitFor()
  assert.equal(read('events').split('start ').length-1,2)
  assert.deepEqual(errors,[])
}, {manualDevice:true})
