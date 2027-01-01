import { targetReader, adjustmentLabels } from './health.js'
import { t } from './locale.js'

const $ = id => document.getElementById(id)
const ms = x => x == null ? '–' : x + ' ms'

export function resultOf(values) {
  if (!values.length) return null
  const times = [...values].sort((a,b) => a-b)
  const mid = times.length >> 1
  const median = (times[mid] + times[(times.length-1) >> 1]) / 2
  return {median: Math.round(median), max: times.at(-1)}
}

// Pointer event stamps and performance.now() share the page's clock.
// Some privacy settings can suppress the stamp, so label those runs.
export function touchSample(stamp, start, draw, seen) {
  const timed = stamp > 0 && stamp <= start + 1
  const point = timed ? Math.min(start, stamp) : start
  const totalMs = Math.round(seen - point)
  const queued = Math.round(start - point)
  const drawn = Math.max(queued, Math.min(totalMs, Math.round(draw - point)))
  return {dispatchMs:timed ? queued : null, drawMs:drawn-queued, commitMs:totalMs-drawn, totalMs}
}

function advice(s) {
  if (s.values.length < 4) return '正在采样，操作手机后可看到更多数据。'
  if (s.device50 > 65) return '设备到中继耗时较长，检查手机上行或换更近的中继。'
  if (s.p95 - s.p50 > 45) return '网络时延波动较大，请检查上行占用和 Wi-Fi 信号。'
  if (s.p50 >= 100) return '控制往返较慢，建议缩短网络路径。'
  if (s.draw95 > s.p50 / 2 + 80) return '画面传输或解码耗时较长，试试流畅画质或更换编码。'
  return '最近的控制往返较稳定。'
}

function xPosition(i, count) {
  return count < 2 ? 300 : Math.round(5 + 295 * i / (count - 1))
}

function drawChart(values) {
  const peak = Math.max(20, ...values)
  const heights = values.map(rtt => 58 - Math.round(52 * rtt / peak))
  const points = heights.map((y,i) => [xPosition(i, heights.length), y].join(','))
  $('trend').setAttribute('points', points.join(' '))
  $('latest').setAttribute('cy', heights.at(-1) ?? -12)
  $('sampleWindow').textContent = t('控制往返') + ' · ' + values.length + ' / 30'
  $('latestRtt').textContent = ms(values.at(-1))
}

function drawMotion(points, report) {
  const peak = Math.max(60, ...points.map(p => Math.max(p.source || 0, p.drawn)))
  const y = v => 75 - Math.round(v * 68 / peak)
  const x = i => xPosition(i, points.length)
  const series = name => points.map((p,i) => {
    if (p[name] == null) return ''
    // Break the line when a heartbeat is missing.
    const cmd = points[i-1]?.[name] == null ? 'M' : 'L'
    return cmd + x(i) + ' ' + y(p[name])
  }).join('')
  $('captureTrend').setAttribute('d', series('source'))
  $('drawTrend').setAttribute('d', series('drawn'))
  $('changeMarks').setAttribute('d', report ? points.map((p,i) => p.adjustments ? 'M' + (x(i)-2) + ' 2h4' : '').join('') : '')
  $('slowMarks').setAttribute('d', report ? points.map((p,i) => p.over100Ms ? 'M' + x(i) + ' 79h.1' : '').join('') : '')
  const range = $('motionRange')
  range.hidden = !report
  if (report) range.max = points.length - 1
  $('gapPick').hidden = !report || report.longestMs == null
  $('motionWindow').hidden = !$('gapPick').hidden
  return i => {
    const cursor = $('sampleCursor')
    cursor.toggleAttribute('hidden', i < 0)
    if (i < 0) return
    cursor.setAttribute('transform', 'translate(' + x(i) + ' 0)')
    cursor.querySelector('circle').setAttribute('cy', y(points[i].drawn))
  }
}

// A sustained source plateau with matching draws is worth investigating.
// Idle seconds and a slow decoder alone say nothing about Android refresh.
export function sourceNear60(points, fpsLimit) {
  if (fpsLimit !== 120 || points.some(p => p.source > 65)) return false
  let steady = 0
  for (const p of points) {
    if (p.source >= 56 && Math.abs(p.drawn - p.source) <= 4 && !p.over100Ms && !p.adjustments) {
      steady += p.durationMs
      if (steady >= 2800) return true
    } else steady = 0
  }
  return false
}

