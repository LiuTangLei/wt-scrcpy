import { exitLabel, localize, t } from './locale.js'
import { names, bitrate, decoderOffers } from './codecs.js'
import { Session, prepareMedia, prepareGateway, probeGateway, networkError } from './client.js'
import { bindInput, sameVideoShape } from './input.js'
import { bindHandle, readView, saveView } from './gestures.js'
import { layoutDisplay, bindComposer, bindDialogs, bindLens } from './view.js'
import { bindAccess } from './access.js'
import { bindInsights } from './insights.js'

localize()

const $ = id => document.getElementById(id)
const body = document.body
const canvas = $('display')
const form = $('connect')
const tune = $('tune')
const token = $('token')
const themes = Array.from(document.querySelectorAll('meta[name="theme-color"]'), meta => [meta, meta.content])
let session, credentials, retryTimer, heldAudio, toastTimer, unlocking, retries = 0
let mediaReady = false, canPlayAudio = false
const picture = {width:1, height:1}
let hasConnected = false, retryPaused = false, hinted = false, restoreControls = false

// Keep the last working video settings across launches. Transient full
// screen exits, sound, text and credentials are not preferences.
const handset = matchMedia('(pointer: coarse) and (max-width: 600px), (pointer: coarse) and (max-height: 510px)').matches
const view = readView(handset)
form.elements.quality.value = view.preset
form.elements.fps.value = String(view.fps)
$('codec').value = view.codec
$('startFull').checked = view.startFull

function rememberVideo() {
  view.preset = form.elements.quality.value
  view.fps = Number(form.elements.fps.value)
  view.codec = $('codec').value
  view.startFull = $('startFull').checked
  saveView(view)
}

function showRates(container) {
  const fps = Number(container.elements.fps.value)
  for (const radio of container.elements.quality) {
    const rate = fps ? bitrate(radio.value, fps) : bitrate(radio.value, 60) + '–' + bitrate(radio.value, 120)
    radio.nextElementSibling.querySelector('small').textContent = rate + ' Mbps'
  }
}
showRates(form)
for (const radio of form.elements.fps) radio.onchange = () => showRates(form)
for (const group of ['.quality', '.frame-rate']) {
  tune.querySelector(group).replaceWith(form.querySelector(group).cloneNode(true))
}
$('tuneCodec').replaceChildren(...[...$('codec').options].map(option => option.cloneNode(true)))
function needsReconnect() {
  return tune.elements.fps.value !== form.elements.fps.value || tune.elements.codec.value !== form.elements.codec.value
}
function showStreamSize() {
  const edge = session?.targetSize
  $('tuneLive').textContent = t('实收 {size} · 长边上限 {edge}')
    .replace('{size}', $('videoDimensions').textContent).replace('{edge}', edge ? edge + ' px' : '–')
}
let tuneRevision = 0
function updateTune() {
  // A new selection or picture lock cancels a pending capability check.
  tuneRevision++
  showRates(tune)
  $('tuneError').hidden = true
  const reconnect = needsReconnect()
  $('applyTune').disabled = !session?.streaming || session.locked || (!reconnect && tune.elements.quality.value === form.elements.quality.value)
  $('applyTune').textContent = t(reconnect ? '应用并重连' : '应用画质')
  $('tuneHint').textContent = t(reconnect ? '画面会短暂停顿，全屏和静音设置保持不变。' :
    session?.fastSoftware && tune.elements.quality.value === 'fast' ? '手机用软件编码时，120 FPS 流畅档会缩小画面。试试 H.264，或选均衡查看小字。' :
    tune.elements.quality.value === 'detail' ? '超清优先使用手机原始分辨率，长边最高 3200 像素。网络吃紧时先降码率，保持帧率上限。' :
    '只换画质，控制和声音保持连接。为优先保证帧率，实际码率和分辨率可能低于所选档位。')
}
tune.onchange = updateTune

function icon(button, id, label) {
  button.querySelector('use').setAttribute('href', '#' + id)
  label = t(label)
  button.title = label
  button.setAttribute('aria-label', label)
}

function status(message) {
  message = t(message)
  $('status').textContent = message
  $('submit').querySelector('span').textContent = body.classList.contains('busy') ? message + '…' : t(quick.submit)
}

function toast(message) {
  $('toast').textContent = t(message)
  $('toast').hidden = false
  clearTimeout(toastTimer)
  toastTimer = setTimeout(() => { $('toast').hidden = true }, 3400)
}

function showWorkspace(live) {
  body.classList.toggle('live', live)
  $('workspace').hidden = $('viewport').hidden = $('disconnect').hidden = !live
  document.querySelector('.device').hidden = !live
  $('pairing').hidden = live
  if (!live) immersive(false)
}

function busy(on) {
  body.classList.toggle('busy', on)
  for (const control of form.elements) {
    if (control !== $('cancel')) control.disabled = on || (control === $('audio') && !canPlayAudio)
  }
  $('cancel').hidden = !on
}

