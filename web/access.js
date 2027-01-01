import { t } from './locale.js'

const $ = id => document.getElementById(id)
const storage = 'wt-scrcpy.unlock'
const automatic = 'wt-scrcpy.remember'
const bytes = size => crypto.getRandomValues(new Uint8Array(size))
const encode = data => btoa(String.fromCharCode(...new Uint8Array(data)))
const decode = text => Uint8Array.from(atob(text), c => c.charCodeAt(0))
const utf8 = new TextEncoder()

// The passkey unwraps a local copy. The gateway still authenticates the
// normal key and never receives a credential ID, assertion or PRF output.
async function cipher(raw, usage) {
  if (raw?.byteLength !== 32) throw new Error()
  try {
    return await crypto.subtle.importKey('raw', raw, 'AES-GCM', false, [usage])
  } finally {
    new Uint8Array(raw).fill(0)
  }
}

function parameters(iv) {
  return {name:'AES-GCM', iv, additionalData:utf8.encode('wt-scrcpy\0' + location.origin)}
}

// Keep only the sealed text in localStorage. A non-extractable key in
// IndexedDB allows this origin to reconnect without a verification prompt.
// Never use this key for a copy protected by a passkey.
function browserKey(mode, request) {
  return new Promise((resolve, reject) => {
    const open = indexedDB.open('wt-scrcpy', 1)
    open.onupgradeneeded = () => open.result.createObjectStore('keys')
    open.onerror = open.onblocked = () => reject(new Error())
    open.onsuccess = () => {
      const db = open.result
      try {
        const tx = db.transaction('keys', mode)
        const op = request(tx.objectStore('keys'))
        tx.oncomplete = () => resolve(op.result)
        tx.onabort = () => reject(tx.error)
      } catch (error) {
        reject(error)
      } finally {
        db.close()
      }
    }
  })
}

async function seal(key, text) {
  const iv = bytes(12), clear = utf8.encode(text)
  try {
    const sealed = await crypto.subtle.encrypt(parameters(iv), key, clear)
    return {iv:encode(iv), sealed:encode(sealed)}
  } finally {
    clear.fill(0)
  }
}

async function unseal(key, record, name) {
  const {iv, sealed} = JSON.parse(record)
  const clear = new Uint8Array(await crypto.subtle.decrypt(parameters(decode(iv)), key, decode(sealed)))
  try {
    if (record !== localStorage.getItem(name)) throw new Error()
    return new TextDecoder().decode(clear)
  } finally {
    clear.fill(0)
  }
}

async function evaluate(id, salt, signal) {
  const credential = await navigator.credentials.get({signal, publicKey:{
    challenge:bytes(32), rpId:location.hostname, userVerification:'required',
    allowCredentials:[{type:'public-key', id:decode(id), transports:['internal']}],
    extensions:{prf:{eval:{first:decode(salt)}}},
  }})
  if (encode(credential.rawId) !== id) throw new Error()
  return credential.getClientExtensionResults().prf?.results?.first
}

async function register(signal) {
  const first = bytes(32)
  const credential = await navigator.credentials.create({signal, publicKey:{
    challenge:bytes(32),
    rp:{id:location.hostname, name:'wt-scrcpy'},
    user:{id:bytes(32), name:'wt-scrcpy', displayName:'wt-scrcpy'},
    pubKeyCredParams:[{type:'public-key', alg:-7}, {type:'public-key', alg:-257}],
    authenticatorSelection:{authenticatorAttachment:'platform', residentKey:'required', userVerification:'required'},
    extensions:{prf:{eval:{first}}},
  }})
  const prf = credential.getClientExtensionResults().prf
  if (!prf?.enabled) throw new Error()
  return {id:encode(credential.rawId), salt:encode(first), raw:prf.results?.first}
}

async function unlock(record, signal) {
  if (!record || record.length > 2500) throw new Error()
  const {id, salt} = JSON.parse(record)
  const key = await cipher(await evaluate(id, salt, signal), 'decrypt')
  return unseal(key, record, storage)
}

