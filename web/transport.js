import { supportsAAC } from './audio.js'
import { readConfig, connection } from './gateway.js'
import { maxTrail } from './input.js'
import { Player } from './media.js'
import { PictureGuard, LinkHistory, Cadence, targetReader, MotionRun, counters, frameRates, sourceRate, adjustmentLabels } from './health.js'

const encode = new TextEncoder()
const failures = {
  400: '画质、编码或帧率设置无效',
  415: '这台安卓设备没有匹配的编码器，请更换视频编码',
  401: '连接密钥不正确，请重新输入',
  409: '设备已在其他窗口中使用，请先断开原连接',
  410: '设备端已停止远控',
  422: '未能启动视频编码，请换一种编码或选择流畅画质',
  426: '触控版本不一致，请同步更新设备端和中继，再重新打开网页',
  502: '会话已中断',
  503: '无法启动屏幕采集，请检查手机连接和控制授权',
  504: '中继已连接，设备端离线。请检查手机或电脑上的连接状态',
}
const networkError = '无法连接远控通道，请检查网络和 UDP 端口'
const moveSize = 29 + maxTrail * 5

// Presses and lifts extend the movement layout with their action and
// position in the reliable stream. A delayed copy keeps its deadline.
function pointPacket({id, seq, x, y, w, h, untilUs, atMs, trail, type, order}) {
  const packet = new Uint8Array(type === 'move' ? moveSize : moveSize + 5)
  const view = new DataView(packet.buffer)
  view.setUint32(0, id)
  view.setUint32(4, seq)
  view.setUint16(8, x)
  view.setUint16(10, y)
  view.setUint16(12, w)
  view.setUint16(14, h)
  view.setBigInt64(16, BigInt(untilUs))
  view.setUint32(24, atMs)
  if (trail?.length) {
    view.setUint8(28, trail.length)
    for (let i = 0; i < trail.length; i++) {
      const p = 29 + 5 * i
      view.setUint8(p, trail[i].age)
      view.setUint16(p + 1, trail[i].x)
      view.setUint16(p + 3, trail[i].y)
    }
  }
  if (type === 'move') return packet
  view.setUint8(moveSize, type === 'up' ? 1 : 0)
  view.setUint32(moveSize + 1, order)
  return packet
}

// The network, decoder and canvas stay on the same thread. Neither raw
// frames nor compressed payloads cross the UI's message queue.
let surface, ambient, link
self.onmessage = async ({data}) => {
  if (data.surface) {
    surface = data.surface
    ambient = data.ambient?.getContext('2d', {alpha:false})
    const ctx = surface.getContext('2d', {alpha:false, desynchronized:true})
    const video = Boolean(self.WebTransport && self.VideoDecoder && ctx)
    if (video) {
      // Start the canvas backing store while the connection form is open.
      surface.width = surface.height = 1
      ctx.fillRect(0, 0, 1, 1)
    }
    self.postMessage({video, audio:await supportsAAC()})
    return
  }
  link?.close()
  if (data.op === 'clear') {
    if (ambient) ambient.clearRect(0, 0, ambient.canvas.width, ambient.canvas.height)
    surface.width = surface.height = 1
    return
  }
  link = new Link(data)
  link.start(data)
}

