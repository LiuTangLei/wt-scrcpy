const $ = id => document.getElementById(id)

// Local zoom uses only CSS geometry on the existing video surface. The
// navigator is the sole pan target. All fingers on the picture keep their
// usual Android meaning, including a two-finger pinch.
const lens = {scale: 1, x: .5, y: .5}
const unit = v => Math.min(1, Math.max(0,v))

function shift(canvas) {
  canvas.style.translate = lens.dx * (.5 - lens.x) + 'px ' + lens.dy * (.5 - lens.y) + 'px'
  const frame = $('lensFrame')
  frame.style.left = lens.x * (1 - lens.w) * 100 + '%'
  frame.style.top = lens.y * (1 - lens.h) * 100 + '%'
}

function layoutLens(canvas, width, height, w, h) {
  lens.dx = Math.max(0, w - width)
  lens.dy = Math.max(0, h - height)
  lens.w = Math.min(1, width / w)
  lens.h = Math.min(1, height / h)
  const map = $('lensMap'), frame = $('lensFrame')
  map.style.width = Math.max(44, Math.min(108,108*w/h)) + 'px'
  map.style.height = Math.max(44, Math.min(108,108*h/w)) + 'px'
  frame.style.width = lens.w * 100 + '%'
  frame.style.height = lens.h * 100 + '%'
  shift(canvas)
}

export function bindLens(refit, controls) {
  const map = $('lensMap'), canvas = $('display'), panel = $('lens')
  let drag
  function set(scale) {
    drag = null
    if (scale === 1) lens.x = lens.y = .5
    lens.scale = scale
    panel.hidden = scale === 1
    $('lensButton').setAttribute('aria-pressed', String(!panel.hidden))
    $('lensScale').textContent = scale + '×'
    refit()
    controls(!panel.hidden)
  }
  $('lensScale').onclick = () => set(lens.scale === 2 ? 3 : lens.scale === 3 ? 1.5 : 2)
  $('lensClose').onclick = () => { set(1); canvas.focus({preventScroll:true}) }
  function move(e) {
    const {rect, dx, dy} = drag
    if (lens.w < 1) lens.x = unit(((e.clientX - rect.left) / rect.width - dx) / (1 - lens.w))
    if (lens.h < 1) lens.y = unit(((e.clientY - rect.top) / rect.height - dy) / (1 - lens.h))
    shift(canvas)
  }
  map.onpointerdown = e => {
    if (!e.isPrimary || e.button !== 0 || drag) return
    e.preventDefault()
    map.setPointerCapture(e.pointerId)
    const rect = map.getBoundingClientRect()
    const x = (e.clientX - rect.left) / rect.width - lens.x * (1 - lens.w)
    const y = (e.clientY - rect.top) / rect.height - lens.y * (1 - lens.h)
    // Grab the frame at the point of contact. A tap outside it centers
    // the visible region on the requested part of the screen.
    const inside = x >= 0 && x <= lens.w && y >= 0 && y <= lens.h
    drag = {id:e.pointerId, rect, dx:inside ? x : lens.w/2, dy:inside ? y : lens.h/2}
    if (!inside) move(e)
  }
  map.onpointermove = e => { if (e.pointerId === drag?.id) move(e) }
  map.onpointerup = map.onpointercancel = map.onlostpointercapture = e => {
    if (e.pointerId !== drag?.id) return
    if (e.type === 'pointerup') move(e)
    drag = null
    if (!panel.hidden) controls(true)
  }
  map.onkeydown = e => {
    const step = e.shiftKey ? .025 : .1
    if (e.key === 'ArrowLeft') lens.x = unit(lens.x - step)
    else if (e.key === 'ArrowRight') lens.x = unit(lens.x + step)
    else if (e.key === 'ArrowUp') lens.y = unit(lens.y - step)
    else if (e.key === 'ArrowDown') lens.y = unit(lens.y + step)
    else if (e.key === 'Enter' || e.key === ' ') lens.x = lens.y = .5
    else return
    e.preventDefault()
    shift(canvas)
  }
  return {
    get dragging() { return Boolean(drag) },
    remember() {
      const {scale, x, y} = lens
      return () => {
        lens.x = x
        lens.y = y
        set(scale)
      }
    },
    toggle() { set(panel.hidden ? 2 : 1) },
    close() { if (!panel.hidden) set(1) },
  }
}

