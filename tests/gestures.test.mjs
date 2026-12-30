import assert from 'node:assert/strict'
import test from 'node:test'
import { gestureKey, gestureMode } from '../web/gestures.js'
import { devicePoint, sameVideoShape } from '../web/input.js'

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