class Link {
  constructor({port, audio, paused, hidden, relay, preparedMs}) {
    this.port = port
    this.hidden = hidden
    this.focus = 0
    this.relay = relay
    this.startup = {preparedMs}
    this.ambientAt = 0
    this.reportAt = -Infinity
    this.began = this.lastActivity = performance.now()
    this.pendingPackets = new Map()
    this.sequence = this.order = 0
    this.copies = new Set()
    this.contacts = new Map()
    this.history = new LinkHistory()
    this.cadence = new Cadence()
    this.guard = new PictureGuard({
      sync: () => this.send({type:'sync'}),
      refresh: () => this.send({type:'refresh'}),
      locked: value => {
        if (value) this.send({type:'release'})
        this.post({op:'locked', value, focus:this.focus})
      },
      expired: () => this.fail('画面恢复超时', true),
    })
    this.player = new Player(surface, audio, {
      resize: (width,height) => this.post({op:'resize', width, height}),
      decoder: value => this.post({op:'decoder', value}),
      soundChanged: value => {
        // QUIC may end the audio stream just before reporting a disconnect.
        // The sink has already stopped. Keep the unlocked context for a
        // reconnect until a new probe confirms that control is still live.
        if (!value && this.streaming) this.audioEndedAt = performance.now()
        else this.post({op:'sound', value})
      },
      watchRefresh: () => { if (!this.hidden) this.post({op:'watchRefresh'}) },
      tick: (now, changed) => {
        this.cadence.tick(now, changed)
        if (this.run && now >= this.run.start) this.run.cadence.tick(now, changed)
      },
      interactive: now => this.hidden || this.contacts.size > 0 || now - this.lastActivity < 120,
      audioReport: stats => this.run?.audioReport(performance.now(), stats),
      arrived: (stamp, now) => {
        this.cadence.arrive(stamp, now)
        this.run?.arrive(stamp, now)
        // Report the first complete key before decoder setup and later
        // frames can hide its transfer time. No extra timer or round trip.
        if (this.player.received === 1) this.feedback(now)
        // A stalled decoder can stop draws while QUIC is still delivering
        // pictures. Keep the control probe independent of decoder output.
        if (!this.hidden && now >= this.probeDue) this.videoProbe(now)
      },
      drawn: stamp => {
        this.guard.draw(stamp)
        const now = performance.now()
        this.history.draw(stamp, now)
        this.cadence.draw(now)
        // WebKit can keep decoding while worker timers are delayed. Use
        // that opportunity to check a held finger against the same clock.
        if (this.contacts.size && now - this.reportAt >= 75) this.feedback(now)
        if (!this.hidden && now >= this.probeDue) this.videoProbe(now)
        this.run?.draw(now, stamp)
        if (this.target?.waiting) this.checkTarget(now)
        // A tiny color wash behind the phone fills the gutters. Sample the
        // already drawn surface at most four times a second, with no pixel
        // readback, additional video decode or full-resolution blur.
        if (ambient && !this.hidden && now >= this.ambientAt) {
          this.ambientAt = now + 250
          ambient.drawImage(surface, 0, 0, ambient.canvas.width, ambient.canvas.height)
        }
      },
      firstFrame: () => {
        clearTimeout(this.timer)
        this.streaming = true
        this.lastPong = performance.now()
        this.startup.firstDrawMs = this.startup.preparedMs + Math.round(this.lastPong - this.began)
        this.startStats()
        if (this.focus && !this.hidden) this.resume()
        this.post({op:'picture', startup:this.startup})
      },
      fail: reason => this.fail(reason, false, true),
      sync: () => this.send({type:'sync'}),
      refresh: () => this.send({type:'refresh'}),
    })
    this.player.audio?.setPaused(paused)
    port.onmessage = ({data}) => {
      if (this.closed) return
      if (data.op === 'activity' || data.op === 'visibility' || data.op === 'input') this.lastActivity = performance.now()
      if (data.op === 'close') this.close(data.graceful)
      if (data.op === 'refresh' && !this.hidden) this.player.refresh(data.ticks)
      if (data.op === 'sound') this.player.audio?.setPaused(data.paused)
      if (data.op === 'measure') {
        this.stopRun()
        this.armed = data.enabled && this.streaming && !this.hidden
      }
      if (data.op === 'target') {
        clearInterval(this.targetPoll)
        this.target = data.color ? {read:targetReader(surface), color:data.color} : null
        if (this.target) {
          this.checkTarget(performance.now())
          this.targetPoll = setInterval(() => this.checkTarget(performance.now()), 125)
        }
      }
      if (data.op === 'visibility') {
        this.player.flush()
        this.player.resetRefresh()
        this.hidden = data.hidden
        this.focus = data.focus
        if (data.hidden) {
          this.stopRun()
          this.guard.reset()
          // Keep startup flowing until we have a picture to resume from.
          this.send({type:'release'})
          if (this.streaming) this.send({type:'ping', id:Math.floor(performance.now()), hidden:true})
        } else if (this.streaming) this.resume()
      }
      if (data.op !== 'input' || !this.streaming) return
      const message = data.value
      if (message.type !== 'release') {
        const paused = this.guard.blocked || this.hidden
        if (!paused && this.target) this.checkTarget(performance.now())
        if (paused || this.target?.invalid) {
          if (message.type === 'paste') this.post({op:'paste', id:message.id, accepted:false})
          return
        }
        if (this.target && message.type === 'down') this.target.waiting = message.id
        if (message.type !== 'quality') message.untilUs = this.deadline(data.at - performance.timeOrigin)
      }
      this.send(message)
      this.player.flush()
      if (this.armed && (message.type === 'down' || message.type === 'scroll')) this.startRun()
    }
  }