function fit() {
  if ($('workspace').hidden) return
  // WebKit can change the space below a top-aligned picture without
  // moving it. Compare the touch bounds after applying the new layout.
  layoutDisplay(canvas, picture)
  checkMapping()
}
window.addEventListener('resize', fit)
new ResizeObserver(fit).observe($('viewport'))

let hideControls
function controls(on) {
  clearTimeout(hideControls)
  handle.dismissHint()
  body.classList.toggle('controls-open', on)
  $('grip').setAttribute('aria-expanded', String(on))
  $('grip').title = t(on ? '隐藏控制栏' : '显示控制栏')
  $('grip').setAttribute('aria-label', $('grip').title)
  if (on) hideControls = setTimeout(() => {
    if (!lens.dragging && !document.querySelector('dialog[open], #tools :focus-visible, #stats :focus-visible, #grip:focus-visible, #lens :focus-visible')) controls(false)
  }, 5500)
}

let fullOnGesture = false
function requestFull() {
  fullOnGesture = false
  if (document.fullscreenEnabled && !document.fullscreenElement) {
    // A passkey or terminal confirmation can outlive the Connect tap.
    // Keep immersive layout and finish on the next real gesture.
    if (navigator.userActivation?.isActive === false) {
      fullOnGesture = true
      return
    }
    document.documentElement.requestFullscreen({navigationUI: 'hide'}).then(() => {
      // A delayed permission response may arrive after cancel or rejection.
      if (!credentials?.full && document.fullscreenElement) return document.exitFullscreen()
    }).catch(() => {})
  }
}

// Wake locks are best-effort. Release immediately on exit, hide or disconnect.
let wakeLock
function updateWakeLock() {
  if (document.hidden || !session?.streaming || !body.classList.contains('immersive')) {
    wakeLock?.then(lock => lock.release()).catch(() => {})
    wakeLock = null
    return
  }
  if (wakeLock || !navigator.wakeLock) return
  const pending = wakeLock = navigator.wakeLock.request('screen')
  const forget = () => { if (wakeLock === pending) wakeLock = null }
  pending.then(lock => lock.addEventListener('release', forget, {once: true}), forget)
}
document.addEventListener('visibilitychange', updateWakeLock)

// iOS can paint its own solid strip above the page. Match that strip to
// the remote top edge from the tiny backdrop, outside the decoder's loop.
let tintTimer
function matchStatusBar(on) {
  clearTimeout(tintTimer)
  const root = document.documentElement
  root.style.removeProperty('--screen-color')
  if (!on || !handset || !body.classList.contains('ios-home')) return
  const ambient = $('ambient')
  const swatch = document.createElement('canvas')
  swatch.width = swatch.height = 1
  const ctx = swatch.getContext('2d', {willReadFrequently:true})
  if (!ctx) return
  let previous
  function sample() {
    tintTimer = setTimeout(sample, 1000)
    if (document.hidden || innerWidth > innerHeight) return
    const turned = ambient.classList.contains('turned')
    ctx.drawImage(ambient, 0, 0, turned ? 1 : ambient.width, turned ? ambient.height : 1, 0, 0, 1, 1)
    const pixel = ctx.getImageData(0, 0, 1, 1).data
    if (previous && pixel.every((v,i) => Math.abs(v - previous[i]) < 12)) return
    previous = pixel
    const color = 'rgb(' + pixel.slice(0, 3).join(',') + ')'
    root.style.setProperty('--screen-color', color)
    for (const [meta] of themes) meta.content = color
  }
  tintTimer = setTimeout(sample, 200)
}

function immersive(on) {
  reach(false)
  lens.close()
  controls(false)
  body.classList.toggle('immersive', on)
  for (const [meta, initial] of themes) {
    meta.content = on ? '#000000' : body.classList.contains('live') ? '#10191e' : initial
  }
  matchStatusBar(on)
  updateWakeLock()
  $('edge').hidden = !on
  handle.reset()
  if (on && !hinted) {
    hinted = true
    handle.showHint()
  }
  $('full').querySelector('span').textContent = on ? exitLabel : t('全屏')
  icon($('full'), on ? 'shrink' : 'expand', on ? '退出全屏' : '进入全屏')
  if (!on) {
    fullOnGesture = false
    if (document.fullscreenElement) document.exitFullscreen().catch(() => {})
  }
  fit()
}