// Rotate only the presentation layer. The video buffer and scrcpy's coordinate
// system keep their original dimensions. Opening the keyboard must not rotate it.
export function layoutDisplay(canvas, picture) {
  const area = $('viewport')
  const css = getComputedStyle(area)
  const width = area.clientWidth - parseFloat(css.paddingLeft) - parseFloat(css.paddingRight)
  const height = area.clientHeight - parseFloat(css.paddingTop) - parseFloat(css.paddingBottom)
  const turn = $('turn').checked && (picture.width > picture.height) !== matchMedia('(orientation: landscape)').matches
  const w = turn ? picture.height : picture.width
  const h = turn ? picture.width : picture.height
  const zoom = $('zoom'), pan = $('pan')
  const fit = Math.min(width / w, height / h)
  // The text editor has its own width-fit mode, centered on the last tap.
  zoom.hidden = $('composer').hidden || fit * w >= width - 1
  pan.hidden = zoom.hidden || zoom.getAttribute('aria-pressed') !== 'true'
  const reach = document.body.classList.contains('reach')
  const scale = reach ? Math.min(width * .76 / w, height * .65 / h) : pan.hidden ? fit * lens.scale : width / w
  // Keep one scale on both axes, including local rotation. The background
  // occupies the unused space but never changes the touch rectangle.
  const shownWidth = w * scale
  const shownHeight = h * scale
  const ambient = $('ambient')
  ambient.classList.toggle('turned', turn)
  ambient.style.width = (turn ? area.clientHeight : area.clientWidth) + 'px'
  ambient.style.height = (turn ? area.clientWidth : area.clientHeight) + 'px'
  const offset = (height - shownHeight) * (Number(pan.value) / 1000 - .5)
  if (lens.scale > 1) {
    layoutLens(canvas, width, height, shownWidth, shownHeight)
  } else if (reach) {
    const side = $('edge').dataset.side === 'left' ? -1 : 1
    // Leave the handle entirely in the gutter for one-handed use.
    const x = Math.max(0, (width - shownWidth) / 2 - 44)
    const y = Math.max(0, (height - shownHeight) / 2 - 8)
    canvas.style.translate = side * x + 'px ' + y + 'px'
  } else if (document.body.matches('.immersive:not(.editing)')) {
    // The grid centers the rotated and unrotated canvas alike. Move its
    // visible top edge to the start of the usable viewport.
    canvas.style.translate = '0 ' + (shownHeight - height) / 2 + 'px'
  } else canvas.style.translate = pan.hidden ? '' : '0 ' + offset + 'px'
  canvas.classList.toggle('turned', turn)
  canvas.style.width = Math.max(1, turn ? shownHeight : shownWidth) + 'px'
  canvas.style.height = Math.max(1, turn ? shownWidth : shownHeight) + 'px'
  const gutter = (width - shownWidth) / 2
  $('tools').style.setProperty('--offset', Math.min(0, 12 - gutter) + 'px')
  // In edge-to-edge mode a cutout can still occupy part of a gutter.
  const inset = side => parseFloat(css.getPropertyValue('--' + side)) || 0
  const space = gutter + Math.min(parseFloat(css.paddingLeft) - inset('left'), parseFloat(css.paddingRight) - inset('right'))
  const usable = area.clientHeight - inset('top') - inset('bottom')
  // The keypad leaves 44px for the handle. When zoomed in, a single
  // column leaves the opposite gutter for the map and sound controls.
  const workspace = $('workspace')
  workspace.classList.toggle('side-controls', lens.scale === 1 && usable >= 224 && space >= 204)
  workspace.classList.toggle('dock-lens', lens.scale > 1 && usable >= 320 && space >= 104)
}

