const $ = id => document.getElementById(id)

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
  // Magnification is confined to the editor. Changing the visible section
  // reuses the decoded frame and the same DOM-to-video mapping as direct taps.
  zoom.hidden = $('composer').hidden || fit * w >= width - 1
  pan.hidden = zoom.hidden || zoom.getAttribute('aria-pressed') !== 'true'
  const reach = document.body.classList.contains('reach')
  const scale = reach ? Math.min(width * .76 / w, height * .65 / h) : pan.hidden ? fit : width / w
  const offset = (height - h * scale) * (Number(pan.value) / 1000 - .5)
  if (reach) {
    const side = $('edge').dataset.side === 'left' ? -1 : 1
    const x = Math.max(0, (width - w * scale) / 2 - 20)
    const y = Math.max(0, (height - h * scale) / 2 - 8)
    canvas.style.translate = side * x + 'px ' + y + 'px'
  } else canvas.style.translate = pan.hidden ? '' : '0 ' + offset + 'px'
  canvas.classList.toggle('turned', turn)
  canvas.style.width = Math.max(1, picture.width * scale) + 'px'
  canvas.style.height = Math.max(1, picture.height * scale) + 'px'
  const gutter = (width - w * scale) / 2
  $('tools').style.setProperty('--offset', Math.min(0, 12 - gutter) + 'px')
  // Leave space for the 44 px handle, its gap and the 144 px keypad.
  const sides = height >= 224 && gutter >= 204 && ['left','right'].every(side => {
    const safe = parseFloat(css.getPropertyValue('--' + side)) || 0
    return gutter + parseFloat(css.getPropertyValue('padding-' + side)) - safe >= 204
  })
  $('workspace').classList.toggle('side-controls', sides)
}

export function bindComposer(send, changed, refit) {
  const box = $('composer')
  const text = $('text')
  const trigger = $('keyboardButton')
  const paste = $('paste')
  const zoom = $('zoom'), pan = $('pan')
  const canvas = $('display')
  const viewport = window.visualViewport
  const body = document.body
  let composing = false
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

  function update() {
    text.style.height = 'auto'
    text.style.height = Math.min(text.scrollHeight + 2, 92) + 'px'
    paste.disabled = !text.value || composing
  }
  function close() {
    if (box.hidden) return
    composing = false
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
  text.oninput = update
  text.addEventListener('compositionstart', () => { composing = true; paste.disabled = true })
  text.addEventListener('compositionend', () => { composing = false; update() })
  text.onkeydown = event => {
    if (composing || event.isComposing) return
    if (event.key === 'Escape') close()
    else if ((event.ctrlKey || event.metaKey) && event.key === 'Enter') paste.click()
    else return
    event.preventDefault()
  }
  // Cancel only the focus transfer. Cancelling pointerdown on iOS can
  // suppress the entire tap, including the button's click.
  box.onmousedown = event => {
    if (event.target.closest('button')) event.preventDefault()
  }
  paste.onclick = () => {
    if (!text.value || composing) return
    send({type: 'paste', text: text.value})
    text.value = ''
    update()
    text.focus({preventScroll:true})
  }
  for (const button of box.querySelectorAll('[data-key]')) {
    button.onclick = () => {
      if (!composing) send({type: 'key', key: button.dataset.key})
      text.focus({preventScroll:true})
    }
  }
  $('viewport').onclick = event => { if (event.target === $('viewport')) close() }
  return {close, resetFocus() { focusY = .5 }}
}

// iOS picks a pixel-exact launch image when adding a site to the Home Screen.
// Render only the public mark on a separate canvas. The phone display and
// anything typed into the page never become part of the installed image.
async function prepareLaunch() {
  const mark = document.querySelector('.brand img')
  await mark.decode()
  const w = Math.min(screen.width, screen.height), h = Math.max(screen.width, screen.height)
  const scale = devicePixelRatio
  const canvas = document.createElement('canvas')
  for (const [orientation, width, height] of [['portrait', w, h], ['landscape', h, w]]) {
    canvas.width = Math.round(width * scale)
    canvas.height = Math.round(height * scale)
    const ctx = canvas.getContext('2d', {alpha:false})
    ctx.scale(scale, scale)
    const mist = ctx.createLinearGradient(0, 0, 0, height * .83)
    mist.addColorStop(0, '#e2f7f0')
    mist.addColorStop(1, '#ffffff')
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

  const installed = matchMedia('(display-mode: standalone)').matches || navigator.standalone
  $('install').hidden = installed || !/iPhone|iPod/.test(navigator.userAgent)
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