  // Express the expiry in the host's monotonic clock. The reply is
  // already one leg old, so leave room for a full measured round trip.
  deadline(now) {
    const mark = this.source?.clockUs ?? this.player.receivedAt
    const elapsed = now - (this.source ? this.lastPong : this.player.arrival)
    const budget = this.rtt == null ? 900 : Math.min(900, Math.max(350, 2 * this.rtt + 100))
    return mark + Math.round((elapsed + budget) * 1000)
  }

  startRun() {
    this.armed = false
    this.run = new MotionRun(performance.now(), this.player, this.limits)
    this.post({op:'measure', left:30})
    const tick = () => {
      const now = performance.now()
      const remaining = this.run.start + 30000 - now
      // A timer may fire just before the last boundary. Keep that
      // fraction of a second in the last sample instead of rolling over.
      if (remaining > 0 && remaining < 500) {
        this.runTimer = setTimeout(tick, Math.ceil(remaining))
        return
      }
      const report = this.run.sample(now, this.player, this.source, this.limits, this.rtt)
      this.post({op:'measure', left:Math.max(0, Math.ceil(remaining / 1000)), report})
      if (report) this.stopRun()
      else this.runTimer = setTimeout(tick, Math.min(1000, remaining))
    }
    this.runTimer = setTimeout(tick, 1000)
  }

  stopRun() {
    this.armed = false
    this.run = null
    clearTimeout(this.runTimer)
  }

  // Reading back even five pixels can stall the GPU. Between taps check
  // at 8 Hz and always validate the latest picture before sending input.
  // While waiting for a response, check every draw to time the first change.
  checkTarget(now) {
    const pad = this.target
    if (pad.invalid || pad.frame === this.player.drawnAt) return
    pad.frame = this.player.drawnAt
    const color = pad.read()
    if (color === pad.color) return
    if (!color || !pad.waiting) {
      pad.invalid = true
      this.send({type:'release'})
      this.post({op:'target', color:null})
      return
    }
    pad.waiting = false
    pad.color = color
    this.post({op:'target', color, at:performance.timeOrigin + now})
  }

  post(message) {
    if (!this.closed) this.port.postMessage(message)
  }

  async dial(endpoint, options) {
    const wt = this.wt = new WebTransport(endpoint, options)
    wt.closed.catch(() => {})
    await wt.ready
    return wt
  }

