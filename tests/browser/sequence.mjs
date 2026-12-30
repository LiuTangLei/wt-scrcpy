import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { statSync } from 'node:fs'
import { join } from 'node:path'

// Index complete compressed frames without assuming a fixed packet size.
export function indexFrames(dir, format, name, frameCount) {
  const {packets} = JSON.parse(execFileSync('ffprobe', ['-v','error','-f',format,
    '-show_packets','-show_entries','packet=size,flags,pos','-of','json',name], {cwd:dir}))
  assert.equal(packets.length, frameCount)
  let offset = 0
  const frames = packets.map(({flags,pos,size}) => {
    assert.equal(Number(pos), offset)
    offset += Number(size)
    return [flags.includes('K'),Number(pos),Number(size)]
  })
  assert(frames[0][0] && frames.some(f => !f[0]))
  assert.equal(offset, statSync(join(dir,name)).size)
  return frames
}