function desktop() {
  const hint = $('desktopHint')
  $('token').required = false
  $('manualKey').hidden = true
  $('desktopKey').hidden = false
  $('keyLabel').removeAttribute('for')
  $('privacy').textContent = t('按 Ctrl+C 可在启动窗口停止共享')
  $('accessGuide').textContent = t('本机连接时，先点连接，核对启动窗口和网页上的六位数字。相同才在启动窗口按回车，输入其他内容可拒绝。')
  function reset() {
    hint.classList.remove('compare')
    hint.textContent = t('点连接后，在启动窗口核对数字')
    $('keyLabel').textContent = t('本机 USB 连接')
  }
  reset()
  return {
    active:true, reset, submit:'连接设备', waiting:'等待本机确认',
    async unlock(signal) {
      const key = crypto.randomUUID()
      const body = await crypto.subtle.digest('SHA-256', utf8.encode(key))
      const response = await fetch('/approve', {method:'POST', body, signal, credentials:'omit', redirect:'error'})
      if (response.status === 409) throw new Error('busy')
      const code = response.headers.get('X-WT-Confirm')
      if (!response.ok || !/^\d{6}$/.test(code)) throw new Error('unavailable')
      signal.throwIfAborted()
      hint.classList.add('compare')
      hint.textContent = code.slice(0,3) + ' ' + code.slice(3)
      $('keyLabel').textContent = t('核对数字后在启动窗口按回车')
      if (await response.text() !== 'approved') throw new Error('denied')
      return key
    },
    failure(error) {
      if (error.message === 'busy') return '已有连接或正在等待确认，请先结束上一次连接。'
      if (error.message === 'denied') return '未获本机授权，请核对数字后在启动窗口按回车。'
      return '本机服务不可用，请重新启动。'
    },
  }
}

