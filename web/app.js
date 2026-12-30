import { exitLabel, localize, t } from './locale.js'
import { names, bitrate, decoderOffers } from './codecs.js'
import { Session, prepareMedia, probeGateway, networkError } from './client.js'
import { bindInput, sameVideoShape } from './input.js'
import { bindHandle, readView, saveView } from './gestures.js'
import { layoutDisplay, bindComposer, bindDialogs } from './view.js'
import { bindInsights } from './insights.js'

localize()

const $ = id => document.getElementById(id)
const body = document.body
const canvas = $('display')
const form = $('connect')
const tune = $('tune')
const token = $('token')
const theme = document.querySelector('meta[name="theme-color"]')
let session, credentials, retryTimer, retryAudio, toastTimer, retries = 0
let mediaReady = false, canPlayAudio = false
const picture = {width:1, height:1}
let hasConnected = false, retryPaused = false, hinted = false

// Keep the last working video settings across launches. Transient full
// screen exits, sound, text and credentials are not preferences.
const handset = matchMedia('(pointer: coarse) and (max-width: 600px), (pointer: coarse) and (max-height: 510px)').matches
const view = readView(handset)
form.elements.quality.value = view.quality
form.elements.fps.value = String(view.fps)
$('codec').value = view.codec
$('startFull').checked = view.startFull

function rememberVideo() {
  view.quality = form.elements.quality.value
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
  const edge = session.metrics.limits?.size
  $('tuneLive').textContent = t('实收 {size} · 长边上限 {edge}')
    .replace('{size}', $('videoDimensions').textContent).replace('{edge}', edge ? edge + ' px' : '–')
}
function updateTune() {
  showRates(tune)
  $('tuneError').hidden = true
  const reconnect = needsReconnect()
  $('applyTune').disabled = !reconnect && tune.elements.quality.value === form.elements.quality.value
  $('applyTune').textContent = t(reconnect ? '应用并重连' : '应用画质')
  $('tuneHint').textContent = t(reconnect ? '画面会短暂停顿，全屏和静音设置保持不变。' : '只换画质，控制和声音保持连接。为优先保证帧率，实际码率和分辨率可能低于所选档位。')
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
  $('submit').querySelector('span').textContent = body.classList.contains('busy') ? message + '…' : t('连接设备')
}

function toast(message) {
  $('toast').textContent = t(message)
  $('toast').hidden = false
  clearTimeout(toastTimer)
  toastTimer = setTimeout(() => { $('toast').hidden = true }, 3400)
}

function showWorkspace(live) {
  body.classList.toggle('live', live)
  $('workspace').hidden = $('disconnect').hidden = !live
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
  // End a gesture before changing its coordinate system, including a
  // viewport resize that leaves the Android frame dimensions unchanged.
  release()
  layoutDisplay(canvas, picture)
}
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
    if (!document.querySelector('dialog[open], #tools :focus-visible, #stats :focus-visible, #grip:focus-visible')) controls(false)
  }, 5500)
}