function send(message, stamp) {
  if (!session?.streaming) return false
  if (session.blocked && message.type !== 'release') {
    // The worker may have resized the canvas before its size message runs.
    // Only finish an existing gesture in its original coordinate system.
    if (session.locked || (message.type !== 'move' && message.type !== 'up') ||
        !sameVideoShape(picture, canvas.width, canvas.height)) return false
  }
  session.send(message, stamp)
  return true
}
const {release, checkMapping} = bindInput(canvas, send, () => session?.streaming && !session.blocked && !document.hidden && !lens.dragging)
document.addEventListener('keydown', e => {
  if (e.key === 'Tab') body.classList.add('tabbing')
  session?.activity()
})
// Local controls do not send Android input. Count them as user activity
// so an idle resolution increase need not coincide with the next tap.
document.addEventListener('pointerdown', event => {
  body.classList.remove('tabbing')
  if (event.target !== canvas) session?.activity()
}, {capture:true})
document.addEventListener('pointerup', event => {
  if (event.target !== canvas) session?.activity()
}, {capture:true})
const focusDisplay = () => canvas.focus({preventScroll:true})
const portrait = matchMedia('(orientation: portrait)')
const lens = bindLens(fit, controls)
function toggleLens() {
  if (!session?.streaming || session.blocked || !body.classList.contains('immersive')) return false
  reach(false)
  lens.toggle()
  return true
}
$('lensButton').onclick = () => {
  $('moreDialog').close()
  toggleLens()
}
function reach(on) {
  if (on && (!portrait.matches || !body.classList.contains('immersive') || !session?.streaming || session.blocked)) return false
  if (on) lens.close()
  if (body.classList.contains('reach') === on) return true
  release()
  controls(false)
  body.classList.toggle('reach', on)
  $('restoreSize').hidden = !on
  $('reachButton').firstChild.textContent = t(on ? '还原大小' : '单手操作')
  fit()
  return true
}
const toggleReach = () => reach(!body.classList.contains('reach'))
$('restoreSize').onclick = () => reach(false)
$('reachButton').onclick = () => {
  $('moreDialog').close()
  toggleReach()
}
$('viewport').addEventListener('pointerdown', event => {
  if (event.isPrimary && event.target === $('viewport') && body.classList.contains('reach')) {
    event.preventDefault()
    reach(false)
  }
})
portrait.addEventListener('change', () => reach(false))
const handle = bindHandle({
  view,
  hold() {
    const restoreLens = lens.remember()
    const wasSmall = body.classList.contains('reach')
    const wasOpen = body.classList.contains('controls-open')
    if (!(portrait.matches ? toggleReach() : toggleLens())) return
    return () => {
      reach(wasSmall)
      restoreLens()
      controls(wasOpen)
    }
  },
  toggle: () => controls(!body.classList.contains('controls-open')),
  navigate(key, stamp) {
    controls(false)
    send({type:'key', key}, stamp)
    focusDisplay()
  },
  refit: fit,
})
const composer = bindComposer(send, editing => {
  if (editing) {
    reach(false)
    lens.close()
  }
  release()
  controls(false)
  if (!editing && session?.streaming) focusDisplay()
}, fit, toast)
// Only a user-initiated paste on the focused display can fill the
// composer. Preview the entire draft locally and wait for Send.
canvas.addEventListener('paste', event => {
  if (document.activeElement !== canvas || !session?.streaming || session.blocked || !$('composer').hidden) return
  const text = event.clipboardData?.getData('text/plain')
  if (!text) return
  event.preventDefault()
  if (text.length > $('text').maxLength) return toast('文字过长，请分段粘贴')
  $('text').value = text
  $('keyboardButton').click()
})
bindDialogs(() => {
  if (!$('recovery').hidden) return $('recovery').focus({preventScroll:true})
  if (!session?.streaming || session.blocked) return
  if (body.classList.contains('controls-open')) controls(true)
  if (!document.activeElement.matches('button:focus-visible')) focusDisplay()
})
const insights = bindInsights({canvas, getSession: () => session, release, prepare: clearOverlays, openInfo})
function clearOverlays(keepSettings = false) {
  reach(false)
  lens.close()
  insights.stop()
  composer.close()
  composer.resetFocus()
  for (const dialog of document.querySelectorAll('dialog[open]')) {
    if (!keepSettings || !dialog.matches('#moreDialog, #tuneDialog')) dialog.close()
  }
  handle.reset()
  controls(false)
  clearTimeout(toastTimer)
  $('toast').hidden = true
}

function recovering(on, switching = false) {
  body.classList.toggle('recovering', on)
  body.classList.toggle('switching', on && switching)
  $('recovery').hidden = !on
  $('retryNow').hidden = true
  for (const id of ['viewport', 'edge', 'lens', 'tools', 'stats']) $(id).inert = on
  // The two settings sheets stay local. Keep selection, focus and scroll
  // while disabling anything that needs a current picture.
  for (const button of document.querySelectorAll('#moreDialog .actions button, #lensButton, #reachButton, #responseButton, #passkeySettings')) {
    button.disabled = on
  }
  if ($('tuneDialog').open) {
    if (!on) showStreamSize()
    updateTune()
  }
  composer.pause(on)
  if (on) {
    $('recoverLabel').textContent = t(switching ? '正在应用画质设置' : '正在恢复连接')
    $('retryCount').hidden = switching
    $('retryCount').textContent = retries + ' / 2'
    // An Enter or Space already on its way to Android must not disconnect.
    if ($('composer').hidden && !document.querySelector('dialog[open]')) $('recovery').focus({preventScroll:true})
  }
}
function scheduleRetry(wasStreaming) {
  restoreControls ||= body.classList.contains('controls-open') && !document.hidden
  clearOverlays(true)
  busy(true)
  retries++
  recovering(true)
  // Only treat offline as a hint after a real failure. A LAN relay can
  // still be reachable, so allow an immediate manual attempt as well.
  const offline = navigator.onLine === false
  // Two interruptions can be separated by a working picture. Back off
  // only if the previous connection attempt itself failed to show one.
  const delay = offline ? 20000 : retries > 1 && !wasStreaming ? 3600 : 0
  const message = offline ? '等待网络恢复' : '连接中断，正在重连'
  status(message)
  $('recoverLabel').textContent = t(message)
  $('retryNow').hidden = !delay
  if (delay) retryTimer = setTimeout(retry, delay)
  else retry()
}

