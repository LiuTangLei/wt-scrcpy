export const names = {h265: 'H.265', av1: 'AV1', h264: 'H.264'}
const profiles = {h265: 'hvc1.1.6.L120.B0', av1: 'av01.0.08M.08', h264: 'avc1.42E028'}
export const qualities = {
  fast: {size: 1024, mbps: 2}, balanced: {size: 1600, mbps: 4}, detail: {size: 3200, mbps: 20},
}
export const bitrate = (quality, fps) => qualities[quality].mbps * (fps === 120 ? 1.5 : 1)

// Stop accepting frames immediately. Let an in-flight decode release its
// surfaces before destroying the decoder when rotating or disconnecting.
export function retire(decoder) {
  if (!decoder || decoder.state === 'closed') return
  const close = () => { if (decoder.state !== 'closed') decoder.close() }
  if (decoder.state === 'configured') decoder.flush().then(close, close)
  else close()
}

export async function decoderConfig(codec, width, height) {
  const config = {codec, codedWidth: width, codedHeight: height, optimizeForLatency: true}
  for (const hardwareAcceleration of ['prefer-hardware', 'no-preference']) {
    const requested = {...config, hardwareAcceleration}
    const result = await VideoDecoder.isConfigSupported(requested).catch(() => null)
    if (result?.supported) return requested
  }
  return null
}

// Check the codec family before a user enters a key. A specific stream
// still needs its own size, profile and hardware preference check.
export async function availableDecoders() {
  const codecs = Object.keys(profiles)
  const configs = await Promise.all(codecs.map(codec => decoderConfig(profiles[codec])))
  return codecs.filter((_,i) => configs[i])
}

// A power-efficiency report is an additional ranking signal. It does not
// guarantee the browser will use a particular physical decoder.
export async function decoderOffers(mode, quality, fps) {
  // Probe the upper rate before Android selects its encoder in automatic mode.
  const target = fps || 120
  const height = qualities[quality].size
  const width = Math.round(height * 9 / 20 / 2) * 2
  const candidates = mode === 'auto' ? Object.keys(profiles) : [mode]
  const offers = await Promise.all(candidates.map(async codec => {
    const cfg = await decoderConfig(profiles[codec], width, height)
    if (!cfg) return null
    let efficient = false
    if (navigator.mediaCapabilities?.decodingInfo) {
      // WebKit checks the AV1 level against the requested frame rate.
      // Use 5.2 for 120 FPS, 5.1 for Ultra at 60 FPS and 4.1 otherwise.
      // The decoder itself uses the actual stream configuration.
      const level = target === 120 ? '14' : quality === 'detail' ? '13' : '09'
      const id = codec === 'av1' ? `av01.0.${level}M.08` : profiles[codec]
      const result = await navigator.mediaCapabilities.decodingInfo({
        type: 'file',
        video: {contentType: 'video/mp4; codecs="' + id + '"', width, height,
          framerate: target, bitrate: bitrate(quality, target) * 1e6},
      }).catch(() => null)
      efficient = Boolean(result?.supported && result.smooth && result.powerEfficient)
    }
    return {codec, preferHardware: cfg.hardwareAcceleration === 'prefer-hardware', efficient}
  }))
  return offers.filter(Boolean)
}