function requestFull() {
  if (document.fullscreenEnabled && !document.fullscreenElement) {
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

function immersive(on) {
  reach(false)
  controls(false)
  body.classList.toggle('immersive', on)
  theme.content = on ? '#000000' : body.classList.contains('live') ? '#10191e' : '#e3f5ef'
  updateWakeLock()
  $('edge').hidden = !on
  handle.reset()
  if (on && !hinted) {
    hinted = true
    handle.showHint()
  }
  $('full').querySelector('span').textContent = on ? exitLabel : t('全屏')
  icon($('full'), on ? 'shrink' : 'expand', on ? '退出全屏' : '进入全屏')
  if (!on && document.fullscreenElement) document.exitFullscreen().catch(() => {})
  fit()
}

function send(message) {
  if (!session?.streaming) return
  if (session.blocked && message.type !== 'release') {
    // The worker may have resized the canvas before its size message runs.
    // Only finish an existing gesture in its original coordinate system.
    if (session.locked || (message.type !== 'move' && message.type !== 'up') ||
        !sameVideoShape(picture, canvas.width, canvas.height)) return
  }
  session.send(message)
}
const release = bindInput(canvas, send, () => session?.streaming && !session.blocked && !document.hidden)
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
function reach(on) {
  if (on && (!portrait.matches || !body.classList.contains('immersive') || !session?.streaming || session.blocked)) return false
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
  if (event.target === $('viewport') && body.classList.contains('reach')) {
    event.preventDefault()
    reach(false)
  }
})
portrait.addEventListener('change', () => reach(false))
const handle = bindHandle({
  view,
  reach: toggleReach,
  toggle: () => controls(!body.classList.contains('controls-open')),
  navigate(key) {
    controls(false)
    send({type:'key', key})
    focusDisplay()
  },
  refit: fit,
})
const composer = bindComposer(send, editing => {
  if (editing) reach(false)
  release()
  controls(false)
  if (!editing && session?.streaming) focusDisplay()
}, fit)
bindDialogs(() => {
  if (!session?.streaming) return
  if (body.classList.contains('controls-open')) controls(true)
  if (!document.activeElement.matches('button:focus-visible')) focusDisplay()
})
const insights = bindInsights({canvas, getSession: () => session, release, prepare: clearOverlays, openInfo})
function clearOverlays() {
  reach(false)
  insights.stop()
  composer.close()
  composer.resetFocus()
  for (const dialog of document.querySelectorAll('dialog[open]')) dialog.close()
  handle.reset()
  controls(false)
  clearTimeout(toastTimer)
  $('toast').hidden = true
}

function recovering(on, switching = false) {
  body.classList.toggle('recovering', on)
  body.classList.toggle('switching', on && switching)
  $('recovery').hidden = !on
  for (const id of ['viewport', 'edge', 'tools', 'stats']) $(id).inert = on
  if (on) {
    $('recoverLabel').textContent = t(switching ? '正在应用画质设置' : '正在恢复连接')
    $('retryCount').hidden = switching
    $('retryCount').textContent = retries + ' / 2'
    $('stopRetry').focus({preventScroll:true})
  }
}
function retry() {
  retryPaused = document.hidden
  if (!retryPaused) {
    const output = retryAudio
    retryAudio = null
    connect({output, offers:credentials.offers})
  }
}
document.addEventListener('visibilitychange', () => {
  if (document.hidden) {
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
  if (!available) {
    $('soundInfo').textContent = t(credentials?.audio ? '不可用' : '已关闭')
    return
  }
  icon($('mute'), sink.paused ? 'muted' : 'sound', sink.paused ? '播放声音' : '静音')
  if (sink.muted) $('soundInfo').textContent = t('已静音')
  else if (sink.paused) $('soundInfo').textContent = t('等待播放')
  else $('soundInfo').textContent = sink.configured ? 'AAC · 48 kHz · ' + sink.queuedMs + ' ms' : t('等待音频')
}

function disconnect(message = '') {
  clearTimeout(retryTimer)
  retryPaused = false
  retryAudio?.close().catch(() => {})
  retryAudio = null
  release()
  session?.close()
  // A cancelled profile change can be between ports with a retained image.
  if (credentials) worker.postMessage({op:'clear'})
  clearOverlays()
  recovering(false)
  session = credentials = null
  insights.reset()
  token.value = ''
  token.type = 'password'
  icon($('reveal'), 'eye', '显示密钥')
  retries = 0
  hasConnected = hinted = false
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

function connect({released, output, previous, offers, restored, began} = {}) {
  if (!credentials) return
  busy(true)
  $('error').hidden = true
  status(began === undefined ? '正在建立连接' : '正在尝试其他编码')
  $('deviceName').textContent = 'Android'
  $('codecBadge').textContent = '…'
  for (const field of ['videoFormat', 'encoderKind', 'encoderName', 'decoderMode', 'fpsCap', 'pipeline', 'refreshRate', 'browserRtt', 'deviceRtt']) {
    $(field).textContent = '–'
  }
  $('stats').classList.remove('still')
  $('fpsValue').textContent = '– FPS'
  $('rate').textContent = '– Mbps'
  $('gatewayRtt').textContent = $('rtt').textContent = '– ms'
  let audio = null
  if (credentials.audio) {
    try {
      audio = output || new AudioContext({latencyHint:'interactive', sampleRate:48000})
      if (audio.state !== 'running') audio.resume().catch(() => {})
    } catch { audio = null }
  }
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
    status,
    locked(blocked) {
      if (session !== attempt) return
      if (blocked) {
        release()
        // Keep the target guard and sample timer alive during a short
        // picture refresh. The viewport is inert until fresh video returns.
        if ($('touchTrial').hidden) clearOverlays()
      }
      recovering(blocked)
      if (blocked) {
        $('recoverLabel').textContent = t('正在刷新画面，触控已暂停')
        $('retryCount').hidden = true
      }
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
      hasConnected = true
      rememberVideo()
      recovering(false)
      busy(false)
      showWorkspace(true)
      status('已连接')
      immersive(credentials.full)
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
    stats({fps, still, mbps, rtt, browserRTT, deviceRTT, received, decoded, updates}) {
      // A later outage gets a new budget after 30 foreground heartbeats.
      if (retries && attempt.metrics.link.values.length >= 30) retries = 0
      if ($('infoDialog').open) {
        soundState()
        insights.update()
      }
      if ($('tuneDialog').open) showStreamSize()
      $('pipeline').textContent = [received, decoded, fps].join(' / ') + ' FPS'
      $('refreshRate').textContent = updates + ' FPS'
      $('stats').classList.toggle('still', still)
      $('fpsValue').textContent = still ? t('画面静止') : fps + ' FPS'
      $('rate').textContent = mbps + ' Mbps'
      $('gatewayRtt').textContent = $('rtt').textContent = (rtt ?? '–') + ' ms'
      $('browserRtt').textContent = (browserRTT ?? '–') + ' ms'
      $('deviceRtt').textContent = (deviceRTT ?? '–') + ' ms'
    },
    failed(reason, retryable, output) {
      if (attempt !== session) return
      release()
      retryAudio = output
      session = null
      if (retryable && hasConnected && retries < 2) {
        clearOverlays()
        busy(true)
        status('连接中断，正在重连')
        retryTimer = setTimeout(retry, [0, 3600][retries++])
        recovering(true)
      } else disconnect(reason)
    },
  })
  session = attempt
  if (credentials.muted) attempt.audio?.setMuted(true)
  attempt.start(credentials, released, offers, began)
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
form.addEventListener('submit', event => {
  event.preventDefault()
  if (credentials || $('submit').disabled || !token.value.trim()) return
  credentials = {
    session: crypto.randomUUID(), key: token.value.trim(), quality: form.elements.quality.value, audio: canPlayAudio && $('audio').checked,
    fps: Number(form.elements.fps.value), codec: $('codec').value, full: $('startFull').checked,
  }
  if (credentials.full) requestFull()
  form.classList.remove('key-entry')
  token.blur()
  token.value = ''
  token.type = 'password'
  icon($('reveal'), 'eye', '显示密钥')
  // A fast paste and Go can beat the worker's decoder checks. Keep the
  // explicit action cancellable without sending the key before readiness.
  if (mediaReady) connect()
  else {
    busy(true)
    status('正在检测解码能力')
  }
})
$('stopRetry').onclick = $('cancel').onclick = $('endFull').onclick = $('disconnect').onclick = () => disconnect()
window.addEventListener('pagehide', () => disconnect())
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
  if (!session?.streaming || $('applyTune').disabled) return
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
  const current = session
  $('applyTune').disabled = true
  const offers = await decoderOffers(next.codec, next.quality, next.fps).catch(() => [])
  if (!current.streaming || session !== current || !$('tuneDialog').open ||
      Object.keys(next).some(key => String(next[key]) !== tune.elements[key].value)) return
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
    send(key ? {type: 'key', key} : {type: action})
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
canvas.addEventListener('pointerdown', () => controls(false))
for (const target of [canvas, $('grip')]) {
  target.addEventListener('pointerup', e => {
    if (e.isTrusted) session?.audio?.resumeFromGesture()
  })
}
document.addEventListener('fullscreenchange', () => {
  if (!document.fullscreenElement && body.classList.contains('immersive')) {
    if (credentials) credentials.full = false
    immersive(false)
  }
})
for (const b of document.querySelectorAll('button[title]')) {
  if (!b.textContent.trim()) b.setAttribute('aria-label', b.title)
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
    const result = await probeGateway(abort.signal, (relay, port, elapsed) => {
      $('checkRoute').textContent = t(relay ? '中继配置' : '网关配置')
      $('configTime').textContent = elapsed + ' ms'
      $('checkPort').textContent = 'UDP ' + port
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
    note.textContent = t(times.hidden ? '无法读取网关配置。请检查 /config 是否由同一域名转发到网关。' :
      '握手失败。请检查上面的 UDP 端口、证书和网页来源，也可以换网络再试。')
  } finally {
    clearTimeout(timeout)
    guide.removeEventListener('close', cancel)
    start.disabled = false
    if (guide.open && start.getBoundingClientRect().bottom > guide.getBoundingClientRect().top) showCheck()
  }
}

const worker = prepareMedia(canvas, (supported, codecs) => {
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
  $('audio').disabled = !supported || Boolean(credentials)
  if (!supported) $('audio').parentElement.title = t('此浏览器不支持 AAC 解码')
  if (credentials) {
    credentials.codec = $('codec').value
    connect()
  }
}, reason => {
  disconnect(reason)
  $('submit').disabled = true
})
if (worker) $('submit').disabled = false