function retry() {
  if (!credentials || !hasConnected || session) return
  clearTimeout(retryTimer)
  retryPaused = document.hidden
  if (retryPaused) return
  recovering(true)
  const output = heldAudio
  heldAudio = null
  connect({output, offers:credentials.offers, restarting:retries === 1})
}
$('retryNow').onclick = retry
window.addEventListener('online', retry)
document.addEventListener('visibilitychange', () => {
  if (document.hidden) {
    restoreControls = false
    insights.stop()
    session?.visibility(true)
    handle.reset()
    controls(false)
  } else if (retryPaused) retry()
  else session?.visibility(false)
})

function soundState() {
  const sink = session?.audio
  const available = Boolean(sink && !sink.failed)
  $('mute').hidden = !available
  const signal = available && sink.configured && !sink.paused && sink.signal
  const label = $('audioSignal')
  label.hidden = $('signalLabel').hidden = !signal
  if (signal) {
    label.dataset.state = signal
    label.textContent = t(signal === 'present' ? '有信号' : signal === 'quiet' ? '接近静音' : '暂无数据')
  }
  if (!available) {
    $('soundInfo').textContent = t(credentials?.audio ? '不可用' : '已关闭')
    return
  }
  icon($('mute'), sink.paused ? 'muted' : 'sound', sink.paused ? '播放声音' : '静音')
  if (sink.muted) $('soundInfo').textContent = t('已静音')
  else if (sink.paused) $('soundInfo').textContent = t('等待播放')
  else $('soundInfo').textContent = sink.configured ? 'AAC · 48 kHz · ' + sink.queuedMs + ' ms' : t('等待音频')
}

// A file selection fills the form only. It never starts a session or
// navigates to an address from the file. Ignore late reads after a manual
// edit, a different selection, a submission or page navigation.
let importID = 0
const loadAccess = $('loadAccess')
const keyHint = token.placeholder
function importState(loaded = false) {
  importID++
  if (loadAccess.dataset.state === 'reading') $('submit').disabled = false
  token.placeholder = keyHint
  loadAccess.dataset.state = loaded ? 'loaded' : 'idle'
  loadAccess.title = t('选择 browser.wt-browser')
  loadAccess.querySelector('span').textContent = t(loaded ? '已导入' : '导入配置')
  loadAccess.querySelector('use').setAttribute('href', loaded ? '#checkmark' : '#folder')
}
token.addEventListener('input', () => {
  importState()
  if (!$('submit').disabled) $('error').hidden = true
})
loadAccess.onclick = () => {
  if (loadAccess.dataset.state === 'reading') clearInput()
  else $('accessFile').click()
}
// A custom extension can be selectable in Browse but absent from iOS
// Recents. A dismissed sheet must not replace an existing credential.
$('accessFile').oncancel = () => {
  if (!token.value && canImport() && /iPhone|iPad|iPod/.test(navigator.userAgent)) {
    token.placeholder = t('粘贴密钥，或在「浏览」中选文件')
  }
}
$('accessFile').onchange = event => {
  const file = event.target.files[0]
  event.target.value = ''
  if (file) importSetup(file)
}
// A password field strips newlines on paste. Inspect a complete setup
// first, so neither the address nor a device key can turn into a login.
token.addEventListener('paste', event => {
  const data = event.clipboardData
  if (!data) return
  const text = data.getData('text/plain')
  if (!data.files.length && !/[\r\n]/.test(text.trim())) return
  event.preventDefault()
  importSetup(data.files[0] || text)
})
function canImport() {
  return !credentials && !quick.active && !loadAccess.hidden && !loadAccess.disabled
}
// Cancel file navigation even when a session or verification is active.
for (const action of ['dragover','drop']) {
  document.addEventListener(action, event => {
    const data = event.dataTransfer
    if (!data?.types.includes('Files')) return
    event.preventDefault()
    const ready = canImport() && !document.querySelector('dialog[open]')
    if (action === 'dragover') {
      data.dropEffect = ready ? 'copy' : 'none'
      token.parentElement.classList.toggle('drop', ready)
    } else {
      token.parentElement.classList.remove('drop')
      if (ready && data.files.length === 1) importSetup(data.files[0])
    }
  })
}
document.addEventListener('dragleave', event => {
  if (!event.relatedTarget) token.parentElement.classList.remove('drop')
})
async function importSetup(source) {
  if (!canImport()) return
  clearInput()
  const id = importID
  const error = $('error')
  const fail = msg => {
    importState()
    error.textContent = t(msg)
    error.hidden = false
  }
  const invalid = '请选用浏览器配置 browser.wt-browser。'
  const pasted = typeof source === 'string'
  if ((pasted ? source.length : source.size) > 1024) return fail(invalid)
  try {
    // iOS Files may need to download the selection first. Allow cancel
    // or manual entry without submitting an empty key during the read.
    if (!pasted) {
      $('submit').disabled = true
      token.placeholder = t('正在读取配置…')
      loadAccess.dataset.state = 'reading'
      loadAccess.title = loadAccess.querySelector('span').textContent = t('取消读取')
      loadAccess.querySelector('use').setAttribute('href', '#cross')
    }
    const data = pasted ? source : await source.text()
    if (id !== importID) return
    const parts = data.replaceAll('\r\n','\n').replace(/\n$/, '').split('\n')
    if (parts.length !== 3 || parts[0] !== 'wt-scrcpy browser' || !/^[!-~]{32,256}$/.test(parts[2])) return fail(invalid)
    if (parts[1] !== location.origin) return fail('此配置属于另一个网址。请核对 IP 或域名和网页端口。')
    // A slow cloud file can finish after a tap on the eye button.
    maskKey()
    token.value = parts[2]
    importState(true)
    error.hidden = true
  } catch {
    if (id === importID) fail('无法读取文件，请重新选择。')
  }
}