  async start({endpoint, options, prepared, token, session, reload, quality, fps, decoders}) {
    try {
      let wt
      try {
        wt = await this.dial(endpoint, options)
      } catch (error) {
        // A restart while the form is open invalidates a preloaded leaf.
        // Retry only a failed handshake with a changed pin, before opening
        // streams or sending any credentials. Keep the original deadline.
        const hashes = options.serverCertificateHashes
        if (this.closed || !prepared || !hashes) throw error
        const config = await readConfig(AbortSignal.timeout(3000))
        const fresh = connection(config, new URL(endpoint).host, true)
        if (this.closed || hashes.some(h => config.pins.includes(btoa(String.fromCharCode(...h.value))))) throw error
        wt = await this.dial(endpoint, fresh.options)
      }
      if (this.closed) return
      wt.closed.then(
        ({closeCode}) => this.fail(failures[closeCode] || '会话已中断', ![400, 401, 409, 410, 415, 422, 426].includes(closeCode), closeCode === 415 || closeCode === 422),
        () => this.fail(networkError, true),
      )
      this.startup.transportMs = Math.round(performance.now() - this.began)
      this.post({op:'status', value:'正在验证密钥'})
      const [stream, input] = await Promise.all([wt.createBidirectionalStream(), wt.createUnidirectionalStream()])
      if (this.closed) return
      this.control = stream.writable.getWriter()
      this.input = input.getWriter()
      if (typeof wt.datagrams.createWritable !== 'function') {
        return this.fail('请升级到 Safari 26.4、Chrome 159 或更新版本，此浏览器缺少 WebTransport 数据报写入接口。')
      }
      if ('outgoingMaxAge' in wt.datagrams) wt.datagrams.outgoingMaxAge = 40
      this.datagrams = wt.datagrams.createWritable().getWriter()
      this.readControl(stream.readable).catch(() => this.streamEnded())
      this.send({token, session, reload, quality, fps, decoders, audio: Boolean(this.player.audio), touchBytes:moveSize})
    } catch {
      this.fail(networkError, true)
    }
  }

  async readControl(readable) {
    const decoder = new TextDecoder()
    const reader = readable.getReader()
    let buffer = ''
    while (!this.closed) {
      const {done, value} = await reader.read()
      if (done) break
      buffer += decoder.decode(value, {stream: true})
      let newline
      while ((newline = buffer.indexOf('\n')) >= 0) {
        const msg = JSON.parse(buffer.slice(0, newline))
        buffer = buffer.slice(newline + 1)
        if (this.closed) return
        if (msg.type === 'error') {
          // The server already sent its final response. The rejection waits
          // for us to close, so waiting for a FIN ack here would keep the
          // operator slot busy during an immediate manual retry.
          this.control = null
          if (msg.code === 422) this.alternatives = msg.alternatives
          return this.fail(failures[msg.code] || networkError, [502, 503, 504].includes(msg.code), msg.code === 415 || msg.code === 422)
        }
        if (msg.type === 'releasing' && !this.streaming) {
          this.post({op:'status', value:'正在等待上次连接结束'})
        }
        if (msg.type === 'waiting' && !this.streaming) {
          this.post({op:'status', starting:true, value:'等待手机上线'})
          clearTimeout(this.timer)
          this.timer = setTimeout(() => this.fail(failures[504], true), 16500)
        }
        if (msg.type === 'starting' && !this.streaming) {
          this.post({op:'status', starting:true, value:'正在启动投屏'})
          clearTimeout(this.timer)
          this.timer = setTimeout(() => this.fail('未收到手机画面，请检查设备状态', false, true), 18000)
        }
        if (msg.type === 'ready' && this.startup.deviceReadyMs == null) {
          if (msg.touchBytes !== moveSize) return this.fail(failures[426])
          this.reportCadence = msg.sessionStats
          this.alternatives = msg.alternatives
          this.startup.deviceReadyMs = this.startup.preparedMs + Math.round(performance.now() - this.began)
          this.post({op:'device', value:msg})
          this.post({op:'status', value:'正在解码画面'})
          // Measure the control path while the first frame is in flight.
          if (!this.hidden) this.send({type:'ping', id:Math.floor(performance.now())})
          // Independent QUIC streams can deliver video before this message.
          // Read the queued media once we know which codecs can replace a
          // rejected configuration. This requires no extra round trip.
          this.player.listen(this.wt).catch(() => this.streamEnded())
        }
        if (msg.type === 'paste') this.post({op:'paste', id:msg.id, accepted:msg.accepted === true})
        if (msg.type === 'expired' && this.target?.waiting && msg.id === this.target.waiting) {
          this.target.waiting = false
          this.post({op:'target', expired:true})
        }
        if (msg.type === 'pong') {
          if (msg.id < (this.since || 0)) continue
          if (this.audioEndedAt != null && msg.id >= this.audioEndedAt) {
            this.audioEndedAt = null
            this.post({op:'sound', value:false})
          }
          this.lastPong = performance.now()
          this.rtt = Math.max(0, Math.round(this.lastPong - msg.id))
          if (!this.streaming) continue
          if (!this.hidden) {
            // The first foreground probe can unlock the toolbar. Deliver
            // the confirmed ceiling first. Keep the performance readings
            // together in their original one-second sample.
            if (this.limits?.size !== msg.targetSize) this.post({op:'captureLimit', value:msg.targetSize})
            this.limits = {bitrate:msg.targetRate, size:msg.targetSize, changes:msg.changes, drops:msg.drops,
              captureQueueMs:msg.captureQueueMs,
              lastAdjustment:typeof msg.lastAdjustment === 'string' && Object.hasOwn(adjustmentLabels, msg.lastAdjustment)
                ? msg.lastAdjustment : undefined}
            this.sampleSource ??= msg
            this.source = msg
            this.history.probe(msg.id, this.lastPong, msg.clockUs, msg.deviceRTT)
            this.guard.probe(msg.frameUs, this.rtt)
          }
          if (this.relay) {
            this.deviceRTT = msg.deviceRTT
            this.browserRTT = msg.deviceRTT == null ? null : Math.max(0, this.rtt - msg.deviceRTT)
          }
        }
      }
    }
    this.streamEnded()
  }