export function bindComposer(send, changed, refit, notify) {
  const box = $('composer')
  const text = $('text')
  const trigger = $('keyboardButton')
  const paste = $('paste'), keys = box.querySelectorAll('[data-key]')
  const zoom = $('zoom'), pan = $('pan')
  const canvas = $('display')
  const viewport = window.visualViewport
  const body = document.body
  let composing = false, paused = false, edited = false
  let sequence = 0, pending = 0
  let focusY = .5

  canvas.addEventListener('pointerdown', event => {
    if (event.isPrimary && box.hidden) {
      const bounds = canvas.getBoundingClientRect()
      focusY = (event.clientY - bounds.top) / bounds.height
    }
  })
  function magnify(on) {
    zoom.setAttribute('aria-pressed', String(on))
    zoom.querySelector('use').setAttribute('href', on ? '#zoomOut' : '#zoomIn')
    pan.value = String(Math.round(focusY * 1000))
    refit()
  }
  zoom.onclick = () => magnify(pan.hidden)
  pan.oninput = refit
  pan.onchange = () => text.focus({preventScroll:true})

  function place() {
    if (!viewport || !body.classList.contains('live')) return
    if (box.hidden) {
      // Returning to portrait can leave WebKit scrolled by a status-bar
      // height. The remote surface itself never needs to scroll.
      if (viewport.scale === 1 && window.scrollY > 0) window.scrollTo(0, 0)
      return
    }
    body.style.setProperty('--view-height', viewport.height + 'px')
    body.style.setProperty('--view-top', viewport.offsetTop + 'px')
    body.classList.toggle('software-keyboard', innerHeight - viewport.height > 100)
  }
  viewport?.addEventListener('resize', place)
  viewport?.addEventListener('scroll', place)
  window.addEventListener('scroll', place)

  function updateSend() {
    paste.disabled = paused || !text.value || composing || Boolean(pending)
  }
  function update() {
    text.style.height = 'auto'
    text.style.height = Math.min(text.scrollHeight + 2, 92) + 'px'
    updateSend()
  }
  function close() {
    if (box.hidden) return
    composing = false
    pending = 0
    paste.removeAttribute('aria-busy')
    text.blur()
    text.value = ''
    paste.disabled = true
    box.hidden = true
    focusY = .5
    trigger.setAttribute('aria-expanded', 'false')
    body.classList.remove('editing', 'software-keyboard')
    body.style.removeProperty('--view-height')
    body.style.removeProperty('--view-top')
    place()
    magnify(false)
    changed(false)
  }

  trigger.onclick = () => {
    box.hidden = false
    trigger.setAttribute('aria-expanded', 'true')
    body.classList.add('editing')
    changed(true)
    place()
    update()
    // iOS only opens the software keyboard in the original activation event.
    text.focus({preventScroll:true})
  }
  $('done').onclick = close
  text.oninput = () => { edited = true; update() }
  text.addEventListener('compositionstart', () => { composing = true; paste.disabled = true })
  text.addEventListener('compositionend', () => { composing = false; update() })
  text.onkeydown = event => {
    if (composing || event.isComposing) return
    if (event.key === 'Escape') close()
    else if ((event.ctrlKey || event.metaKey) && event.key === 'Enter') submit(event)
    else return
    event.preventDefault()
  }
  // Cancel only the focus transfer. Cancelling pointerdown on iOS can
  // suppress the entire tap, including the button's click.
  box.onmousedown = event => {
    if (event.target.closest('button')) event.preventDefault()
  }
  paste.onclick = submit
  function submit(event) {
    if (paste.disabled) return
    if (!send({type: 'paste', id:++sequence, text: text.value}, event.timeStamp)) return
    // Only one paste can be outstanding. Never retry automatically or
    // erase edits made while the host is writing to scrcpy.
    pending = sequence
    edited = false
    paste.disabled = true
    paste.setAttribute('aria-busy','true')
    text.focus({preventScroll:true})
  }
  for (const button of keys) {
    button.onclick = event => {
      if (!composing) send({type: 'key', key: button.dataset.key}, event.timeStamp)
      text.focus({preventScroll:true})
    }
  }
  $('viewport').onclick = event => { if (event.target === $('viewport')) close() }
  return {
    close,
    resetFocus() { focusY = .5 },
    receipt({id, accepted}) {
      if (!pending || id !== pending) return
      pending = 0
      paste.removeAttribute('aria-busy')
      if (!accepted) notify('文字未发送，请核对草稿后再试')
      else if (!edited && !composing) text.value = ''
      update()
    },
    pause(on) {
      paused = on
      for (const button of keys) button.disabled = on
      updateSend()
    },
  }
}