function showMotion(session, report, index) {
  const points = report?.cadence ?? session.metrics.cadence
  const sample = report?.cadence[index]
  const latest = sample ?? report ?? points.at(-1)
  const seconds = Math.round(points.reduce((sum,p) => sum + p.durationMs, 0) / 1000)
  const limit = report || session.metrics.limits
  const reason = adjustmentLabels[(sample ?? limit)?.lastAdjustment]
  $('changeLabel').hidden = $('changeReason').hidden = !limit?.changes
  $('changeLabel').textContent = t(sample ? '本段最后调整' : '最近调整')
  $('changeReason').textContent = reason ? t(reason) : '–'
  $('limitLabel').textContent = t(sample ? '控制往返' : '调整次数')
  $('queueLabel').textContent = t(report && !sample ? '采集排队 · 中位' : '采集排队估计')
  $('runUpdates').textContent = latest?.updated == null ? '–' : latest.updated + ' FPS'
  $('sourceNote').hidden = Boolean(sample) || !sourceNear60(report ? points : points.slice(-8), session.fpsLimit)
  // A worker animation callback can see one of several completed draws.
  // Explain a sustained difference only on a completed motion run.
  $('refreshNote').hidden = !report || Boolean(sample) || !(report.drawn >= 90 && report.updated > 0 && report.updated < report.drawn * .75)
  $('runMaxLabel').hidden = $('runMax').hidden = !report || Boolean(sample)
  $('runGapsLabel').hidden = $('runGaps').hidden = report?.audioUnderruns == null
  if (report?.audioUnderruns != null) {
    const longest = sample ? sample.longestAudioGap?.durationMs ?? 0 : report.longestAudioGapMs
    $('runGaps').textContent = latest.audioUnderruns + ' / ' + ms(longest)
  }
  const gap = sample?.longestFrameGap
  $('framePair').hidden = !gap
  $('motionHelp').hidden = Boolean(gap)
  if (gap) {
    $('pairAt').textContent = t('最长间隔出现在 {time} 秒').replace('{time}', (gap.observedMs / 1000).toFixed(1))
    $('hostGap').textContent = ms(gap.hostMs)
    $('receiveGap').textContent = ms(gap.receiveMs)
    $('drawGap').textContent = ms(gap.drawMs)
  } else {
    $('motionHelp').textContent = !report ? t('点「测 30 秒」，再触碰画面开始。可滑动任意应用或点安卓版的流畅度测试。画面静止时帧率会下降。') :
      sample ? t('这段时间内没有相邻两帧的间隔数据。') :
      report.changes ? t('拖动曲线查看每秒详情。蓝线段标出收到画质调整的时段，橙点标出超过 100 ms 的绘制间隔。') :
      t('拖动曲线查看每秒详情。橙点标出绘制间隔超过 100 ms 的时段，画面静止也会产生长间隔。')
  }
  let title = t(report ? '30 秒均值' : '实时数据')
  if (report) {
    if (sample) {
      const end = points.slice(0, index + 1).reduce((sum,p) => sum + p.durationMs, 0)
      title = Math.round((end - sample.durationMs) / 100) / 10 + '–' + Math.round(end / 100) / 10 + ' s'
    }
    $('gapPick').textContent = t(sample ? '回到均值' : '定位最长间隔')
    // Give the summary its own step. A keyboard or VoiceOver increment
    // from the summary must reach the very first sample.
    $('motionRange').value = index
    const description = title + ' · ' + latest.drawn + ' FPS'
    const value = gap ? description + ' · ' + t('最长绘制间隔') + ' ' + ms(gap.drawMs) : description
    $('motionRange').setAttribute('aria-valuetext', sample && reason ? value + ' · ' + t(reason) : value)
    $('runMax').textContent = ms(report.longestMs)
  }
  $('motionMode').querySelector('span').textContent = title
  for (const [id, field] of [['sourceFps','source'],['inFps','received'],['decodedFps','decoded'],['drawFps','drawn']]) {
    $(id).textContent = latest?.[field] ?? '–'
  }
  $('motionWindow').textContent = seconds + ' s'
  $('targetActual').textContent = latest?.targetBps ?
    +(latest.targetBps / 1e6).toFixed(2) + ' / ' + latest.mbps + ' Mbps' : '–'
  $('motionEdges').textContent = latest?.drawnEdge ? (latest.longEdge ?? '–') + ' / ' + latest.drawnEdge + ' px' : '–'
  $('limitChanges').textContent = sample ? ms(sample.rttMs) : limit?.changes ?? '–'
  $('captureQueue').textContent = ms(latest?.captureQueueMs)
  $('gapTail').textContent = ms(latest?.p95Ms)
  $('slowGaps').textContent = sample ? sample.over100Ms :
    points.reduce((sum,p) => sum+p.over100Ms,0) + ' / ' + seconds + ' s'
}

