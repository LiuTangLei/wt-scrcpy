import assert from 'node:assert/strict'
import test from 'node:test'
import { connection, readConfig } from '../web/gateway.js'

const host = '[2001:db8::5]:8443'
const endpoint = 'https://' + host + '/control'
const first = btoa('a'.repeat(32)), second = btoa('b'.repeat(32))
const config = {endpoint, relay:true, pins:[first,second]}

test('only a transient upstream failure on reconnect gets one more public GET', async t => {
  const controller = new AbortController()
  const {signal} = controller
  const replies = []
  const request = t.mock.method(globalThis, 'fetch', async (path, options) => {
    assert.equal(path, '/config')
    assert.deepEqual(options, {cache:'no-store', redirect:'error', signal})
    const reply = replies.shift()
    assert(reply)
    return reply
  })
  replies.push(new Response(null,{status:502}), new Response(null,{status:401}),
    new Response(null,{status:503, headers:{'Retry-After':'15'}}))
  await assert.rejects(readConfig(signal), /config/)
  await assert.rejects(readConfig(signal,true), /config/)
  await assert.rejects(readConfig(signal,true), /config/)
  assert.equal(request.mock.callCount(),3)
  replies.push(new Response(null,{status:504}), new Response(null,{status:502}))
  await assert.rejects(readConfig(signal,true), /config/)
  assert.equal(request.mock.callCount(),5)
  replies.push(new Response(null,{status:503}))
  const pending = readConfig(signal,true)
  controller.abort()
  await assert.rejects(pending, {name:'AbortError'})
  assert.equal(request.mock.callCount(),6)
})

test('a split IPv6 media address can use either leaf during a rotation', () => {
  const result = connection(config, host, true)
  assert.equal(result.endpoint, endpoint)
  assert.equal(result.relay, true)
  assert.equal(result.options.requireUnreliable, true)
  assert.deepEqual(result.options.serverCertificateHashes, [
    {algorithm:'sha-256', value:new Uint8Array(32).fill(97)},
    {algorithm:'sha-256', value:new Uint8Array(32).fill(98)},
  ])
})

test('a stale or misrouted config cannot change the destination or trust mode', () => {
  for (const url of ['https://elsewhere.example/control', 'https://user@' + host + '/control',
    endpoint.replace('8443','8444'), endpoint + '?', endpoint + '#', endpoint + '/..', 'http://' + host + '/control']) {
    assert.throws(() => connection({...config, endpoint:url}, host, true))
  }
  for (const pins of [null, undefined, first, [], [first,second,first], [btoa('x')], [btoa('a'.repeat(31))]]) {
    assert.throws(() => connection({...config, pins}, host, true))
  }
  globalThis.location = new URL('https://phone.example')
  try {
    const direct = {endpoint:'https://phone.example:9443/control', relay:false, pins:null}
    assert.equal(connection(direct, 'phone.example:9443', false).options.serverCertificateHashes, undefined)
    assert.throws(() => connection({...direct, pins:[first]}, 'phone.example:9443', false))
    assert.throws(() => connection(direct, 'phone.example:9443', true))
    assert.throws(() => connection({...config, pins:null}, host, false))
  } finally {
    delete globalThis.location
  }
})