function maskKey() {
  token.type = 'password'
  icon($('reveal'), 'eye', '显示密钥')
}

function clearInput() {
  importState()
  token.value = ''
  token.parentElement.classList.remove('drop')
  maskKey()
  $('error').hidden = true
}
const quick = bindAccess({
  currentKey: () => session?.streaming ? credentials?.key : null, clearInput, notify:toast,
})

function disconnect(message = '') {
  unlocking?.abort()
  unlocking = null
  clearTimeout(retryTimer)
  retryPaused = false
  heldAudio?.close().catch(() => {})
  heldAudio = null
  release()
  session?.close()
  // The picture belongs to this login, even between transport attempts.
  if (credentials) worker.postMessage({op:'clear'})
  clearOverlays()
  recovering(false)
  session = credentials = null
  insights.reset()
  clearInput()
  quick.reset()
  retries = 0
  hasConnected = hinted = restoreControls = false
  showWorkspace(false)
  busy(false)
  $('toast').hidden = true
  $('error').hidden = !message
  $('error').textContent = t(message)
  if (message === networkError && !$('networkCheck').hidden) {
    const button = document.createElement('button')
    button.type = 'button'
    button.textContent = t('检查连接')
    button.onclick = () => {
      $('help').click()
      $('runCheck').click()
    }
    $('error').append(button)
  }
  status('待连接')
}

function setVideo(settings) {
  credentials.offers = settings.offers
  for (const name of ['quality', 'fps', 'codec']) {
    credentials[name] = settings[name]
    form.elements[name].value = String(settings[name])
  }
  showRates(form)
}

// Start sound in the original tap, even when device verification or
// the first codec check finishes after transient activation expires.
function startAudio(output) {
  try {
    const audio = output || new AudioContext({latencyHint:'interactive', sampleRate:48000})
    if (audio.state !== 'running') audio.resume().catch(() => {})
    return audio
  } catch { return null }
}

function beginConnection() {
  const output = heldAudio
  heldAudio = null
  connect({output})
}

