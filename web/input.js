const keys = {
  Escape: 'Back', Home: 'Home', End: 'Recent', ' ': 'Space',
  Enter: 'Enter', Backspace: 'Backspace', Delete: 'Delete',
  ArrowUp: 'ArrowUp', ArrowDown: 'ArrowDown', ArrowLeft: 'ArrowLeft',
  ArrowRight: 'ArrowRight', PageUp: 'PageUp', PageDown: 'PageDown',
}

export function devicePoint(rect, w, h, event, turned) {
  const x = (event.clientX - rect.left) / rect.width
  const y = (event.clientY - rect.top) / rect.height
  return {
    w, h,
    x: Math.max(0, Math.min(w - 1, Math.floor((turned ? y : x) * w))),
    y: Math.max(0, Math.min(h - 1, Math.floor((turned ? 1 - x : y) * h))),
  }
}

// Codec alignment may change the aspect ratio slightly. A gesture keeps
// the dimensions it started with. Android checks the exact display geometry.
export function sameVideoShape(picture, width, height) {
  if ((picture.width > picture.height) !== (width > height)) return false
  const a = picture.width * height, b = width * picture.height
  return Math.abs(a - b) <= .02 * Math.min(a, b)
}

export function bindInput(canvas, send, active) {
  const fingers = new Map()
  let gesture = 0
  // All contacts share one mapping until the last lift or a layout
  // change. Raw movement never measures the DOM on its hot path.
  let mapTouch
  function captureMapping() {
    const rect = canvas.getBoundingClientRect()
    const {width, height} = canvas
    const turned = canvas.classList.contains('turned')
    return e => devicePoint(rect, width, height, e, turned)
  }

  canvas.addEventListener('pointerdown', e => {
    if (!active() || e.button !== 0 || fingers.has(e.pointerId)) return
    e.preventDefault()
    if (!document.body.classList.contains('editing')) canvas.focus({preventScroll:true})
    canvas.setPointerCapture(e.pointerId)
    if (!fingers.size) mapTouch = captureMapping()
    const finger = {id: ++gesture, seq: 0}
    fingers.set(e.pointerId, finger)
    send({type: 'down', ...finger, ...mapTouch(e)})
  })

  const motionEvent = 'onpointerrawupdate' in canvas ? 'pointerrawupdate' : 'pointermove'
  canvas.addEventListener(motionEvent, e => {
    const finger = fingers.get(e.pointerId)
    if (!finger) return
    if (!e.buttons && e.pointerType === 'mouse') return release()
    finger.seq++
    const sample = e.getCoalescedEvents?.().at(-1) || e
    send({type: 'move', ...finger, ...mapTouch(sample)})
  })

  function lift(e) {
    const finger = fingers.get(e.pointerId)
    if (!finger) return
    fingers.delete(e.pointerId)
    finger.seq++
    send({type: 'up', ...finger, ...mapTouch(e)})
  }
  canvas.addEventListener('pointerup', lift)
  // Android cancels all pointers in one gesture. An ordinary lift also
  // loses capture, but lift() has already removed that finger.
  for (const type of ['pointercancel', 'lostpointercapture']) {
    canvas.addEventListener(type, e => {
      if (fingers.has(e.pointerId)) release()
    })
  }

  canvas.addEventListener('gesturestart', e => e.preventDefault(), {passive: false})
  canvas.addEventListener('contextmenu', e => {
    e.preventDefault()
    if (active() && (e.pointerType === 'mouse' || e.button === 2)) send({type: 'key', key: 'Back'})
  })
  canvas.addEventListener('wheel', e => {
    e.preventDefault()
    if (!active()) return
    const scale = [0.01, 0.33, 3][e.deltaMode] || 0.01
    const turned = canvas.classList.contains('turned')
    const pos = devicePoint(canvas.getBoundingClientRect(), canvas.width, canvas.height, e, turned)
    send({type: 'scroll', ...pos, dx: (turned ? e.deltaY : e.deltaX) * scale, dy: (turned ? e.deltaX : -e.deltaY) * scale})
  }, {passive: false})

  window.addEventListener('keydown', e => {
    if (!active() || e.isComposing || e.ctrlKey || e.metaKey || e.altKey || document.querySelector('dialog[open]')) return
    if (document.body.classList.contains('editing') || (e.target !== canvas && e.target !== document.body)) return
    const key = keys[e.key]
    if (key) send({type: 'key', key})
    else if (/^[!-~]$/.test(e.key)) send({type: 'text', text: e.key})
    else return
    e.preventDefault()
  })

  function release() {
    if (fingers.size) send({type: 'release'})
    fingers.clear()
  }
  window.addEventListener('blur', release)
  window.addEventListener('resize', release)
  document.addEventListener('visibilitychange', () => { if (document.hidden) release() })
  return release
}
