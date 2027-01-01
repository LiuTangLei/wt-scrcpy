// Chrome's virtual platform authenticator exercises WebAuthn PRF. No
// credentials, device verification or settings on the host machine are used.
import assert from 'node:assert/strict'
import {run, colors} from './fixture.mjs'

await run(colors, async ({page,origin,read,token,errors}) => {
  const cdp = await page.context().newCDPSession(page)
  await cdp.send('WebAuthn.enable')
  const {authenticatorId} = await cdp.send('WebAuthn.addVirtualAuthenticator', {options:{
    protocol:'ctap2', ctap2Version:'ctap2_1', transport:'internal',
    hasResidentKey:true, hasUserVerification:true, isUserVerified:true, automaticPresenceSimulation:true, hasPrf:true,
  }})
  const load = async () => {
    await page.goto(origin+'/?lang=en')
    await page.locator('#submit:enabled').waitFor()
  }
  const connected = async () => {
    await page.waitForFunction(() => !document.querySelector('#workspace').hidden || !document.querySelector('#error').hidden)
    assert(await page.isHidden('#error'), await page.textContent('#error'))
    assert.equal(await page.inputValue('#token'),'')
  }
  await load()
  await page.selectOption('#codec','h264')
  await page.uncheck('#startFull')
  await page.fill('#token',token)
  await page.tap('#submit')
  await connected()
  const storage = 'wt-scrcpy.unlock'
  assert.equal(await page.evaluate(key => localStorage.getItem(key),storage),null)
  await page.tap('#moreButton')
  await page.tap('#passkeySettings')
  // Exercise authenticators that report support at creation and first
  // return PRF bytes on the next assertion.
  await page.evaluate(() => {
    const original = PublicKeyCredential.prototype.getClientExtensionResults
    PublicKeyCredential.prototype.getClientExtensionResults = function() {
      PublicKeyCredential.prototype.getClientExtensionResults = original
      const extensions = original.call(this)
      delete extensions.prf.results
      return extensions
    }
  })
  await page.tap('#passkeyAction')
  await page.waitForFunction(() => !document.querySelector('#passkeyDialog').open || !document.querySelector('#passkeyAction').disabled)
  assert.equal(await page.textContent('#passkeyAction'),'Verify and save')
  await page.tap('#passkeyAction')
  await page.locator('#passkeyDialog').waitFor({state:'hidden'})
  assert.equal(await page.evaluate(() => localStorage.getItem('wt-scrcpy.remember')), 'off')
  const record = await page.evaluate(key => localStorage.getItem(key),storage)
  assert(record && !record.includes(token) && !record.includes(btoa(token)))
  const {credentials} = await cdp.send('WebAuthn.getCredentials',{authenticatorId})
  assert.equal(credentials.length,1)
  assert.equal(credentials[0].rpId,'localhost')
  await page.tap('#disconnect')
  await load()
  await page.locator('#quickKey').waitFor()
  assert(await page.isHidden('#token'))
  await page.tap('#switchKey')
  await page.locator('#token').waitFor()
  await page.fill('#token','discard')
  await page.tap('#switchKey')
  assert.equal(await page.inputValue('#token'),'')
  await cdp.send('WebAuthn.setAutomaticPresenceSimulation',{authenticatorId,enabled:false})
  await page.tap('#submit')
  await page.tap('#cancel')
  await cdp.send('WebAuthn.setAutomaticPresenceSimulation',{authenticatorId,enabled:true})
  await page.check('#audio')
  await page.check('#startFull')
  // Model a slow system prompt without sleeping for Chrome's activation
  // timeout. The next tap must reach Android once and complete fullscreen.
  await page.evaluate(() => Object.defineProperty(navigator,'userActivation',
    {configurable:true, value:{isActive:false}}))
  await page.tap('#submit')
  await connected()
  await page.waitForFunction(() => window.analysis.matches > 0)
  assert(await page.evaluate(() => !document.fullscreenElement && document.body.classList.contains('immersive')))
  await page.evaluate(() => delete navigator.userActivation)
  await page.tap('#display')
  await page.waitForFunction(() => Boolean(document.fullscreenElement))
  await page.tap('#grip')
  await page.tap('#full')
  await page.tap('#disconnect')
  assert.equal(read('events').split('touch 0 ').length - 1,1)
  assert(!await page.evaluate(secret => JSON.stringify(localStorage).includes(secret),token))
  // A corrupted local copy must fail before reaching the phone.
  await page.evaluate(key => {
    const saved = JSON.parse(localStorage.getItem(key))
    saved.iv = btoa(String.fromCharCode(atob(saved.iv).charCodeAt(0) ^ 1) + atob(saved.iv).slice(1))
    localStorage.setItem(key,JSON.stringify(saved))
  },storage)
  await page.tap('#submit')
  await page.locator('#error').waitFor()
  assert.match(await page.textContent('#error'), /unlock/)
  assert.equal(read('events').split('\n').filter(x => x.startsWith('start ')).length,2)
  await page.tap('#quickKey')
  await page.tap('#passkeyAction')
  await page.locator('#token').waitFor()
  assert.equal(await page.evaluate(key => localStorage.getItem(key),storage),null)
  assert(await page.isHidden('#quickKey'))
  assert.deepEqual(errors,[])
  console.log('Local encrypted key, cancel, unlock with audio, corrupt record and removal passed')
},{localhost:true})
