// Only the page may unlock the AudioContext with a trusted gesture. Keep
// the hardware output across codec switches and replace its playout queue.
const worklets = new WeakMap()

export class AudioOutput {
  constructor(context, changed) {
    this.context = context
    this.changed = changed
    this.muted = this.failed = this.closed = false
    this.queuedMs = 0
    context.onstatechange = () => this.update()
  }

  async prepare() {
    try {
      if (this.context.sampleRate !== 48000) throw new Error('Unsupported output rate')
      // The processor registration lives as long as its AudioContext.
      // Reconnecting during a backend restart must not fetch it again.
      if (!worklets.has(this.context)) {
        worklets.set(this.context, this.context.audioWorklet.addModule(new URL('./playout.js', import.meta.url)))
      }
      await worklets.get(this.context)
      if (this.closed) return
      this.node = new AudioWorkletNode(this.context, 'wt-playout', {
        numberOfInputs:0, numberOfOutputs:1, outputChannelCount:[2],
      })
      this.node.onprocessorerror = () => this.fail()
      this.volume = this.context.createGain()
      this.volume.gain.value = this.paused ? 0 : 1
      this.node.connect(this.volume)
      this.volume.connect(this.context.destination)
      return this.node.port
    } catch {
      this.fail()
    }
  }

  get paused() {
    return this.muted || this.context.state !== 'running'
  }

  update() {
    if (this.closed) return
    if (this.volume) this.volume.gain.value = this.paused ? 0 : 1
    this.changed()
  }

  resumeFromGesture() {
    if (this.closed || this.muted || !this.paused || this.resuming) return
    this.resuming = true
    this.context.resume().catch(() => {}).finally(() => { this.resuming = false })
  }

  setMuted(muted) {
    this.muted = muted
    if (muted) this.signal = undefined
    this.update()
    if (!muted && this.context.state !== 'running') return this.context.resume()
    return Promise.resolve()
  }

  fail() {
    if (this.closed) return
    this.failed = true
    this.close()
    this.changed()
  }

  takeContext() {
    if (this.closed) return null
    this.close(true)
    return this.context
  }

  close(keepContext = false) {
    if (this.closed) return
    this.closed = true
    this.context.onstatechange = null
    this.node?.disconnect()
    this.volume?.disconnect()
    if (!keepContext) this.context.close().catch(() => {})
  }
}
