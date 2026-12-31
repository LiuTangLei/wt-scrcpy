// The page and the worker share the same validation. Only the web page
// names the destination and trust mode. /config cannot redirect a key.
export async function readConfig(signal, restarting = false) {
  const request = () => fetch('/config', {cache:'no-store', redirect:'error', signal})
  let response = await request()
  // An active transport can close just before the proxy's backend is
  // listening again. Recheck the public endpoint once, before dialing.
  if (restarting && [502, 503, 504].includes(response.status) && !response.headers.has('Retry-After')) {
    response.body?.cancel().catch(() => {})
    await new Promise(resolve => setTimeout(resolve, 200))
    signal.throwIfAborted()
    response = await request()
  }
  if (!response.ok) throw new Error('config')
  return response.json()
}

export function connection({endpoint, pins, relay}, host, pinned) {
  const url = new URL(endpoint)
  if (typeof relay !== 'boolean' || url.host !== host || endpoint !== 'https://' + host + '/control') throw new Error('endpoint')
  const options = {requireUnreliable:true, congestionControl:'low-latency'}
  if (pinned) {
    if (!Array.isArray(pins) || !pins.length || pins.length > 2) throw new Error('pins')
    options.serverCertificateHashes = pins.map(pin => {
      if (typeof pin !== 'string' || pin.length !== 44) throw new Error('pin')
      const value = Uint8Array.from(atob(pin), c => c.charCodeAt(0))
      if (value.length !== 32) throw new Error('pin')
      return {algorithm:'sha-256', value}
    })
  } else if (pins !== null || location.protocol !== 'https:' || url.hostname !== location.hostname) {
    throw new Error('unexpected trust mode')
  }
  return {endpoint, options, relay}
}