function connect({released, output, previous, offers, restored, began, restarting} = {}) {
  if (!credentials) return
  busy(true)
  $('error').hidden = true
  status(began === undefined ? '正在建立连接' : '正在尝试其他编码')
  $('deviceName').textContent = 'Android'
  $('codecBadge').textContent = '…'
  for (const field of ['videoFormat', 'encoderKind', 'encoderName', 'decoderMode', 'fpsCap', 'pipeline', 'refreshRate', 'updateGap', 'browserRtt', 'deviceRtt']) {
    $(field).textContent = '–'
  }
  $('stats').classList.remove('still')
  $('fpsValue').textContent = '– FPS'
  $('rate').textContent = '– Mbps'
  $('gatewayRtt').textContent = $('rtt').textContent = '– ms'
  const audio = credentials.audio ? startAudio(output) : null
  insights.reset()
  const attempt = new Session(worker, audio, {
    nextCodec(released, output, offers, began) {
      if (session !== attempt || !credentials) return
      credentials.offers = offers
      $('recoverLabel').textContent = t('正在尝试其他编码')
      connect({released, output, previous, offers, restored, began})
    },
    restore: previous && ((released, output) => {
      if (session !== attempt || !credentials) return
      setVideo(previous)
      $('recoverLabel').textContent = t('正在恢复原画质')
      connect({released, output, offers:previous.offers, restored:true})
    }),
    status(message) {
      status(message)
      if (hasConnected && body.classList.contains('recovering')) $('recoverLabel').textContent = t(message)
    },
    paste: composer.receipt,
    locked(blocked) {
      if (session !== attempt) return
      if (blocked) {
        release()
        // A picture refresh keeps even the editor and zoom. Replacing a
        // connection keeps only the local settings sheets.
        handle.reset()
        // recovering() hides and disables the toolbar. Pause its timer so
        // a brief stall doesn't cost a second tap to open it again.
        clearTimeout(hideControls)
      }
      if ($('responseDialog').open) insights.updateTrialAction()
      recovering(blocked)
      if (blocked) {
        $('recoverLabel').textContent = t('正在刷新画面，触控已暂停')
        $('retryCount').hidden = true
      } else if (body.classList.contains('controls-open')) controls(true)
    },
    device(name, msg, relay) {
      $('route').textContent = t(relay ? '云端中继' : '直连网关')
      for (const field of document.querySelectorAll('[data-relay]')) field.hidden = !relay
      $('deviceName').textContent = $('moreDevice').textContent = name || 'Android'
      $('codecBadge').textContent = $('moreCodec').textContent = $('liveCodec').textContent = names[msg.codec]
      $('videoFormat').textContent = names[msg.codec]
      $('encoderKind').textContent = t({hw: '硬件编码', hybrid: '混合编码', sw: '软件编码'}[msg.kind] || '设备未标明')
      $('encoderName').textContent = msg.encoder
      $('fpsCap').textContent = msg.fps + ' FPS'
    },
    decoder(settings) {
      $('decoderMode').textContent = t(settings.hardwareAcceleration === 'prefer-hardware' ? '优先硬件解码' : '浏览器自动选择')
    },
    hasPicture: () => canvas.width === picture.width && canvas.height === picture.height,
    resize(w, h) {
      if (!sameVideoShape(picture, w, h)) {
        release()
        insights.stop()
        lens.close()
        composer.resetFocus()
      }
      picture.width = w
      picture.height = h
      $('videoDimensions').textContent = $('size').textContent = w + ' × ' + h
      if ($('tuneDialog').open) showStreamSize()
      if (!$('workspace').hidden) layoutDisplay(canvas, picture)
    },
    firstFrame() {
      if (attempt !== session) return
      if (!hasConnected) quick.connected?.()
      hasConnected = true
      rememberVideo()
      recovering(false)
      busy(false)
      showWorkspace(true)
      status('已连接')
      immersive(credentials.full)
      if (restoreControls) controls(true)
      restoreControls = false
      canvas.focus({preventScroll: true})
      soundState()
      if (restored) toast('新设置不可用，已恢复原画质')
      else if (credentials.audio && $('mute').hidden) toast('设备声音不可用，继续显示画面')
    },
    soundChanged() {
      if (session !== attempt || !attempt.streaming) return
      soundState()
      if (attempt.audio.failed) toast('设备声音不可用，继续显示画面')
    },
    captureLimit() {
      if ($('tuneDialog').open) showStreamSize()
    },
    stats({fps, still, mbps, rtt, browserRTT, deviceRTT, received, decoded, updates, updateP95Ms, updateMaxMs}) {
      // A later outage gets a new budget after 30 foreground heartbeats.
      if (retries && attempt.metrics.link.values.length >= 30) retries = 0
      if ($('infoDialog').open) {
        soundState()
        insights.update()
      }
      $('pipeline').textContent = [received, decoded, fps].join(' / ') + ' FPS'
      $('refreshRate').textContent = updates + ' FPS'
      $('updateGap').textContent = updateP95Ms == null ? '–' : updateP95Ms + ' / ' + updateMaxMs + ' ms'
      $('stats').classList.toggle('still', still)
      $('fpsValue').textContent = still ? t('画面静止') : '≈' + updates + ' FPS'
      $('rate').textContent = mbps + ' Mbps'
      $('gatewayRtt').textContent = $('rtt').textContent = (rtt ?? '–') + ' ms'
      $('browserRtt').textContent = (browserRTT ?? '–') + ' ms'
      $('deviceRtt').textContent = (deviceRTT ?? '–') + ' ms'
    },
    failed(reason, retryable, output, wasStreaming) {
      if (attempt !== session) return
      release()
      heldAudio = output
      session = null
      if (reason === '连接密钥不正确，请重新输入') quick.rejected?.()
      if (retryable && hasConnected && retries < 2) {
        scheduleRetry(wasStreaming)
      } else disconnect(reason)
    },
  })
  session = attempt
  if (credentials.muted) attempt.audio?.setMuted(true)
  attempt.start(credentials, {released, offers, began, restarting})
}

// Keep the connection action reachable above a phone keyboard.
window.visualViewport?.addEventListener('resize', () => {
  if (credentials) return
  const v = window.visualViewport
  form.classList.toggle('key-entry', v.scale === 1 && innerHeight - v.height > 120 &&
    matchMedia('(max-width: 510px)').matches)
})

