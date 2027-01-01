import assert from 'node:assert/strict'
import {existsSync} from 'node:fs'
import {join} from 'node:path'
import {run, colors} from './fixture.mjs'

await run(colors, async ({page, origin, dir, read, launcher, errors}) => {
  let terminal = ''
  launcher.stderr.on('data', b => { terminal += b })
  const waitFor = async text => {
    for (let n = 0; n < 100 && !terminal.includes(text); n++) await page.waitForTimeout(30)
    assert(terminal.includes(text), 'Expected confirmation in terminal')
    terminal = ''
  }
  await page.goto(origin+'/?lang=en')
  assert.equal(read('opened'),origin)
  await page.uncheck('#startFull')
  await page.selectOption('#codec','h264')
  assert(await page.isHidden('#token'))
  assert(await page.isHidden('#rememberRow'))
  const request = async () => {
    await page.tap('#submit')
    const code = await page.locator('#desktopHint.compare').textContent()
    assert.match(code,/^\d{3} \d{3}$/)
    await waitFor('[ '+code+' ]')
  }
  await request()
  await page.tap('#cancel')
  await waitFor('Not approved')
  await request()
  launcher.stdin.write('N\n')
  await page.locator('#error').waitFor()
  await waitFor('Not approved')
  await request()
  const other = await page.context().newPage()
  await other.goto(origin+'/?lang=en')
  await other.tap('#submit')
  await other.locator('#error').waitFor()
  assert.match(await other.textContent('#error'), /in progress/)
  await other.close()
  assert(!existsSync(join(dir, 'events')), 'capture started before approval')
  launcher.stdin.write('\n')
  await waitFor('Approved')
  await page.locator('#display').waitFor()
  // A busy window may dequeue input after the media worker has already
  // painted a different target. Age the real UI events before dispatch.
  const display = page.locator('#display')
  await display.focus()
  await display.evaluate(canvas => {
    for (const name of ['pointerdown','pointerup','keydown','wheel']) {
      canvas.addEventListener(name, e => {
        Object.defineProperty(e, 'timeStamp', {value:e.timeStamp-1200})
      }, {capture:true,once:true})
    }
  })
  await display.tap()
  await page.keyboard.press('ArrowRight')
  await display.hover()
  await page.mouse.wheel(0,120)
  await page.waitForTimeout(150)
  assert.doesNotMatch(read('events'), /^(touch|key|scroll) /m)
  await page.mouse.down()
  await page.waitForTimeout(100)
  assert.match(read('events'), /touch 0 1/)
  await page.evaluate(() => {
    const end = performance.now()+900
    while (performance.now() < end) { /* only the worker can still run */ }
  })
  assert.match(read('events'), /touch 3 0/, 'the worker renewed a held finger without a responsive page')
  await page.mouse.up()
  await display.tap()
  await page.keyboard.press('k')
  await page.mouse.wheel(0,120)
  await page.waitForTimeout(220)
  assert.equal(read('events').split('touch 1 0').length,2)
  assert.match(read('events'), /^text 1$/m)
  assert.match(read('events'), /^scroll /m)
  await page.tap('#disconnect')
  await page.locator('#submit:enabled').waitFor()
  assert.equal(await page.evaluate(() => localStorage.getItem('wt-scrcpy.remember')), null)
  await request()
  await page.tap('#cancel')
  assert.equal(read('events').split('\n').filter(s=>s.startsWith('start ')).length,1)
  assert.deepEqual(errors,[])
  console.log('Desktop approval, cancellation, competing tabs, input expiry and disconnect passed')
}, {desktop:true})
