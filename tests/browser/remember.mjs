// Use the fixture's HTTPS origin, real WebTransport and synthetic device.
// Only a successful first frame may enable automatic connection.
import assert from 'node:assert/strict'
import {randomBytes} from 'node:crypto'
import {writeFileSync} from 'node:fs'
import {join} from 'node:path'
import {run, colors} from './fixture.mjs'

await run(colors, async ({page, origin, engine, read, token, errors, dir, restartRelay}) => {
  assert(restartRelay, 'Run with ROUTE=proxy')
  const copy = () => page.evaluate(() => localStorage.getItem('wt-scrcpy.remember'))
  const starts = () => read('events').split('start ').length - 1
  const more = async () => {
    if (!await page.isVisible('#moreButton')) await page.tap('#grip')
    await page.tap('#moreButton')
  }
  const connected = async () => {
    await page.locator('body.live #display, #error:not([hidden])').first().waitFor()
    assert(await page.isHidden('#error'), await page.textContent('#error'))
    assert.equal(await page.inputValue('#token'), '')
  }
  const connect = async key => {
    await page.fill('#token',key)
    await page.tap('#submit')
    await connected()
    await page.waitForFunction(() => !document.querySelector('#forgetLive').hidden)
    const record = await copy()
    assert(record && !record.includes(key) && !record.includes(btoa(key)))
    assert.deepEqual(Object.keys(JSON.parse(record)).sort(), ['iv','sealed'])
    assert(await page.evaluate(secret => !JSON.stringify(localStorage).includes(secret) &&
      !location.href.includes(secret) && !document.body.innerText.includes(secret), key))
  }
  // Simulate an iPhone Home Screen launch while keeping the real browser
  // decoder, worker canvas and storage. Native system overlays need iOS.
  await page.addInitScript(() => {
    Object.defineProperty(navigator, 'standalone', {value:true})
    Object.defineProperty(navigator, 'userAgent', {value:'iPhone ' + navigator.userAgent})
  })
  await page.goto(origin + '/?lang=en')
  await page.locator('#submit:enabled').waitFor()
  assert(await page.isChecked('#remember'))
  assert.equal(await page.getAttribute('meta[name=apple-mobile-web-app-capable]', 'content'), 'yes')
  assert.equal(await page.getAttribute('meta[name=apple-mobile-web-app-status-bar-style]', 'content'), 'black-translucent')
  assert.match(await page.getAttribute('meta[name=viewport]', 'content'), /viewport-fit=cover/)
  await page.selectOption('#codec','h264')
  await page.fill('#token','intentionally-wrong-browser-access-key')
  await page.tap('#submit')
  await page.locator('#error').waitFor()
  assert.equal(await copy(), null)

  await connect(token)
  await page.waitForFunction(() => {
    const tint = getComputedStyle(document.body).backgroundColor.match(/\d+/g)
    return document.body.matches('.ios-home.immersive.edge-fit') && tint?.[2] > 190 && tint[0] < 50
  })
  await more()
  await page.tap('#endFull')
  await page.locator('#forgetKey').waitFor()
  assert(await page.isHidden('#token'))
  assert(await page.evaluate(() => !document.documentElement.style.getPropertyValue('--screen-color')))
  assert.equal(starts(), 1)
  // Reopening in the same browser should connect without a gesture.
  await page.reload()
  await connected()
  assert.equal(starts(), 2)
  // On a first visit and a remembered launch, check the actual capture
  // request as well as the full-screen layout below.
  const launches = read('events').split('\n').filter(line => line.startsWith('start '))
  for (const line of launches) assert.match(line, /^start h264 (60|120) (true|false) 3200 6000000$/)
  // A different tab has the saved key but cannot retire this page.
  // Refreshing the busy tab may wait. Cancelling must leave the
  // original stream running without another capture request.
  const rival = await page.context().newPage()
  try {
    await rival.goto(origin + '/?lang=en')
    await rival.locator('#error').waitFor()
    assert.match(await rival.innerText('#error'), /Another window/)
    await rival.reload()
    await rival.waitForFunction(() => document.querySelector('#status').textContent === 'Waiting for the previous connection to close')
    await rival.tap('#cancel')
    await rival.locator('#submit:enabled').waitFor()
  } finally {
    await rival.close()
    await page.bringToFront()
  }
  await page.locator('body.live:not(.recovering) #display').waitFor()
  assert.equal(starts(), 2)
  await page.evaluate(() => {
    document.body.style.setProperty('--top','59px')
    document.body.style.setProperty('--bottom','34px')
  })
  const protectedView = top => page.waitForFunction(top => {
    const picture = document.querySelector('#display')
    const rect = picture.getBoundingClientRect()
    const background = document.querySelector('#ambient').getBoundingClientRect()
    const turned = picture.classList.contains('turned')
    const ratio = turned ? rect.height / rect.width : rect.width / rect.height
    return Math.abs(background.width - innerWidth) < 1 && Math.abs(background.height - innerHeight) < 1 &&
      Math.abs(ratio - .5) < .001 && Math.abs(rect.top - top) < 1 && rect.bottom <= innerHeight - 35.9
  }, top)
  assert(await page.isChecked('[name=screen][value=edge]'))
  const full = await page.locator('#display').boundingBox()
  assert(Math.abs(full.y) < 1 && Math.abs(full.width - 390) < 1 && Math.abs(full.height - 780) < 1)
  // A Home Screen app can report the full display for viewport units while
  // only the area below the iOS status bar is visible.
  await page.evaluate(() => {
    Object.defineProperty(visualViewport, 'height', {value:733, configurable:true})
    visualViewport.dispatchEvent(new Event('resize'))
  })
  await page.waitForFunction(() => {
    const rect = document.querySelector('#display').getBoundingClientRect()
    return Math.abs(rect.bottom - 733) < 1 && Math.abs(2 * rect.width - rect.height) < 1
  })
  if (!await page.isVisible('#moreButton')) await page.tap('#grip')
  assert(await page.locator('#tools').evaluate(el => el.getBoundingClientRect().bottom <= 733 - 34))
  // A nonzero cutout inset can coexist with a shorter visible viewport.
  // Reopening the app can change that height without a window resize.
  await page.evaluate(() => {
    document.documentElement.style.setProperty('--top','59px')
    Object.defineProperty(visualViewport, 'height', {value:701, configurable:true})
    document.dispatchEvent(new Event('visibilitychange'))
  })
  await page.waitForFunction(() => {
    const rect = document.querySelector('#display').getBoundingClientRect()
    const tools = document.querySelector('#tools').getBoundingClientRect()
    return Math.abs(rect.top) < 1 && Math.abs(rect.bottom - 701) < 1 &&
      Math.abs(2 * rect.width - rect.height) < 1 && tools.height > 0 && tools.bottom <= 701 - 34
  })
  await page.tap('#grip')
  await page.waitForFunction(() => !document.body.classList.contains('controls-open'))
  // Hit the Android Home key area before letting the viewport grow again.
  await page.touchscreen.tap(195, 689)
  await page.evaluate(() => {
    delete visualViewport.height
    window.dispatchEvent(new Event('pageshow'))
  })
  await page.waitForFunction(() => Math.abs(document.querySelector('#display').getBoundingClientRect().height - 780) < 1)
  await page.evaluate(() => {
    document.documentElement.style.removeProperty('--top')
    visualViewport.dispatchEvent(new Event('resize'))
  })
  await more()
  await page.tap('[name=screen][value=safe]')
  await page.tap('#moreDialog .close')
  await protectedView(59)
  const r = await page.locator('#display').boundingBox()
  assert(Math.abs(r.y - 59) < 1 && Math.abs(r.height - 749) < 1)
  await page.touchscreen.tap(r.x + r.width * .02, r.y + r.height * .98)
  await more()
  await page.tap('#turn')
  await page.tap('#moreDialog .close')
  await page.evaluate(() => {
    document.body.style.setProperty('--top','0px')
    document.body.style.setProperty('--bottom','0px')
    document.body.style.setProperty('--left','59px')
    document.body.style.setProperty('--right','59px')
  })
  await page.setViewportSize({width:844,height:390})
  await page.waitForFunction(() => document.querySelector('#display').classList.contains('turned'))
  await protectedView(0)
  assert.match(read('events'), /touch 0 1 80 31[45] 160 320/)
  assert.match(read('events'), /touch 0 1 [23] 31[34] 160 320/)
  await more()
  await page.tap('#forgetLive')
  assert(await page.isVisible('#display'))
  assert.equal(await copy(), 'off')
  await more()
  await page.tap('#endFull')
  // Reload as soon as the picture is gone. The old worker may still
  // be waiting for the gateway to finish releasing the device.
  await page.locator('#display').waitFor({state:'hidden'})
  await page.setViewportSize({width:390,height:844})
  await page.reload()
  await page.locator('#token').waitFor()
  assert(!await page.isChecked('#remember'))
  await page.check('#remember')
  await connect(token)
  await more()
  await page.tap('#endFull')
  await page.locator('#forgetKey').waitFor()

  // Rotate only this fixture's browser key. An invalid saved key must
  // return to manual entry without retrying or saving it again.
  const next = randomBytes(32).toString('base64url')
  const file = 'relay/browser.wt-browser'
  writeFileSync(join(dir,file), read(file).replace(token, next))
  await restartRelay()
  await page.reload()
  await page.locator('#error').waitFor()
  assert.match(await page.innerText('#error'), /Incorrect access key/)
  assert.equal(await copy(), null)
  assert(await page.isVisible('#token'))
  assert.equal(starts(), 3)
  await connect(next)
  await more()
  await page.tap('#endFull')
  await page.tap('#forgetKey')
  assert(await page.isVisible('#token'))
  assert.equal(await copy(), 'off')
  assert.deepEqual(errors, [])
  console.log(engine, 'automatic return, full screen, rotation, both forget actions and key replacement passed')
})