// iOS can lose the keyboard's activation before implicit submission.
// Request the same validated submit while AudioContext still has it.
token.addEventListener('keydown', event => {
  if (event.key !== 'Enter' || event.isComposing || $('submit').disabled) return
  event.preventDefault()
  form.requestSubmit()
})
form.addEventListener('submit', async event => {
  event.preventDefault()
  if (credentials || $('submit').disabled) return
  let key = token.value.trim()
  const audio = canPlayAudio && $('audio').checked
  if (!quick.active && !/^[!-~]{32,256}$/.test(key)) {
    clearInput()
    $('error').textContent = t('连接密钥不正确，请重新输入')
    $('error').hidden = false
    token.focus()
    return
  }
  if (quick.active) {
    const {signal} = unlocking = new AbortController()
    busy(true)
    $('error').hidden = true
    status(quick.waiting)
    if (audio) heldAudio = startAudio()
    prepareGateway()
    try {
      key = await quick.unlock(signal)
    } catch (error) {
      if (!signal.aborted) disconnect(quick.failure(error))
      return
    }
    if (signal.aborted) return
    unlocking = null
  }
  if (!key) return
  credentials = {
    session: crypto.randomUUID(), key, quality: form.elements.quality.value, audio,
    fps: Number(form.elements.fps.value), codec: $('codec').value, full: $('startFull').checked,
  }
  if (credentials.full) requestFull()
  form.classList.remove('key-entry')
  token.blur()
  clearInput()
  // A fast paste and Go can beat the worker's decoder checks. Keep the
  // explicit action cancellable without sending the key before readiness.
  if (mediaReady) beginConnection()
  else {
    busy(true)
    status('正在检测解码能力')
  }
})
$('stopRetry').onclick = $('cancel').onclick = () => disconnect()
$('endFull').onclick = $('disconnect').onclick = async () => {
  // Hide the picture and release touches immediately. Returning to the
  // form before the gateway releases the phone races a Home Screen reload.
  const current = session
  if (!current?.streaming) return disconnect()
  release()
  clearOverlays()
  $('viewport').hidden = true
  recovering(true, true)
  $('recoverLabel').textContent = t('正在断开连接')
  await current.close(true)
  if (current === session) disconnect()
}
// Start once per visit. Cancelling or disconnecting leaves the form idle.
// A hidden tab must not take the phone from an active foreground session.
function autoConnect() {
  if (document.hidden) {
    document.addEventListener('visibilitychange', autoConnect, {once:true})
  } else if (quick.automatic && !credentials && !unlocking && !$('submit').disabled) {
    form.requestSubmit()
  }
}
window.addEventListener('pagehide', event => {
  document.removeEventListener('visibilitychange', autoConnect)
  if (event.persisted && credentials && quick.automatic) window.addEventListener('pageshow', autoConnect, {once:true})
  disconnect()
})
$('reveal').onclick = () => {
  const show = token.type === 'password'
  token.type = show ? 'text' : 'password'
  icon($('reveal'), show ? 'eyeOff' : 'eye', show ? '隐藏密钥' : '显示密钥')
}
$('deviceInfo').onclick = $('fps').onclick = openInfo
function openInfo() {
  release()
  soundState()
  $('infoDialog').showModal()
  insights.update()
}
$('moreButton').onclick = () => {
  release()
  $('moreDialog').showModal()
  $('moreDialog').scrollTop = 0
}
$('motionTune').onclick = $('tuneButton').onclick = () => {
  $('infoDialog').close()
  $('moreDialog').close()
  for (const name of ['quality', 'fps', 'codec']) tune.elements[name].value = form.elements[name].value
  showStreamSize()
  updateTune()
  $('tuneDialog').showModal()
  $('tuneDialog').scrollTop = 0
}
tune.onsubmit = async event => {
  event.preventDefault()
  if (!session?.streaming || session.blocked || $('applyTune').disabled) return
  const next = {quality: tune.elements.quality.value, fps: Number(tune.elements.fps.value), codec: tune.elements.codec.value}
  if (!needsReconnect()) {
    release()
    clearOverlays()
    setVideo(next)
    rememberVideo()
    insights.reset()
    send({type:'quality', quality:next.quality})
    return
  }
  const current = session, revision = tuneRevision
  $('applyTune').disabled = true
  const offers = await decoderOffers(next.codec, next.quality, next.fps).catch(() => [])
  if (!current.streaming || session !== current || !$('tuneDialog').open || revision !== tuneRevision) return
  if (!offers.length) {
    $('tuneError').textContent = t('浏览器无法解码此设置，当前连接保持不变。')
    $('tuneError').hidden = false
    return
  }
  release()
  clearOverlays()
  const previous = {quality:credentials.quality, codec:credentials.codec, fps:credentials.fps, offers:credentials.offers}
  setVideo(next)
  const output = session.audio?.takeContext()
  const released = session.close(true)
  recovering(true, true)
  connect({released, output, previous, offers})
}
for (const container of [$('tools'), $('moreDialog')]) {
  container.addEventListener('click', event => {
    const button = event.target.closest('button')
    if (!button) return
    const {key, action} = button.dataset
    if (!key && !action) return
    release()
    send(key ? {type: 'key', key} : {type: action}, event.timeStamp)
    if (key === 'VolumeUp' || key === 'VolumeDown') return
    $('moreDialog').close()
    if (body.classList.contains('immersive')) controls(!action && key !== 'Power')
    if (!button.matches(':focus-visible')) focusDisplay()
  })
}
$('mute').onclick = () => {
  const sink = session?.audio
  if (!sink || sink.failed) return
  credentials.muted = !sink.paused
  sink.setMuted(credentials.muted).catch(() => toast('请允许浏览器播放声音'))
}
$('full').onclick = () => {
  const enter = !body.classList.contains('immersive')
  if (credentials) credentials.full = enter
  if (enter) requestFull()
  immersive(enter)
  canvas.focus({preventScroll: true})
}
canvas.addEventListener('pointerdown', () => { if (!lens.dragging) controls(false) })
for (const target of [canvas, $('grip')]) {
  target.addEventListener('pointerup', e => {
    if (!e.isTrusted) return
    session?.audio?.resumeFromGesture()
    // bindInput delivers the lift first. Never resize under another finger.
    if (fullOnGesture && credentials?.full && session?.streaming && !$('viewport').classList.contains('touching')) requestFull()
  })
}
document.addEventListener('fullscreenchange', () => {
  if (!document.fullscreenElement && body.classList.contains('immersive')) {
    if (credentials) credentials.full = false
    immersive(false)
  }
})
for (const b of document.querySelectorAll('button[title]')) {
  if (!b.textContent.trim() && !b.hasAttribute('aria-label')) b.setAttribute('aria-label', b.title)
}