export function bindAccess({currentKey, clearInput, notify}) {
  if (document.documentElement.hasAttribute('data-desktop')) return desktop()
  const popup = $('passkeyDialog'), action = $('passkeyAction'), hint = $('passkeyHint')
  const manage = $('passkeySettings'), quick = $('quickKey'), toggle = $('switchKey')
  const remember = $('remember'), remembered = $('rememberedKey')
  let supported = false, pending, operation, used
  let canRemember = false
  try {
    canRemember = location.protocol === 'https:' && !!window.indexedDB && !!window.localStorage
  } catch { /* Site storage may be disabled. */ }
  function saved(name = storage) {
    try { return localStorage.getItem(name) } catch { return null }
  }
  function copy() {
    const value = canRemember && !saved() && saved(automatic)
    return value && value !== 'off' ? value : null
  }
  $('rememberGuide').hidden = !canRemember
  function choose(use) {
    const stored = Boolean(saved())
    const active = stored && use
    const auto = !!copy()
    remembered.hidden = $('forgetLive').hidden = !auto
    $('rememberRow').hidden = stored || auto || !canRemember
    remember.checked = canRemember && saved(automatic) !== 'off'
    toggle.hidden = !stored
    toggle.textContent = t(active ? '改用密钥' : '使用通行密钥')
    $('token').required = !active && !auto
    $('manualKey').hidden = active || auto
    quick.hidden = !active
    if (auto) $('keyLabel').removeAttribute('for')
    else $('keyLabel').htmlFor = active ? 'quickKey' : 'token'
    $('keyLabel').textContent = t(active ? '快速连接' : auto ? '自动连接' : '连接密钥')
    $('privacy').textContent = t(auto ? '断开后，下次打开仍会自动连接' : stored ? '此浏览器已保存密钥的加密副本' :
      remember.checked ? '仅在个人设备上开启自动连接' : '传输已加密，密钥仅用于本次连接')
    if (!document.body.classList.contains('busy')) $('submit').querySelector('span').textContent = t(active ? '验证并连接' : '连接设备')
    manage.hidden = !stored && !supported
    $('passkeyState').textContent = t(stored ? '管理' : '设置')
  }
  // Delete the ciphertext synchronously. A slow IndexedDB cleanup must
  // never resurrect a forgotten key on a subsequent launch.
  function forget(off) {
    if (off) localStorage.setItem(automatic, 'off')
    else localStorage.removeItem(automatic)
    browserKey('readwrite', store => store.delete('auto')).catch(() => {})
    choose(true)
  }
  function forgetError() {
    const message = '无法忘记密钥，请清除此网站的数据。'
    if (currentKey()) notify(message)
    else {
      $('error').textContent = t(message)
      $('error').hidden = false
    }
  }
  $('forgetKey').onclick = $('forgetLive').onclick = () => {
    $('moreDialog').close()
    try {
      clearInput()
      forget(true)
      if (currentKey()) notify('已忘记密钥，本次连接仍有效')
    } catch { forgetError() }
  }
  remember.onchange = () => {
    try {
      if (remember.checked) localStorage.removeItem(automatic)
      else localStorage.setItem(automatic, 'off')
    } catch { canRemember = false }
    choose(true)
  }
  window.addEventListener('storage', event => {
    if (event.key && ![automatic, storage].includes(event.key)) return
    if (!$('token').value && !document.body.classList.contains('busy')) choose(true)
  })
  async function connected() {
    if ($('rememberRow').hidden || !remember.checked || saved() || saved(automatic)) return
    const secret = currentKey()
    if (!secret) return
    try {
      const key = await crypto.subtle.generateKey({name:'AES-GCM', length:256}, false, ['encrypt','decrypt'])
      const record = await seal(key, secret)
      if (secret !== currentKey() || saved() || saved(automatic)) return
      await browserKey('readwrite', store => store.put(key, 'auto'))
      if (secret !== currentKey() || saved() || saved(automatic)) return
      localStorage.setItem(automatic, JSON.stringify(record))
      choose(true)
    } catch {
      if (secret === currentKey()) notify('此浏览器无法保存密钥，下次请手动连接')
    }
  }
  function rejected() {
    if (!used || used !== copy()) return
    try { forget(false) } catch { forgetError() }
  }
  function show() {
    $('moreDialog').close()
    const stored = saved()
    hint.textContent = t(stored
      ? '移除后，这个浏览器将需要重新输入密钥。密码管理器中的通行密钥和其他设备不受影响。'
      : '仅在个人设备上开启。浏览器会用通行密钥加密并保存连接密钥。下次通过系统验证即可连接。请保留原始配置，以便清除网站数据或更换设备后使用。')
    action.textContent = t(stored ? '移除本机副本' : '创建通行密钥')
    action.classList.toggle('remove', Boolean(stored))
    action.disabled = false
    $('passkeyError').hidden = true
    popup.showModal()
    action.onclick = async () => {
      action.disabled = true
      $('passkeyError').hidden = true
      const {signal} = operation = new AbortController()
      try {
        if (stored) {
          if (saved() === stored) localStorage.removeItem(storage)
        } else {
          // Some authenticators evaluate PRF only on assertion. Keep the
          // second prompt on an explicit button with fresh user activation.
          let raw
          if (pending) raw = await evaluate(pending.id, pending.salt, signal)
          else {
            const created = await register(signal)
            if (!popup.open || signal.aborted) return
            pending = {id:created.id, salt:created.salt}
            raw = created.raw
            if (!raw) {
              hint.textContent = t('通行密钥已创建。请再验证一次，完成本机加密。')
              action.textContent = t('验证并保存')
              return
            }
          }
          const key = await cipher(raw, 'encrypt')
          if (!currentKey() || signal.aborted) return
          const record = await seal(key, currentKey())
          if (!popup.open || !currentKey() || signal.aborted || saved()) return
          if (copy()) forget(true)
          localStorage.setItem(storage, JSON.stringify({...pending, ...record}))
        }
        popup.close()
        choose(true)
        if (currentKey()) notify(stored ? '已移除本机副本' : '快速连接已开启')
      } catch (error) {
        if (signal.aborted) return
        $('passkeyError').textContent = t(error.name === 'NotAllowedError' ? '未完成验证。' : '无法保存更改，请检查通行密钥和浏览器存储权限。')
        $('passkeyError').hidden = false
      } finally {
        if (!signal.aborted) action.disabled = false
      }
    }
  }
  popup.addEventListener('close', () => {
    operation?.abort()
    pending = null
  })
  manage.onclick = quick.onclick = show
  toggle.onclick = () => {
    clearInput()
    choose(quick.hidden)
    if (quick.hidden) $('token').focus()
  }
  if (location.protocol === 'https:' && !/^[\d.]+$|:/.test(location.hostname) && window.PublicKeyCredential) {
    Promise.all([
      PublicKeyCredential.getClientCapabilities?.(),
      PublicKeyCredential.isUserVerifyingPlatformAuthenticatorAvailable?.(),
    ]).then(([caps, available]) => {
      supported = available && caps?.['extension:prf'] === true
      if (supported) manage.hidden = $('quickGuide').hidden = false
    }).catch(() => {})
  }
  choose(true)
  return {
    connected, rejected,
    get automatic() { return !remembered.hidden },
    get active() { return !quick.hidden || !remembered.hidden },
    get submit() { return quick.hidden ? '连接设备' : '验证并连接' },
    get waiting() { return remembered.hidden ? '请用通行密钥验证' : '正在自动连接' },
    failure(error) {
      if (!remembered.hidden) {
        rejected()
        return '无法读取已保存的密钥，请重新输入'
      }
      return error.name === 'NotAllowedError' ? '未完成验证。' : '未能解锁。可以重试或改用连接密钥。'
    },
    async unlock(signal) {
      if (remembered.hidden) return unlock(saved(), signal)
      used = copy()
      if (!used || used.length > 1024) throw new Error()
      const key = await browserKey('readonly', store => store.get('auto'))
      signal.throwIfAborted()
      if (!key || used !== copy()) throw new Error()
      return unseal(key, used, automatic)
    },
    reset() {
      used = null
      choose(true)
    },
  }
}
