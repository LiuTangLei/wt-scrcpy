import { names, qualities } from './codecs.js'

// Only a gesture that starts on the handle can become navigation. Decide its
// axis once, so dragging to a new height can never send a key by accident.
export function gestureMode(inward, dy) {
  if (Math.hypot(inward, dy) < 9) return null
  if (Math.abs(dy) > Math.abs(inward) * 1.65) return 'move'
  return inward > 0 ? 'choose' : 'cancel'
}

export function gestureKey(inward, dy) {
  if (inward < 34) return null
  if (Math.abs(dy) < 26) return 'Back'
  return dy < 0 ? 'Home' : 'Recent'
}

const clamp = value => Math.min(.93, Math.max(.07, value))
const storageKey = 'wt-scrcpy.view'

export function readView(handset) {
  let stored
  try { stored = JSON.parse(localStorage.getItem(storageKey)) } catch { /* Storage may be disabled. */ }
  return {
    // The previous defaults were saved after every connection, even if
    // the user had never picked a quality. Start the new presets on Ultra.
    preset: Object.keys(qualities).includes(stored?.preset) ? stored.preset : 'detail',
    fps: [0, 60, 120].includes(stored?.fps) ? stored.fps : handset ? 0 : 60,
    codec: Object.keys(names).includes(stored?.codec) ? stored.codec : 'auto',
    startFull: typeof stored?.startFull === 'boolean' ? stored.startFull : handset,
    side: stored?.side === 'left' ? 'left' : 'right',
    screen: stored?.screen === 'safe' ? 'safe' : 'edge',
    turn: stored?.turn === true,
    y: Number.isFinite(stored?.y) ? clamp(stored.y) : .62,
  }
}

export function saveView(view) {
  try { localStorage.setItem(storageKey, JSON.stringify(view)) } catch { /* Storage may be disabled. */ }
}

export function bindHandle({view, toggle, navigate, refit, hold}) {
  const edge = document.getElementById('edge')
  const grip = document.getElementById('grip')
  const fan = document.getElementById('fan')
  const hint = document.getElementById('hint')
  const turn = document.getElementById('turn')
  const holdMs = 430
  let drag, hintTimer

  function position(y) {
    edge.style.setProperty('--y', clamp(y) * 100 + '%')
  }
  function apply(save = true) {
    edge.dataset.side = view.side
    document.body.classList.toggle('edge-fit', view.screen === 'edge')
    position(view.y)
    if (!save) return
    saveView(view)
    refit()
  }
  for (const radio of document.querySelectorAll('.preferences input[type=radio]')) {
    radio.checked = view[radio.name] === radio.value
    radio.onchange = () => {
      view[radio.name] = radio.value
      apply()
    }
  }
  turn.checked = view.turn
  turn.onchange = () => {
    view.turn = turn.checked
    apply()
  }
  apply(false)

  function dismissHint() {
    clearTimeout(hintTimer)
    hint.hidden = true
  }
  function stop() {
    clearTimeout(drag?.timer)
    drag = null
    fan.hidden = true
    edge.classList.remove('dragging')
    position(view.y)
  }
  function track(event) {
    const dx = (event.clientX - drag.x) * (view.side === 'right' ? -1 : 1)
    const dy = event.clientY - drag.y
    drag.mode ??= gestureMode(dx, dy)
    if (drag.mode) clearTimeout(drag.timer)
    if (drag.mode === 'move') {
      drag.next = clamp((drag.top + dy) / drag.height)
      position(drag.next)
    } else if (drag.mode === 'choose') {
      const key = gestureKey(dx, dy)
      fan.hidden = false
      if (drag.key === key) return
      drag.key = key
      for (const chip of fan.children) chip.classList.toggle('selected', chip.dataset.choice === key)
    }
  }
  grip.oncontextmenu = e => e.preventDefault()
  grip.onpointerdown = event => {
    if (drag || !event.isPrimary || event.button !== 0) return
    dismissHint()
    grip.setPointerCapture(event.pointerId)
    drag = {
      id: event.pointerId, started: event.timeStamp, x: event.clientX, y: event.clientY,
      top: grip.offsetTop, height: edge.clientHeight, mode: null,
    }
    drag.timer = setTimeout(() => {
      if (!drag || drag.mode) return
      drag.undo = hold()
      if (drag.undo) drag.mode = 'hold'
    }, holdMs)
    edge.classList.add('dragging')
  }
  grip.onpointermove = event => {
    if (drag?.id === event.pointerId) track(event)
  }
  grip.onpointerup = event => {
    if (drag?.id !== event.pointerId) return
    // Safari may deliver a quick lift after the hold timer and omit click.
    // Use the actual contact duration, including when the timer itself lags.
    const long = event.timeStamp - drag.started >= holdMs
    if (!long && drag.mode === 'hold') {
      drag.undo()
      drag.mode = null
    }
    track(event)
    const {mode, key, next} = drag
    stop()
    if (!mode) {
      if (!long || !hold()) toggle()
    } else if (mode === 'move') {
      view.y = next
      apply()
    } else if (key) navigate(key, event.timeStamp)
  }
  grip.onpointercancel = grip.onlostpointercapture = event => {
    if (drag?.id === event.pointerId) stop()
  }
  grip.onclick = event => {
    if (!event.detail) toggle() // Keyboard and assistive activation.
  }
  window.addEventListener('blur', stop)
  window.addEventListener('resize', stop)
  return {
    dismissHint,
    reset() { dismissHint(); stop() },
    showHint() {
      hint.hidden = false
      clearTimeout(hintTimer)
      hintTimer = setTimeout(dismissHint, 3600)
    },
  }
}