$('networkCheck').hidden = !isSecureContext || !window.WebTransport
const checkPrompt = $('checkNote').textContent
$('guideDialog').addEventListener('close', () => {
  $('checkTimes').hidden = true
  $('checkNote').dataset.state = ''
  $('checkNote').textContent = checkPrompt
})
$('runCheck').onclick = async () => {
  const start = $('runCheck'), note = $('checkNote'), times = $('checkTimes')
  const abort = new AbortController()
  const cancel = () => abort.abort()
  const guide = $('guideDialog')
  guide.addEventListener('close', cancel, {once:true})
  const timeout = setTimeout(cancel, 8000)
  start.disabled = true
  note.dataset.state = ''
  note.textContent = t('正在读取网关配置…')
  times.hidden = true
  const showCheck = () => $('networkCheck').scrollIntoView({block: 'center'})
  showCheck()
  try {
    const result = await probeGateway(abort.signal, (relay, media, elapsed) => {
      $('checkRoute').textContent = t(relay ? '中继配置' : '网关配置')
      $('configTime').textContent = elapsed + ' ms'
      $('checkPort').textContent = 'UDP ' + (media.port || '443')
      $('checkHost').textContent = media.hostname
      $('handshake').textContent = '…'
      times.hidden = false
      note.textContent = t('正在建立 WebTransport 连接…')
      showCheck()
    })
    $('handshake').textContent = result.ms + ' ms'
    note.dataset.state = result.datagrams ? 'ok' : 'error'
    note.textContent = t(result.datagrams ? 'WebTransport 握手成功。此项不检查密钥或手机状态。' : '请升级到 Safari 26.4、Chrome 159 或更新版本，此浏览器缺少 WebTransport 数据报写入接口。')
  } catch {
    if (!guide.open) return
    $('handshake').textContent = '–'
    note.dataset.state = 'error'
    note.textContent = t(times.hidden ? '无法读取网关配置。请检查网页和 /config 是否转发到同一网关，刷新后重试。' :
      '网页已连通。请检查上面的 UDP 地址能否直达中继或网关，以及反代是否缓存了 /config。')
  } finally {
    clearTimeout(timeout)
    guide.removeEventListener('close', cancel)
    start.disabled = false
    if (guide.open && start.getBoundingClientRect().bottom > guide.getBoundingClientRect().top) showCheck()
  }
}

const worker = prepareMedia(canvas, handset ? $('ambient') : null, (supported, codecs) => {
  for (const select of [$('codec'), $('tuneCodec')]) {
    for (const option of select.options) {
      if (option.value === 'auto' || codecs.includes(option.value)) continue
      option.disabled = true
      option.textContent += ' · ' + t('不可用')
      if (option.selected) select.value = 'auto'
    }
  }
  mediaReady = true
  canPlayAudio = supported
  $('audio').disabled = !supported || Boolean(credentials || unlocking)
  if (!supported) $('audio').parentElement.title = t('此浏览器不支持 AAC 解码')
  if (credentials) {
    credentials.codec = $('codec').value
    beginConnection()
  }
}, reason => {
  disconnect(reason)
  $('submit').disabled = true
  loadAccess.hidden = true
})
if (worker) {
  $('submit').disabled = false
  if (location.protocol === 'https:') {
    prepareGateway().then(remote => {
      if (!$('submit').disabled || credentials) loadAccess.hidden = remote?.relay === false
    })
    token.addEventListener('focus', prepareGateway)
    loadAccess.addEventListener('click', prepareGateway)
    if (quick.automatic) autoConnect()
  }
}