  send(message) {
    if (this.closed || !this.control) return
    if (message.type === 'move') {
      const {id} = message
      const contact = this.contacts.get(id)
      if (!contact || !Number.isSafeInteger(message.untilUs)) return
      // Keep continuous motion off the reliable stream. A pause commits
      // only the latest point, with its original sequence and deadline.
      clearTimeout(contact.timer)
      contact.latest = message
      contact.due = performance.now() + 32
      contact.timer = setTimeout(contact.repeat, 9)
      this.queuePacket(id, pointPacket(message))
      return
    }
    if (message.type === 'down') {
      const {id} = message
      const contact = {latest:null, timer:0}
      // Give a lost point one more chance before the next 60 Hz sample.
      // A faster finger replaces the timer. Never queue a copy behind
      // other traffic or extend the deadline for reliable confirmation.
      contact.repeat = () => {
        const left = contact.due - performance.now()
        if (left <= 0) return contact.settle()
        if (!this.sendingPackets) this.queuePacket(id, pointPacket(contact.latest))
        contact.timer = setTimeout(contact.settle, Math.ceil(left))
      }
      contact.settle = (now = performance.now()) => {
        if (!contact.latest) return
        if (now - this.lastActivity > 200) return this.send({type:'release'})
        clearTimeout(contact.timer)
        this.pendingPackets.delete(id)
        this.send({...contact.latest, type:'settle'})
        contact.latest = null
      }
      this.contacts.set(id, contact)
    }
    if (message.type === 'up') {
      clearTimeout(this.contacts.get(message.id)?.timer)
      this.contacts.delete(message.id)
      this.pendingPackets.delete(message.id)
    }
    if (message.type === 'release') this.clearContacts()
    const writer = !message.type || message.type === 'ping' ? this.control : this.input
    if (writer === this.input) message.order = ++this.order >>> 0
    writer.write(encode.encode(JSON.stringify(message) + '\n')).catch(() => this.streamEnded())
    if (message.type === 'down' || message.type === 'up') this.repeatEdge(message)
  }

  repeatEdge(message) {
    // Separate the copy from the original QUIC packet by about one
    // 60 Hz frame. Bound outstanding copies to ten presses and lifts.
    if (this.copies.size >= 20) return
    const timer = setTimeout(() => {
      this.copies.delete(timer)
      if (this.pendingPackets.size < 20) this.queuePacket(-message.order, pointPacket(message))
    }, 18)
    this.copies.add(timer)
  }

  clearContacts() {
    for (const contact of this.contacts.values()) clearTimeout(contact.timer)
    this.contacts.clear()
    for (const timer of this.copies) clearTimeout(timer)
    this.copies.clear()
    this.pendingPackets.clear()
  }

  // Zero holds feedback, positive IDs hold the latest point per finger,
  // and negative action numbers hold copies. Reliable input never waits.
  queuePacket(id, packet) {
    this.pendingPackets.set(id, packet)
    if (!this.sendingPackets) this.flushPackets()
  }

