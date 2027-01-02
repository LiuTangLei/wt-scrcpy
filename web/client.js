import { readConfig, connection } from './gateway.js'
import { t } from './locale.js'
import { availableDecoders, decoderOffers, names } from './codecs.js'
import { AudioOutput } from './output.js'

export const networkError = '无法连接远控通道，请检查网络和 UDP 端口'
const workerError = '无法启动媒体线程，请刷新页面或更新浏览器'

async function gateway(signal, restarting) {
  const config = await readConfig(signal, restarting)
  const page = document.documentElement
  return connection(config, page.dataset.media, page.hasAttribute('data-pinned'))
}

// Fetch only the public endpoint while the user prepares the connection.
// One explicit attempt consumes it. Never reuse it for a retry, a profile
// change or after a long pause (e.g. a suspended Home Screen app).
let prepared
export function prepareGateway() {
  if (!prepared || Date.now() >= prepared.until) {
    prepared = {
      until: Date.now() + 30000,
      request: gateway(AbortSignal.timeout(5000)).catch(() => null),
    }
  }
  return prepared.request
}

async function takeGateway(signal, restarting) {
  const next = prepared
  prepared = null
  if (restarting) return gateway(signal, true)
  const remote = next && Date.now() < next.until && await next.request
  signal.throwIfAborted()
  return remote ? {...remote, prepared:true} : gateway(signal)
}

// Only complete CONNECT. This path has no credentials, never opens a
// control stream and cannot claim the device or trigger screen capture.
export async function probeGateway(signal, onConfig) {
  const start = performance.now()
  const {endpoint, options, relay} = await gateway(signal)
  signal.throwIfAborted()
  const begin = performance.now()
  onConfig(relay, new URL(endpoint), Math.round(begin - start))
  const wt = new WebTransport(endpoint, options)
  wt.closed.catch(() => {})
  const close = () => wt.close()
  signal.addEventListener('abort', close)
  try {
    await wt.ready
    signal.throwIfAborted()
    return {ms: Math.round(performance.now() - begin), datagrams: typeof wt.datagrams.createWritable === 'function'}
  } finally {
    signal.removeEventListener('abort', close)
    close()
  }
}

// An HTML canvas is transferred once. Each session gets its own MessagePort
// so late replies from one connection cannot affect the next operator.
export function prepareMedia(canvas, backing, ready, failed) {
  if (!isSecureContext || !window.WebTransport || !window.VideoDecoder ||
      !window.Worker || !canvas.transferControlToOffscreen) {
    failed('需要支持 WebTransport 和 WebCodecs 的浏览器，请使用 HTTPS 或本机回环地址打开。')
    return
  }
  if (typeof globalThis.WebTransportDatagramDuplexStream?.prototype.createWritable !== 'function') {
    failed('请升级到 Safari 26.4、Chrome 159 或更新版本，此浏览器缺少 WebTransport 数据报写入接口。')
    return
  }
  try {
    const worker = new Worker(new URL('./transport.js', import.meta.url), {type:'module', name:'wt-scrcpy'})
    const formats = availableDecoders()
    worker.onmessage = async ({data}) => {
      if (!data.video) return failed(workerError)
      const codecs = await formats
      if (!codecs.length) return failed('浏览器没有可用的视频解码器')
      ready(data.audio && Boolean(window.AudioContext && window.AudioWorkletNode), codecs)
    }
    worker.onerror = () => failed(workerError)
    const surface = canvas.transferControlToOffscreen()
    const ambient = backing?.transferControlToOffscreen()
    worker.postMessage({surface, ambient}, ambient ? [surface, ambient] : [surface])
    return worker
  } catch {
    failed(workerError)
  }
}

export class Session {
  constructor(worker, context, ui) {
    this.worker = worker
    this.focus = 0
    this.ui = ui
    this.metrics = {link:{values:[]}, cadence:[], repairs:0}
    if (context) this.audio = new AudioOutput(context, () => {
      this.port?.postMessage({op:'sound', paused:this.audio.paused || this.audio.failed})
      this.ui.soundChanged()
    })
  }

  async start({session, key:token, quality, codec:mode, fps}, {released, offers, began = performance.now(), restarting}) {
    this.began = began
    this.timer = setTimeout(() => this.fail(networkError, true), 10000)
    this.abort = new AbortController()
    try {
      const [remote, decoders, audio] = await Promise.all([
        takeGateway(this.abort.signal, restarting),
        offers || decoderOffers(mode, quality, fps),
        this.audio?.prepare(), released,
      ])
      if (this.closed) return
      if (!decoders.length) {
        return this.fail(mode === 'auto' ? '浏览器没有可用的视频解码器' :
          t('浏览器不支持 {codec} 解码，请更换编码或浏览器').replace('{codec}', names[mode]))
      }
      if (mode === 'auto') this.offers = decoders
      this.relay = remote.relay
      const {port1,port2} = new MessageChannel()
      this.port = port1
      port1.onmessage = ({data}) => this.receive(data)
      this.worker.postMessage({
        port:port2, ...remote, token, session, quality, fps, decoders,
        // Reload can terminate the old worker before its FIN leaves.
        // Only its 12-second liveness window can still overlap this page.
        reload:performance.now() < 12000 && performance.getEntriesByType('navigation')[0]?.type === 'reload',
        audio, paused:this.audio?.paused, hidden:document.hidden,
        preparedMs:Math.round(performance.now() - this.began),
      }, audio ? [port2, audio] : [port2])
    } catch {
      this.fail(networkError, true)
    }
  }