// iOS picks a pixel-exact launch image when adding a site to the Home Screen.
// Render only the public mark on a separate canvas. The phone display and
// anything typed into the page never become part of the installed image.
async function prepareLaunch() {
  const mark = document.querySelector('.brand img')
  await mark.decode()
  const w = Math.min(screen.width, screen.height), h = Math.max(screen.width, screen.height)
  const scale = devicePixelRatio
  const dark = matchMedia('(prefers-color-scheme: dark)').matches
  const canvas = document.createElement('canvas')
  for (const [orientation, width, height] of [['portrait', w, h], ['landscape', h, w]]) {
    canvas.width = Math.round(width * scale)
    canvas.height = Math.round(height * scale)
    const ctx = canvas.getContext('2d', {alpha:false})
    ctx.scale(scale, scale)
    const mist = ctx.createLinearGradient(0, 0, 0, height * .83)
    mist.addColorStop(0, dark ? '#103232' : '#e2f7f0')
    mist.addColorStop(1, dark ? '#0b161b' : '#ffffff')
    ctx.fillStyle = mist
    ctx.fillRect(0, 0, width, height)
    ctx.drawImage(mark, width / 2 - 38, height / 2 - 38, 76, 76)
    const link = document.createElement('link')
    link.rel = 'apple-touch-startup-image'
    link.media = 'screen and (device-width: ' + w + 'px) and (device-height: ' + h +
      'px) and (-webkit-device-pixel-ratio: ' + scale + ') and (orientation: ' + orientation + ')'
    link.href = canvas.toDataURL('image/png')
    document.head.append(link)
  }
  canvas.width = canvas.height = 1
}

export function bindDialogs(onClose) {
  for (const dialog of document.querySelectorAll('dialog')) {
    dialog.querySelector('.close').onclick = () => dialog.close()
    // Do not dismiss if a selection began inside and ended on the backdrop.
    function outside(event) {
      const r = dialog.getBoundingClientRect()
      return event.clientX < r.left || event.clientX >= r.right || event.clientY < r.top || event.clientY >= r.bottom
    }
    let backdrop = false
    dialog.onpointerdown = event => { backdrop = event.target === dialog && outside(event) }
    dialog.onclick = event => {
      if (backdrop && event.target === dialog && outside(event)) dialog.close()
    }
    dialog.onclose = () => {
      if (!document.querySelector('dialog[open]')) onClose()
    }
  }

  const more = $('moreDialog')
  const bar = more.querySelector('.sheet-title')
  let start
  bar.onpointerdown = event => {
    if (!event.isPrimary || event.button !== 0 || event.target.closest('button')) return
    bar.setPointerCapture(event.pointerId)
    start = {id: event.pointerId, y: event.clientY}
  }
  bar.onpointermove = event => {
    if (start?.id === event.pointerId) more.style.translate = '0 ' + Math.max(0, event.clientY - start.y) + 'px'
  }
  bar.onpointerup = bar.onpointercancel = bar.onlostpointercapture = event => {
    if (start?.id !== event.pointerId) return
    if (event.type === 'pointerup' && event.clientY - start.y > 70) more.close()
    start = null
    more.style.removeProperty('translate')
  }

  const installed = matchMedia('(display-mode: standalone), (display-mode: fullscreen)').matches || navigator.standalone
  const iPhone = /iPhone|iPod/.test(navigator.userAgent)
  if (iPhone) {
    const body = document.body
    if (installed) body.classList.add('ios-home')
    const visible = window.visualViewport
    function measureWindow() {
      if (document.hidden || visible?.scale !== 1) return
      const height = Math.min(innerHeight, visible.height)
      if (height <= 0) return
      if (installed) {
        const top = parseFloat(getComputedStyle(document.documentElement).getPropertyValue('--top'))
        body.classList.toggle('under-status', top > 0)
      }
      body.style.setProperty('--visible-height', height + 'px')
    }
    measureWindow()
    // WebKit can restore a Home Screen window or move its visual viewport
    // after dismissal of the keyboard without a window resize.
    $('display').addEventListener('focus', measureWindow)
    document.addEventListener('visibilitychange', measureWindow)
    window.addEventListener('pageshow', measureWindow)
    window.addEventListener('resize', measureWindow)
    visible?.addEventListener('resize', measureWindow)
    visible?.addEventListener('scroll', measureWindow)
  }
  $('iosGameHelp').hidden = !iPhone
  $('install').hidden = installed || !iPhone
  $('installGuide').hidden = Boolean(installed)
  if (!$('install').hidden && navigator.standalone === false) {
    // Keep PNG encoding out of the first paint and out of the remote session.
    requestAnimationFrame(() => setTimeout(() => {
      if (!document.body.matches('.busy,.live')) prepareLaunch().catch(() => {})
    }, 0))
  }
  $('install').onclick = $('help').onclick = $('gestureGuide').onclick = () => {
    more.close()
    $('guideDialog').showModal()
    $('guideDialog').scrollTop = 0
  }
}