  async flushPackets() {
    this.sendingPackets = true
    try {
      while (!this.closed && this.pendingPackets.size) {
        const [id, packet] = this.pendingPackets.entries().next().value
        this.pendingPackets.delete(id)
        await this.datagrams.write(packet)
      }
    } catch {
      this.streamEnded()
    } finally {
      this.sendingPackets = false
    }
  }

  resume(timeout) {
    // Safari can suspend timers in the background. Start the heartbeat
    // deadline from the foreground transition, then probe the existing pipe.
    this.lastPong = performance.now()
    this.since = Math.ceil(this.lastPong)
    this.send({type:'release'})
    this.guard.resume(timeout)
    this.history.reset()
    this.cadence.reset()
    this.limits = null
    this.source = this.sampleSource = null
    this.rtt = this.browserRTT = this.deviceRTT = null
    this.send({type: 'ping', id: this.since})
  }

  // Reliable input never waits for a lost delivery sample. A still
  // screen can carry just a contact confirmation. See readFeedback.
  feedback(now) {
    if (this.hidden || this.guard.awaiting || now - this.reportAt < 25) return
    this.reportAt = now
    // Probe a silent path before any more interaction with a stale screen.
    if (this.streaming && !this.guard.goal && now - this.lastPong > 1600) {
      // A blocked reader can release several heartbeats together. Keep
      // input gated, but let a fresh probe use the balance of the host's
      // 2.8 s foreground silence allowance before replacing the path.
      return this.resume(Math.min(1800, Math.max(1200, 3 * this.rtt)))
    }
    const p = this.player
    // Check an unconfirmed final frame without waiting a full heartbeat.
    // Repeat only once if a blocked picture outlasts the reset cooldown.
    // A confirmed still screen needs no more probes between heartbeats.
    const check = this.guard.goal ? this.guard.retryAt : this.source?.id < p.arrival && p.arrival + 450
    if (this.streaming && check && now >= check && this.checkedAt !== check) {
      this.checkedAt = check
      this.send({type:'ping', id:Math.floor(now)})
    }
    const fresh = p.receivedAt && now - p.arrival <= 1250
    const id = this.contacts.keys().next().value
    if (!fresh && !id) return
    // A healthy worker can outlive a stalled window with pointerup
    // waiting in its event queue. Ask only during a quiet hold. A drag
    // already proves that the window is handling input.
    if (id && now - this.lastActivity > 200) {
      this.send({type:'release'})
      return
    }
    if (id && now - this.lastActivity > 60) this.post({op:'checkInput'})
    for (const contact of this.contacts.values()) {
      if (contact.latest && now >= contact.due) contact.settle(now)
    }
    const packet = new Uint8Array(56)
    const view = new DataView(packet.buffer)
    if (fresh) {
      view.setBigUint64(0, BigInt(p.receivedAt))
      view.setBigUint64(8, BigInt(p.bytes))
      view.setBigUint64(16, BigInt(p.received))
      view.setBigUint64(24, BigInt(p.frames))
      view.setUint16(32, Math.round(now - p.arrival))
      view.setUint16(34, this.rtt || 0)
      view.setUint32(36, p.transfers.rate(now))
    }
    view.setUint32(44, ++this.sequence)
    if (id) {
      view.setUint32(40, id)
      view.setBigInt64(48, BigInt(this.deadline(now)))
    }
    this.queuePacket(0, packet)
  }

