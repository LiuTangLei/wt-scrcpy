// Drive a real release executable with a process-local ADB test double. No host ADB server or real phone is used.
import assert from 'node:assert/strict'
import { execFileSync, spawn } from 'node:child_process'
import { createHash, X509Certificate } from 'node:crypto'
import { createSocket } from 'node:dgram'
import { once } from 'node:events'
import { chmodSync, copyFileSync, existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { get, createServer as createSite } from 'node:https'
import { request } from 'node:http'
import { createServer } from 'node:net'
import { tmpdir } from 'node:os'
import { dirname, join, resolve } from 'node:path'
import { chromium, webkit } from 'playwright-core'

const binary = resolve(process.argv[2] || '../../wt-scrcpy')
const jar = join(dirname(binary), 'wt-server-v5.2.jar')
export const pageTimeout = 12000
const engine = process.env.BROWSER || 'chromium'
const codec = process.env.CODEC || 'h264'
const language = process.env.LANG_TEST || 'en'
const encoders = {
  h264: ['libx264', 'h264'], h265: ['libx265', 'hevc'], av1: ['libsvtav1', 'obu'],
}
assert(Object.hasOwn(encoders, codec), 'Set CODEC to h264, h265 or av1')
assert(['chromium','webkit'].includes(engine), 'Set BROWSER to chromium or webkit')
const [encoder, format] = encoders[codec]

export function colors({generate, encoder, format}) {
  assert.equal(format,'h264')
  for (const color of ['blue', 'green']) generate('-i', 'color=c='+color+':size=160x320',
    '-frames:v','1','-pix_fmt','yuv420p','-c:v',encoder,'-tune','zerolatency','-f',format,'160-'+color)
}

// The direct gateway needs a free UDP port with the same number as TCP.
// The relay has a separate probe for its media endpoint.
async function probeAddress(relay) {
  for (let attempt = 0; ; attempt++) {
    const tcp = createServer()
    tcp.listen(0, '127.0.0.1')
    await once(tcp, 'listening')
    const port = tcp.address().port
    try {
      if (!relay) {
        const udp = createSocket('udp4')
        try {
          udp.bind(port, '127.0.0.1')
          await once(udp, 'listening')
        } finally {
          await new Promise(resolve => udp.close(resolve))
        }
      }
      return '127.0.0.1:' + port
    } catch (error) {
      if (error.code !== 'EADDRINUSE' || attempt === 7) throw error
    } finally {
      await new Promise(resolve => tcp.close(resolve))
    }
  }
}

export async function run(prepare, test, {network, manualDevice = false, localhost = false, desktop = false} = {}) {
  const dir = mkdtempSync(join(tmpdir(), 'wt-browser-'))
  const proxied = process.env.ROUTE === 'proxy'
  const ipv6 = proxied && process.env.IPV6_MEDIA === '1'
  const relay = proxied || localhost || manualDevice || !!network || process.env.ROUTE === 'relay'
  const read = file => readFileSync(join(dir, file), 'utf8').trim()
  const children = []
  let browser, site
  try {
    assert(existsSync(jar), 'Pass the path to an unpacked release executable')
    copyFileSync(jar, join(dir, 'expected.jar'))
    const adb = join(dir, 'adb')
    copyFileSync(new URL('./device.py', import.meta.url), adb)
    chmodSync(adb, 0o700)
    const env = {...process.env, PATH: dir + ':' + process.env.PATH, WT_TEST_DIR: dir}
    const generate = (...args) => execFileSync('ffmpeg', ['-nostdin', '-loglevel', 'error', '-f', 'lavfi', ...args], {
      cwd:dir, stdio:['ignore','ignore','pipe'],
    })
    prepare({generate, encoder, format, dir, codec})
    generate('-i', 'sine=frequency=931:sample_rate=48000:duration=0.6', '-ac', '2', '-c:a', 'aac', '-f', 'adts', 'signal.aac')
    let token, startDevice, restartRelay, launcher
    const start = async args => {
      if (!desktop) execFileSync(binary, ['-check', ...args], {cwd: dir, env})
      const child = spawn(binary, args, {cwd: dir, env, stdio:[desktop ? 'pipe' : 'ignore','ignore','pipe']})
      children.push(child)
      const ready = once(child.stderr, 'data', {signal: AbortSignal.timeout(8000)})
      child.stderr.on('data', line => process.stderr.write(line))
      await ready
      return child
    }
    const addr = await probeAddress(relay)
    // WebAuthn requires a hostname. Bind the same loopback sockets.
    const host = localhost ? 'localhost' : '127.0.0.1'
    const origin = (relay ? 'https://' : 'http://') + host + ':' + addr.split(':')[1]
    const serve = ['-listen', addr]
    const launch = {channel: process.env.BROWSER_CHANNEL || undefined}
    // Exercise foreground gestures in a real window on the macOS runner.
    // Local tests stay headless and never take over a developer's desktop.
    if (engine === 'webkit' && process.platform === 'darwin' && process.env.GITHUB_ACTIONS === 'true') {
      launch.headless = false
    }
    let trust
    if (relay) {
      const udp = createSocket(ipv6 ? 'udp6' : 'udp4')
      udp.bind(0, ipv6 ? '::1' : '127.0.0.1')
      await once(udp, 'listening')
      const port = udp.address().port
      const listen = (network || ipv6 ? '[::1]:' : '127.0.0.1:') + port
      if (network) network.attach(udp)
      else await new Promise(resolve => udp.close(resolve))
      const init = ['-init-relay', 'relay', '-origin', origin, '-media', ipv6 ? listen : ':' + port]
      if (proxied) init.push('-proxy')
      execFileSync(binary, init, {cwd:dir, env})
      token = read('relay/browser.wt-browser').split('\n').at(-1)
      writeFileSync(join(dir, 'test.cnf'), '[req]\ndistinguished_name=dn\nx509_extensions=leaf\n[dn]\n[leaf]\nsubjectAltName=IP:127.0.0.1,DNS:localhost\n')
      execFileSync('openssl', ['req','-x509','-newkey','ec','-pkeyopt','ec_paramgen_curve:prime256v1','-pkeyopt','ec_param_enc:named_curve',
        '-nodes','-days','2','-subj','/CN=127.0.0.1','-config','test.cnf','-keyout','test.key','-out','test.pem'],
        {cwd:dir, stdio:['ignore','ignore','pipe']})
      const cert = new X509Certificate(read('test.pem'))
      if (engine === 'chromium') {
        const spki = cert.publicKey.export({type:'spki', format:'der'})
        launch.args = ['--ignore-certificate-errors-spki-list=' + createHash('sha256').update(spki).digest('base64')]
        if (localhost) launch.args.push('--host-resolver-rules=MAP localhost 127.0.0.1')
      }
      const gateway = ['-relay', 'relay', '-udp-listen', listen]
      const device = ['-connect', 'relay/device.wt-device', '-serial', 'wt-test']
      if (proxied) {
        // Terminate only HTTPS here. Use the release's real transport
        // pins and the private device setup, without injecting trust.
        const publicHost = new URL(origin).host
        let backend
        site = createSite({cert:read('test.pem'), key:read('test.key')}, (req,res) => {
          assert.equal(req.headers.host, publicHost)
          if (!backend) return res.destroy()
          const upstream = request('http://' + backend + req.url, {headers:{host:publicHost}}, response => {
            res.writeHead(response.statusCode, response.headers)
            response.pipe(res)
          })
          upstream.on('error', () => res.destroy())
          upstream.end()
        })
        site.listen(Number(addr.split(':')[1]),'127.0.0.1')
        await once(site,'listening')
        backend = await probeAddress(true)
        const args = [...gateway, '-listen', backend]
        let server = await start(args)
        restartRelay = async () => {
          const exited = once(server, 'exit')
          server.kill('SIGTERM')
          await exited
          server = await start(args)
        }
      } else {
        trust = {url: 'https://' + host + ':' + port + '/control', hash: [...createHash('sha256').update(cert.raw).digest()]}
        await start([...serve, ...gateway, '-cert', 'test.pem', '-key', 'test.key'])
        device.push('-ca-file', 'test.pem')
      }
      startDevice = () => start(device)
      if (!manualDevice) await startDevice()
    } else if (desktop) {
      // The Linux launcher can be tested with a private xdg-open.
      assert.equal(process.platform, 'linux')
      writeFileSync(join(dir,'xdg-open'), '#!/bin/sh\nprintf "%s\\n" "$@" > opened\n',{mode:0o700})
      launcher = await start([...serve,'-open'])
    } else {
      execFileSync(binary, ['-generate-token', 'access.key'], {cwd: dir, env})
      token = read('access.key')
      await start([...serve, '-serial', 'wt-test', '-token-file', 'access.key'])
    }
    browser = await ({chromium, webkit}[engine]).launch(launch)
    const context = await browser.newContext({isMobile:true, hasTouch:true, viewport:{width:390,height:844}, locale:language})
    if (relay && engine === 'webkit') {
      // WebKit has no Chromium SPKI switch. Fetch only this fixture's
      // page assets over checked HTTPS. QUIC stays in the browser.
      const ca = read('test.pem')
      await context.route('**/*', async route => {
        const req = route.request()
        if (req.method() !== 'GET' || new URL(req.url()).origin !== origin) return route.abort()
        const res = await new Promise((resolve, reject) => get(req.url(), {ca}, resolve).on('error', reject))
        await route.fulfill({status:res.statusCode, headers:res.headers, body:Buffer.concat(await res.toArray())})
      })
    }
    const page = await context.newPage()
    if (launch.headless === false) await page.bringToFront()
    // Trust only this run's loopback leaf. QUIC uses a separate trust path.
    if (trust) await context.addInitScript(({url, hash}) => {
      const json = Response.prototype.json
      Response.prototype.json = async function() {
        const data = await json.call(this)
        if (this.url === location.origin + '/config') {
          if (data.endpoint !== url) throw new Error('Unexpected relay endpoint')
          if (data.pins !== null) throw new Error('Unexpected direct TLS mode')
          document.documentElement.setAttribute('data-pinned', '')
          data.pins = [btoa(String.fromCharCode(...hash))]
        }
        return data
      }
    }, trust)
    const errors = []
    page.on('pageerror', e => errors.push(e.message))
    page.setDefaultTimeout(pageTimeout)
    // Sample the actual 48 kHz worklet output, after the mute gain. Always
    // run it into a silent sink so the synthetic tone never reaches speakers.
    await page.addInitScript(() => {
      window.analysis = {frames:0, matches:0}
      const connect = AudioNode.prototype.connect
      AudioNode.prototype.connect = function(dest,...args) {
        if (dest !== this.context.destination) return connect.call(this,dest,...args)
        const ctx = this.context
        const analyser = ctx.createAnalyser()
        analyser.fftSize = 1024
        const sink = ctx.createGain()
        sink.gain.value = 0
        connect.call(this,analyser)
        connect.call(analyser,sink)
        connect.call(sink,dest)
        const samples = new Float32Array(analyser.fftSize)
        const tick = setInterval(() => {
          if (ctx.state === 'closed') return clearInterval(tick)
          if (ctx.state !== 'running') return
          analyser.getFloatTimeDomainData(samples)
          let crossings = 0
          for (let i=1; i<samples.length; i++) if (samples[i-1] <= 0 && samples[i]>0) crossings++
          if (crossings) window.analysis.frames++
          if (Math.abs(crossings*ctx.sampleRate/samples.length - 931) < 55) window.analysis.matches++
        },21)
        return dest
      }
    })
    await test({page, origin, language, engine, codec, relay, dir, read, token, errors, startDevice, restartRelay, launcher})
  } finally {
    await browser?.close()
    site?.close()
    site?.closeAllConnections()
    for (const child of children.reverse()) {
      if (!child.pid || child.exitCode !== null || child.signalCode !== null) continue
      const done = once(child, 'exit')
      child.kill('SIGTERM')
      await done
    }
    network?.close()
    rmSync(dir,{recursive:true,force:true})
  }
}

// Observe the actual media thread. Do not send a message per frame to the
// window, which is deliberately busy in the main-thread stress scenario.
export async function observeStream(page) {
  const worker = page.workers().find(w => w.url().endsWith('/transport.js'))
    || await page.waitForEvent('worker', w => w.url().endsWith('/transport.js'))
  await worker.evaluate(() => {
    const draw = OffscreenCanvasRenderingContext2D.prototype.drawImage
    const parse = JSON.parse
    const post = MessagePort.prototype.postMessage
    const observed = new WeakSet()
    const frames = [], limits = [], audio = [], gaps = [], padding = []
    let start, last, end, decoded=0, updated=0, callbacks=0, seen=0, startup
    let extended = 0
    const within = now => now >= start && now < end
    const tick = () => {
      if (within(performance.now())) {
        callbacks++
        if (frames.length > seen) updated++
        seen = frames.length
      }
      if (performance.now() < end) requestAnimationFrame(tick)
    }
    OffscreenCanvasRenderingContext2D.prototype.drawImage = function(frame,...args) {
      const value = draw.call(this,frame,...args)
      if (!(frame instanceof VideoFrame)) return value
      const now = performance.now()
      if (within(now)) frames.push({ms:now-start,gap:now-last,offset:now-frame.timestamp/1000})
      last = now
      return value
    }
    self.VideoDecoder = new Proxy(VideoDecoder, {
      construct(ctor,[callbacks]) {
        return new ctor({...callbacks, output(value) {
          if (within(performance.now())) decoded++
          callbacks.output(value)
        }})
      },
    })
    MessagePort.prototype.postMessage = function(message,...rest) {
      if (message?.pcm instanceof Float32Array) {
        if (!observed.has(this)) {
          observed.add(this)
          this.addEventListener('message', ({data}) => {
            const now = performance.now()
            if (data.extendedMs > extended && within(now)) padding.push({ms:now-start, extra:data.extendedMs-extended})
            extended = data.extendedMs
            if (data.gapMs && within(now)) gaps.push({ms:now-start,gap:data.gapMs})
          })
        }
        if (within(performance.now())) audio.push(performance.now()-start)
      } else if (message?.op === 'picture') startup = message.startup
      return post.call(this,message,...rest)
    }
    JSON.parse = function(...args) {
      const result = parse.apply(this,args)
      const now = performance.now()
      if (result?.type === 'pong' && within(now)) {
        limits.push({ms:Math.round(now-start),bps:result.targetRate,clockUs:result.clockUs,
          size:result.targetSize,captureQueueMs:result.captureQueueMs,frames:result.frames,skips:result.drops})
      }
      return result
    }
    self.startMonitor = ({epoch, duration}) => {
      start = epoch - performance.timeOrigin
      end = start + duration
      requestAnimationFrame(tick)
    }
    self.stopMonitor = () => ({frames,limits,audio,gaps,padding,decoded,updated,callbacks,startup,
      tail:end-start-(frames.at(-1)?.ms ?? 0)})
  })
  return worker
}