  // The worker can finish drawing while the DOM still has an old image
  // (or the browser's 300 x 150 default). Never map touches to that image.
  get blocked() {
    return this.locked || !this.ui.hasPicture()
  }

  showPicture() {
    this.paint = requestAnimationFrame(() => {
      if (this.closed) return
      if (!this.ui.hasPicture()) return this.showPicture()
      clearTimeout(this.timer)
      this.metrics.startup.firstFrameMs = Math.round(performance.now() - this.began)
      this.streaming = true
      this.ui.firstFrame()
    })
  }

  // A worker may tick at a different rate from this window. Batch only
  // timestamps for the media worker. Let the loop stop on still pictures.
  watchRefresh() {
    this.watchUntil = performance.now() + 1250
    if (this.refresh != null) return
    let ticks = []
    const sample = () => {
      this.refresh = null
      if (this.closed || document.hidden) return
      const now = performance.now()
      ticks.push(performance.timeOrigin + now)
      if (ticks.length === 4 || now >= this.watchUntil) {
        this.port.postMessage({op:'refresh', ticks})
        ticks = []
      }
      if (now < this.watchUntil) this.refresh = requestAnimationFrame(sample)
    }
    this.refresh = requestAnimationFrame(sample)
  }

  receive(msg) {
    if (msg.op === 'closed') return this.finish?.()
    if (this.closed) return
    const ui = this.ui
    switch (msg.op) {
      case 'status':
        if (msg.starting) clearTimeout(this.timer)
        ui.status(msg.value)
        break
      case 'device':
        this.encoderKind = ['hw','sw','hybrid'].includes(msg.value.kind) ? msg.value.kind : undefined
        this.fpsLimit = msg.value.fps
        this.fastSoftware = this.encoderKind === 'sw' && this.fpsLimit === 120 && msg.value.codec !== 'h264'
        ui.device(msg.value.name, msg.value, this.relay)
        break
      case 'decoder': ui.decoder(msg.value); break
      case 'resize': ui.resize(msg.width, msg.height); break
      case 'locked':
        if (msg.focus !== this.focus) break
        this.locked = msg.value
        ui.locked(msg.value)
        break
      case 'picture':
        clearTimeout(this.timer)
        this.metrics.startup = msg.startup
        this.timer = setTimeout(() => this.fail('画面恢复超时', true, true), 8500)
        this.showPicture()
        break
      case 'sound':
        if (!msg.value) this.audio?.fail()
        else {
          this.audio.configured = true
          ui.soundChanged()
        }
        break
      case 'measure':
        this.onMeasure?.(msg)
        if (msg.report) this.onMeasure = null
        break
      case 'paste': ui.paste(msg); break
      case 'target': this.onTarget?.(msg); break
      case 'watchRefresh': this.watchRefresh(); break
      case 'checkInput': this.activity(); break
      case 'captureLimit':
        this.targetSize = msg.value
        ui.captureLimit()
        break
      case 'stats':
        msg.metrics.startup = this.metrics.startup
        this.metrics = msg.metrics
        if (this.audio) {
          this.audio.queuedMs = msg.metrics.audio?.queuedMs ?? 0
          this.audio.signal = msg.audioSignal
        }
        ui.stats(msg.value)
        break
      case 'failed': this.fail(msg.reason, msg.retryable, msg.videoError, msg.alternatives)
    }
  }

  // Include time spent in the window's event queue in the same expiry
  // budget as the worker and both network hops.
  send(value, stamp = performance.now()) {
    this.port?.postMessage({op:'input', value, at:performance.timeOrigin + stamp})
  }

  activity() {
    this.port?.postMessage({op:'activity'})
  }

  measure(callback) {
    this.onMeasure = callback
    this.port?.postMessage({op:'measure', enabled:Boolean(callback)})
  }

  watchTarget(color, callback) {
    this.onTarget = callback
    this.port?.postMessage({op:'target', color})
  }

  visibility(hidden) {
    // A change during decoder probing has no live transport to gate.
    if (!this.port) return
    this.locked = true
    cancelAnimationFrame(this.refresh)
    this.refresh = null
    this.port.postMessage({op:'visibility', hidden, focus:++this.focus})
  }

  fail(reason, retryable = false, videoError = false, alternatives) {
    if (this.closed) return
    if (videoError && !this.streaming) {
      // Never expand an offer or retry an already attempted format. A manual
      // selection can only restore the previous working settings.
      if (this.offers && Array.isArray(alternatives)) {
        const next = this.offers.filter(offer => alternatives.includes(offer.codec))
        if (next.length && next.length < this.offers.length) {
          const output = this.audio?.takeContext()
          this.ui.nextCodec(this.close(true), output, next, this.began)
          return
        }
      }
      if (this.ui.restore) {
        const output = this.audio?.takeContext()
        this.ui.restore(this.close(true), output)
        return
      }
    }
    const output = retryable ? this.audio?.takeContext() : null
    const wasStreaming = this.streaming
    this.close()
    this.ui.failed(reason, retryable, output, wasStreaming)
  }

  close(graceful = false) {
    if (this.closed) return
    this.closed = true
    this.streaming = false
    clearTimeout(this.timer)
    cancelAnimationFrame(this.paint)
    cancelAnimationFrame(this.refresh)
    this.abort?.abort()
    this.audio?.close()
    const port = this.port
    if (!port) return
    port.postMessage({op:'close', graceful})
    if (!graceful) {
      port.close()
      return
    }
    return new Promise(resolve => {
      const timer = setTimeout(() => this.finish(), 2600)
      this.finish = () => {
        clearTimeout(timer)
        port.close()
        resolve()
      }
    })
  }
}
