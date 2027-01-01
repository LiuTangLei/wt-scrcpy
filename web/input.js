// Up to one 48 ms window at 120 Hz. The wire format reserves six slots.
export const maxTrail = 6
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
  const viewport = canvas.parentElement
  let gesture = 0
  // All contacts share the first press's mapping. Raw movement never
  // measures the DOM, even if the encoder changes resolution mid-swipe.
  let rect, width, height, turned
  function mapTouch(e) {
    return devicePoint(rect, width, height, e, turned)
  }
  function checkMapping() {
    if (!fingers.size) return
    const next = canvas.getBoundingClientRect()
    if (turned !== canvas.classList.contains('turned') || next.left !== rect.left || next.top !== rect.top ||
        next.width !== rect.width || next.height !== rect.height) release()
  }

  canvas.addEventListener('pointerdown', e => {
    if (!active() || e.button !== 0 || fingers.has(e.pointerId)) return
    e.preventDefault()
    if (document.activeElement !== canvas && !document.body.classList.contains('editing')) canvas.focus({preventScroll:true})
    canvas.setPointerCapture(e.pointerId)
    if (!fingers.size) {
      rect = canvas.getBoundingClientRect()
      width = canvas.width
      height = canvas.height
      turned = canvas.classList.contains('turned')
      // Once a gesture starts on Android the handle yields to every
      // additional contact, even a thumb landing on its visible edge.
      viewport.classList.add('touching')
    }
    const finger = {id: ++gesture, seq: 0, recent: []}
    fingers.set(e.pointerId, finger)
    send({type: 'down', id:finger.id, seq:0, ...mapTouch(e), atMs:Math.round(e.timeStamp) >>> 0}, e.timeStamp)
  })

  // Keep a short trail of actual samples. A faster packet or a lift can
  // cover a gap without waiting for the missing datagram. A coalesced
  // batch still results in just one message to the media worker.
  function point(finger, e, type) {
    const at = Math.round(e.timeStamp)
    const pos = mapTouch(e)
    const seq = ++finger.seq
    if (type) {
      const trail = []
      for (const {x, y, time} of finger.recent) {
        const age = at - time
        if (age < 0 || age > 48) break
        trail.push({x, y, age})
      }
      send({type, id:finger.id, seq, ...pos, atMs:at >>> 0, trail}, e.timeStamp)
    }
    if (type !== 'up') {
      finger.recent.unshift({x:pos.x, y:pos.y, time:at})
      if (finger.recent.length > maxTrail) finger.recent.pop()
    }
  }

  const motionEvent = 'onpointerrawupdate' in canvas ? 'pointerrawupdate' : 'pointermove'
  canvas.addEventListener(motionEvent, e => {
    const finger = fingers.get(e.pointerId)
    if (!finger) return
    if (!e.buttons && e.pointerType === 'mouse') return release()
    const samples = e.getCoalescedEvents?.()
    if (samples?.length) {
      for (let i = Math.max(0, samples.length - 1 - maxTrail); i < samples.length - 1; i++) point(finger, samples[i])
    }
    point(finger, samples?.at(-1) || e, 'move')
  })

  function lift(e) {
    const finger = fingers.get(e.pointerId)
    if (!finger) return
    fingers.delete(e.pointerId)
    if (!fingers.size) viewport.classList.remove('touching')
    point(finger, e, 'up')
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
    if (active() && (e.pointerType === 'mouse' || e.button === 2)) send({type: 'key', key: 'Back'}, e.timeStamp)
  })
  canvas.addEventListener('wheel', e => {
    e.preventDefault()
    if (!active()) return
    const scale = [0.01, 0.33, 3][e.deltaMode] || 0.01
    const turned = canvas.classList.contains('turned')
    const pos = devicePoint(canvas.getBoundingClientRect(), canvas.width, canvas.height, e, turned)
    send({type: 'scroll', ...pos, dx: (turned ? e.deltaY : e.deltaX) * scale, dy: (turned ? e.deltaX : -e.deltaY) * scale}, e.timeStamp)
  }, {passive: false})

  window.addEventListener('keydown', e => {
    if (!active() || e.isComposing || e.ctrlKey || e.metaKey || e.altKey || document.querySelector('dialog[open]')) return
    if (document.body.classList.contains('editing') || (e.target !== canvas && e.target !== document.body)) return
    const key = keys[e.key]
    if (key) send({type: 'key', key}, e.timeStamp)
    else if (/^[!-~]$/.test(e.key)) send({type: 'text', text: e.key}, e.timeStamp)
    else return
    e.preventDefault()
  })

  function release() {
    if (!fingers.size) return
    send({type: 'release'})
    fingers.clear()
    viewport.classList.remove('touching')
  }
  window.addEventListener('blur', release)
  document.addEventListener('visibilitychange', () => { if (document.hidden) release() })
  return {release, checkMapping}
}