export function bindInsights({canvas, getSession, release, prepare, openInfo}) {
  const badge = $('motionBadge'), done = $('motionResult'), measure = $('measureMotion')
  let frozen = false, recording = false, report, fade
  let selected = -1, drawnReport, drawnIndex, moveCursor
  const panel = $('healthPanel')
  const info = $('infoDialog'), result = $('responseDialog')
  const hud = $('touchTrial'), begin = $('beginTrial')
  let checking = false
  let samples = [], missed = 0, read, color, started, stamp, drawnAt, timer, tick
  const totals = () => samples.map(s => s.totalMs)

  function update() {
    const session = getSession()
    if (!session || !info.open) return
    if (!$('motionPanel').hidden) {
      // Live stats arrive every second. Leave the frozen graph under
      // the user's finger alone, including while the next sample arrives.
      if (frozen && report === drawnReport && selected === drawnIndex) return
      const result = frozen ? report : null
      if (!result || result !== drawnReport) {
        moveCursor = drawMotion(result?.cadence ?? session.metrics.cadence, result)
        drawnReport = result
      }
      drawnIndex = result ? selected : -1
      moveCursor(drawnIndex)
      $('motionMode').hidden = !report
      $('motionSwitch').textContent = t(frozen ? '看实时' : '看结果')
      return showMotion(session, result, drawnIndex)
    }
    if (panel.hidden) return
    const s = session.metrics.link
    $('medianRtt').textContent = ms(s.p50)
    $('tailRtt').textContent = ms(s.p95)
    $('firstFrameTime').textContent = ms(session.metrics.startup?.firstFrameMs)
    $('drawTime').textContent = s.samples ? s.draw50 + ' / ' + ms(s.draw95) : '–'
    $('audioQueue').textContent = $('soundInfo').textContent.replace(' · 48 kHz', '')
    const sound = session.metrics.audio
    $('audioGaps').hidden = $('audioGapLabel').hidden = sound?.underruns == null
    $('audioGaps').textContent = sound?.underruns == null ? '' : sound.underruns + ' / ' + ms(sound.longestGapMs)
    $('repairs').textContent = session.metrics.repairs
    $('touchReading').textContent = ms(resultOf(totals())?.median)
    $('advice').textContent = t(advice(s))
    drawChart(s.values)
  }

  function hint(text, countdown = '') {
    clearTimeout(fade)
    done.hidden = true
    badge.hidden = !text && !countdown
    badge.querySelector('span').textContent = text ? t(text) : ''
    badge.querySelector('b').textContent = countdown
  }

  function cancelMeasurement() {
    hint()
    if (!recording) return
    recording = false
    getSession()?.measure(null)
    measure.textContent = t('测 30 秒')
  }
  document.addEventListener('visibilitychange', () => {
    if (document.hidden) cancelMeasurement()
  })
  const range = $('motionRange')
  // iOS sliders can require grabbing the invisible thumb. Keep the
  // native control for keyboard and assistive input, and let a finger
  // start anywhere on the plot, even far from the current selection.
  const plot = range.parentElement
  let bounds
  function seek(index) {
    if (index === selected) return
    selected = index
    update()
  }
  range.oninput = () => seek(range.valueAsNumber)
  plot.onpointerdown = e => {
    if (range.hidden || !e.isPrimary || e.button !== 0) return
    bounds = plot.getBoundingClientRect()
    plot.setPointerCapture(e.pointerId)
    range.focus({preventScroll:true})
    scrub(e)
  }
  function scrub(e) {
    if (range.hidden || !e.isPrimary || !plot.hasPointerCapture(e.pointerId)) return
    // Match the plotted sample centers in the SVG viewBox.
    const x = (e.clientX - bounds.left) * 304 / bounds.width
    const fraction = Math.min(1, Math.max(0, (x - 5) / 295))
    seek(Math.round(fraction * Number(range.max)))
  }
  plot.onpointermove = plot.onpointerup = scrub
  $('gapPick').onclick = () => {
    $('motionReadings').scrollTop = 0
    selected = selected < 0 ? report.cadence.findIndex(p => p.longestFrameGap?.drawMs === report.longestMs) : -1
    update()
  }
  $('motionSwitch').onclick = () => {
    $('motionReadings').scrollTop = 0
    selected = -1
    frozen = !frozen
    update()
  }
  measure.onclick = () => {
    if (recording) return cancelMeasurement()
    const active = getSession()
    if (!active?.streaming || active.blocked) return
    prepare()
    recording = true
    frozen = false
    measure.textContent = t('取消测量')
    hint('触碰画面开始 · 30 秒')
    active.measure(msg => {
      if (!recording || active !== getSession()) return
      if (!msg.report) return hint('', msg.left + ' s')
      selected = -1
      report = msg.report
      recording = false
      frozen = true
      measure.textContent = t('测 30 秒')
      hint()
      done.hidden = false
      fade = setTimeout(() => {
        if (!done.matches(':focus-visible,:active')) done.hidden = true
      }, 5500)
      update()
    })
  }

  const tabs = [...info.querySelectorAll('.info-switch button')]
  function select(tab) {
    for (const button of tabs) {
      button.setAttribute('aria-pressed', String(tab === button))
      $(button.getAttribute('aria-controls')).hidden = tab !== button
    }
    info.setAttribute('aria-labelledby', tab.id)
    $(tab.getAttribute('aria-controls')).scrollTop = 0
    if (tab === $('motionTab')) $('motionReadings').scrollTop = 0
    update()
  }
  done.onclick = () => {
    hint()
    frozen = true
    selected = -1
    select($('motionTab'))
    openInfo()
  }
  for (const button of tabs) button.onclick = () => select(button)
  $('motionSave').onclick = $('saveStats').onclick = () => {
    const session = getSession()
    if (!session) return
    const {metrics} = session
    // An allowlist, never credentials, device metadata, a URL or frame data.
    const stats = {
      timeUTC: new Date().toISOString(), relay: session.relay, codec: $('videoFormat').textContent,
      encoderKind: session.encoderKind, width: canvas.width, height: canvas.height, fpsLimit: session.fpsLimit,
      received: metrics.received, decoded: metrics.decoded, drawn: metrics.frames, repairs: metrics.repairs,
      audioQueuedMs: metrics.audio?.queuedMs, audioDropped: metrics.audio?.dropped,
      audioDropReasons: metrics.audio?.dropReasons,
      audioDatagramBytes: metrics.audio?.packetBytes, audioRecovered: metrics.audio?.recovered,
      audioUnderruns: metrics.audio?.underruns, audioShortenedMs: metrics.audio?.shortenedMs,
      audioExtendedMs: metrics.audio?.extendedMs,
      encoderChanges: metrics.limits?.changes, lastAdjustment: metrics.limits?.lastAdjustment,
      abandonedGroups: metrics.limits?.drops, cadence: metrics.cadence, motionTest: report,
      startup: metrics.startup, longestAudioGapMs: metrics.audio?.longestGapMs,
      linkMs: metrics.link, touch: samples, touchTimeouts: missed,
    }
    const url = URL.createObjectURL(new Blob([JSON.stringify(stats,null,2)], {type:'application/json'}))
    const a = document.createElement('a')
    a.href = url
    a.download = 'wt-scrcpy-stats.json'
    a.click()
    setTimeout(() => URL.revokeObjectURL(url), 30000)
  }

  function updateTrialAction() {
    const locked = getSession()?.locked
    begin.disabled = checking || Boolean(locked)
    begin.textContent = t(locked ? '正在刷新画面' : samples.length ? '重新测试' : '开始测试')
  }
  function showResult(notice = '') {
    const summary = resultOf(totals())
    $('testIntro').hidden = Boolean(summary)
    $('testResult').hidden = !summary
    $('testNotice').hidden = !notice
    $('testNotice').textContent = t(notice)
    updateTrialAction()
    if (summary) {
      $('touchMedian').textContent = ms(summary.median)
      $('touchMax').textContent = ms(summary.max)
      const timed = samples.every(s => s.dispatchMs != null)
      const median = field => ms(resultOf(samples.map(s => s[field])).median)
      $('touchDispatch').textContent = timed ? median('dispatchMs') : '–'
      $('touchDrawn').textContent = median('drawMs')
      $('touchCommit').textContent = median('commitMs')
      $('touchCount').textContent = t('有效触控') + ' ' + samples.length + ' / 10 · ' + t('超时') + ' ' + missed
      $('touchSeries').replaceChildren(...samples.map(s => {
        const mark = document.createElement('i')
        mark.style.height = Math.max(5,100 * s.totalMs / Math.max(1,summary.max)) + '%'
        const unit = 100 / Math.max(1, s.totalMs)
        mark.style.setProperty('--queue', (s.dispatchMs || 0) * unit + '%')
        mark.style.setProperty('--draw', (s.totalMs - s.commitMs) * unit + '%')
        return mark
      }))
    }
    if (!result.open) result.showModal()
    result.scrollTop = 0
  }

  function stop() {
    clearTimeout(timer)
    cancelAnimationFrame(tick)
    started = read = null
    if (hud.hidden) return
    getSession()?.watchTarget(null)
    release()
    hud.hidden = true
    document.body.classList.remove('measuring')
  }
  function finish(notice) {
    stop()
    showResult(notice)
  }
  function progress(label) {
    $('touchPrompt').textContent = t(label)
    $('touchProgress').textContent = samples.length + ' / 10' + (samples.length ? ' · ' + ms(samples.at(-1).totalMs) : '')
    $('touchBar').value = samples.length
  }
  $('openTrial').onclick = $('responseButton').onclick = () => {
    cancelMeasurement()
    prepare()
    showResult()
  }
  begin.onclick = async () => {
    const active = getSession()
    if (!active?.streaming || active.blocked) return
    const capture = targetReader(canvas)
    const deadline = performance.now() + 150
    checking = begin.disabled = true
    color = capture()
    while (color === undefined && performance.now() < deadline && result.open) {
      await new Promise(requestAnimationFrame)
      if (!result.open || active !== getSession()) break
      color = capture()
    }
    checking = false
    updateTrialAction()
    if (!result.open || active !== getSession() || !active.streaming || active.blocked) return
    if (!color) {
      $('testIntro').hidden = false
      $('testNotice').hidden = false
      $('testNotice').textContent = t('未识别测试画面，请先在手机上打开测试页。')
      $('testNotice').scrollIntoView({block: 'nearest'})
      return
    }
    result.close()
    read = capture
    active.watchTarget(color, targetChanged)
    samples = []
    missed = 0
    hud.hidden = false
    document.body.classList.add('measuring')
    progress('轻点中央的圆')
  }
  $('stopTrial').onclick = () => finish()
  for (const type of ['wheel', 'contextmenu']) canvas.addEventListener(type, e => {
    if (hud.hidden) return
    e.preventDefault()
    e.stopImmediatePropagation()
  }, {capture: true, passive: false})
  window.addEventListener('keydown', e => {
    if (hud.hidden) return
    if (e.key === 'Escape') finish()
    if (e.key === 'Tab' || e.target === $('stopTrial')) return
    e.preventDefault()
    e.stopImmediatePropagation()
  }, true)
  canvas.addEventListener('pointerdown', e => {
    if (hud.hidden) return
    const now = performance.now()
    const rect = canvas.getBoundingClientRect()
    const distance = Math.hypot(e.clientX - rect.left - rect.width / 2, e.clientY - rect.top - rect.height / 2)
    if (started != null || getSession()?.blocked || e.button !== 0 || !e.isPrimary ||
        distance > Math.min(rect.width, rect.height) * .16) {
      e.preventDefault()
      e.stopImmediatePropagation()
      return
    }
    // Let the normal input listener forward the tap before touching the DOM.
    started = now
    stamp = e.timeStamp
    queueMicrotask(() => { if (started != null) progress('等待变色') })
    timer = setTimeout(() => {
      missed++
      finish('未收到对应的颜色变化，本次未计入结果。')
    }, 2000)
  }, true)
  function targetChanged({color:next, at, expired}) {
    if (hud.hidden) return
    if (expired && started != null) {
      clearTimeout(timer)
      missed++
      started = null
      progress('触摸已过期，请再点一次')
      return
    }
    if (!next || started == null || next === color) return finish('测试画面已变化，测试结束。')
    drawnAt = at - performance.timeOrigin
    tick = requestAnimationFrame(observeColor)
  }
  // The offscreen surface commits asynchronously. Sample the placeholder
  // seen by the page, only while a tap is awaiting its visible response.
  function observeColor() {
    if (started == null) return
    const next = read()
    if (next === null) return finish('测试画面已变化，测试结束。')
    if (next === undefined || next === color) {
      tick = requestAnimationFrame(observeColor)
      return
    }
    clearTimeout(timer)
    color = next
    samples.push(touchSample(stamp, started, drawnAt, performance.now()))
    started = null
    if (samples.length === 10) finish()
    else progress('轻点中央的圆')
  }
  return {
    update,
    updateTrialAction,
    stop,
    reset() {
      cancelMeasurement()
      report = drawnReport = moveCursor = undefined
      selected = -1
      frozen = false
      stop()
      samples = []
      missed = 0
      select(tabs[0])
    },
  }
}