  startStats() {
    let time = performance.now(), previous = counters(this.player)
    this.send({type: 'ping', id: Math.floor(time), hidden:this.hidden})
    this.reportAt = time
    this.report = setInterval(() => this.feedback(performance.now()), 50)
    // WebKit may suspend the worker just before its one-second tick.
    // While video is moving, renew the control stream halfway through
    // that interval. No extra timer or extra traffic on an idle screen.
    this.videoProbe = now => {
      if (now >= time + 1000) return this.sample()
      this.probeDue = time + 1000
      if (!this.guard.awaiting && now - time < 750) this.send({type:'ping', id:Math.floor(now)})
    }
    const schedule = () => {
      this.probeDue = time + 500
      this.tick = setTimeout(this.sample, 1000)
    }
    this.sample = () => {
      clearTimeout(this.tick)
      const now = performance.now(), dt = (now - time) / 1000
      const p = this.player
      if (now - this.lastPong > 8500) return this.fail('控制连接超时', true)
      // A mid-interval pong must not halve the capture FPS window.
      if (this.limits) this.limits.fps = sourceRate(this.sampleSource, this.source)
      this.sampleSource = this.source
      const stats = {
        rtt: this.rtt,
        browserRTT: this.browserRTT,
        deviceRTT: this.deviceRTT,
        // Zero FPS alone could mean a dead decoder. A recent heartbeat
        // must also confirm that this is still Android's newest picture.
        still: p.frames === previous.frames && p.received === previous.received && this.limits?.fps === 0 &&
          now - this.lastPong < 1600 && this.source.frameUs === p.drawnAt && !this.guard.blocked,
        ...frameRates(p, previous, dt),
      }
      // Only a drawn frame can confirm reading. A tap on the controls,
      // a hardware key or an Android gesture postpones surface changes.
      const reading = stats.still && !this.hidden && !this.contacts.size && now - this.lastActivity >= 2500
      let pacing
      if (!this.hidden && time >= (this.since || 0)) {
        const point = this.cadence.sample(stats, this.limits, dt)
        stats.updateP95Ms = point.updateP95Ms
        stats.updateMaxMs = point.updateMaxMs
        const {drawn, updated} = point
        if (this.reportCadence && updated && ((drawn >= 50 && drawn <= 70) || (drawn >= 100 && drawn <= 140))) {
          const {durationMs, ticks, hostGaps, receiveGaps, drawGaps, tickGaps, over25Ms, over42Ms, updateMaxMs} = point
          pacing = {durationMs, drawn, ticks, updated, hostGaps, receiveGaps, drawGaps, tickGaps, over25Ms, over42Ms, updateMaxMs}
        }
      }
      this.send({type:'ping', id:Math.floor(now) >>> 0, hidden:this.hidden, stillUs:reading ? p.drawnAt : undefined, pacing})
      this.post({op:'stats', value:stats, audioSignal:p.audio?.signal(now), metrics:{
        link:this.history.snapshot(), limits:this.limits, cadence:this.cadence.points,
        received:p.received, decoded:p.decoded, frames:p.frames, repairs:this.guard.repairs,
        audio:p.audio?.snapshot(),
      }})
      previous = counters(p)
      time = now
      schedule()
    }
    schedule()
  }

  streamEnded() {
    // Give the close capsule a chance to supply an actionable reason.
    if (!this.closed && !this.closeTimer) {
      this.closeTimer = setTimeout(() => this.fail('会话已中断', true), 300)
    }
  }

  fail(reason, retryable = false, videoError = false) {
    if (this.closed) return
    this.post({op:'failed', reason, retryable, videoError, alternatives:this.alternatives})
    this.close(videoError && !this.streaming)
  }

  async close(graceful = false) {
    if (this.closed) return
    this.closed = true
    this.streaming = false
    clearTimeout(this.timer)
    clearTimeout(this.closeTimer)
    clearTimeout(this.tick)
    clearInterval(this.report)
    clearInterval(this.targetPoll)
    this.stopRun()
    this.guard.reset()
    this.clearContacts()
    // A reconnect replaces the decoder. Only the page's explicit clear
    // ends the login and erases the shared surface.
    this.player.close()
    if (graceful && this.control) {
      // The gateway acknowledges a FIN only after freeing the device.
      // Bound the wait in case the network disappears during a switch.
      const timer = setTimeout(() => this.wt.close(), 2200)
      try {
        await this.control.close()
        await this.wt.closed
      } catch { /* The transport may already be gone. */ }
      clearTimeout(timer)
    }
    this.wt?.close()
    this.port.postMessage({op:'closed'})
    this.port.close()
    if (link === this) link = null
  }
}
