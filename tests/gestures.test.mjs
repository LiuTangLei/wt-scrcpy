import assert from 'node:assert/strict'
import test from 'node:test'
import { gestureKey, gestureMode, readView, saveView } from '../web/gestures.js'
import { bindInput, devicePoint, sameVideoShape } from '../web/input.js'

test('a coalesced swipe sends one movement with a bounded per-finger trail and the original lift time', () => {
  const saved = {document:globalThis.document, window:globalThis.window}
  const listeners = {}
  const canvas = {
    width:400, height:800, classList:{contains:() => false},
    parentElement:{classList:{add() {}, remove() {}}},
    addEventListener(name, fn) { listeners[name] = fn },
    setPointerCapture() {},
    getBoundingClientRect:() => ({left:0, top:0, width:400, height:800}),
  }
  const point = (x,t,pointerId = 1) => ({pointerId, clientX:x, clientY:200, timeStamp:t, button:0, preventDefault() {}})
  const messages = []
  try {
    globalThis.document = {activeElement:canvas, addEventListener() {}}
    globalThis.window = {addEventListener() {}}
    bindInput(canvas, m => messages.push(m), () => true)
    listeners.pointerdown(point(20, 100))
    listeners.pointerdown(point(300, 103, 2))
    const batch = Array.from({length:8}, (_,i) => point(40 + 20*i, 108 + 8*i))
    listeners.pointermove({...batch.at(-1), getCoalescedEvents:() => batch})
    listeners.pointerup(point(180, 172))
    listeners.pointerup(point(300, 174, 2))
    assert.deepEqual(messages.map(m => m.type), ['down','down','move','up','up'])
    const [, , move, up, tap] = messages
    assert.equal(move.atMs, 164)
    assert.equal(up.atMs, 172)
    assert.equal(up.seq, move.seq + 1)
    assert.deepEqual(up.trail.map(p => [p.x,p.age]), [[180,8],[160,16],[140,24],[120,32],[100,40],[80,48]])
    assert.deepEqual(tap.trail, [])
    listeners.pointerdown(point(0, 200))
    listeners.pointermove(point(40, 216))
    listeners.pointerup(point(40, 280))
    assert.deepEqual(messages.at(-1).trail, [])
  } finally {
    for (const [name, value] of Object.entries(saved)) {
      if (value === undefined) delete globalThis[name]
      else globalThis[name] = value
    }
  }
})

test('Ultra is the first preset on every screen and deliberate choices persist', () => {
  const descriptor = Object.getOwnPropertyDescriptor(globalThis, 'localStorage')
  let saved
  Object.defineProperty(globalThis, 'localStorage', {configurable:true, value:{
    getItem: () => saved, setItem: (_, value) => { saved = value },
  }})
  try {
    for (const handset of [true, false]) {
      saved = undefined
      assert.equal(readView(handset).preset, 'detail')
      saved = JSON.stringify({quality:'fast', fps:120, codec:'av1', side:'left'})
      const view = readView(handset)
      assert.equal(view.preset, 'detail')
      assert.deepEqual([view.fps, view.codec, view.side], [120, 'av1', 'left'])
      saveView({...view, preset:'balanced'})
      assert.equal(readView(handset).preset, 'balanced')
      assert(!Object.hasOwn(JSON.parse(saved), 'quality'))
    }
  } finally {
    if (descriptor) Object.defineProperty(globalThis, 'localStorage', descriptor)
    else delete globalThis.localStorage
  }
})

test('only like-shaped encoder resizes can retain an active gesture', () => {
  const phone = {width:460, height:1024}
  assert(sameVideoShape(phone, 720, 1600))
  assert(sameVideoShape(phone, 232, 512))
  assert(!sameVideoShape(phone, 1024, 460))
  assert(!sameVideoShape(phone, 720, 1280))
  assert(!sameVideoShape({width:504,height:508}, 508, 504))
})

test('handle ignores tap jitter, distinguishes vertical repositioning and permits retraction', () => {
  assert.equal(gestureMode(4, -4), null)
  assert.equal(gestureMode(6, 24), 'move')
  assert.equal(gestureMode(-12, -3), 'cancel')
  for (const [dy, key] of [[-50,'Home'],[0,'Back'],[44,'Recent']]) {
    assert.equal(gestureMode(54, dy), 'choose')
    assert.equal(gestureKey(54, dy), key)
    assert.equal(gestureKey(10, dy), null)
  }
})

test('CSS rotation maps all corners and fractional touch positions into the original video, clamping capture outside', () => {
  const r = {left:32.5, top:59.75, width:352, height:704}
  const at = (x,y,turned) => {
    const event = {clientX:r.left + x*r.width, clientY:r.top + y*r.height}
    const p = devicePoint(r, 1920, 960, event, turned)
    assert.deepEqual([p.w, p.h], [1920, 960])
    return [p.x, p.y]
  }
  assert.deepEqual(at(.25,.75,false), [480,720])
  assert.deepEqual(at(0,0,true), [0,959])
  assert.deepEqual(at(1,0,true), [0,0])
  assert.deepEqual(at(0,1,true), [1919,959])
  assert.deepEqual(at(1,1,true), [1919,0])
  assert.deepEqual(at(.25,.75,true), [1440,720])
  assert.deepEqual(at(1.1,-.1,true), [0,0])
  assert.deepEqual(at(1.1,-.1,false), [1919,0])
})
