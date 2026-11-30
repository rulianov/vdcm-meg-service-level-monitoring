import { goldenPath } from '@/test/pathFixtures'
import { buildFlow, type FlowGraph } from './flowModel'
import { loopbackNoteText } from './loopback'
import { buildModel, pathAsText } from './model'

/*
 * an internal note that is not part of this repository section 9: loopbacks over SRT, RIST and HTTP (synthetic, internal/path/loopback_protocols_test.go).
 * `checked_loopback_srt_chain` is a transcoder whose SRT listener output its own caller input dials (192.0.2.27:34003), `checked_loopback_srt_return`
 * the service of that input, `checked_loopback_abr_packager` a transcoder whose packager publishes HLS that an input of the same device pulls back.
 * The members of the SRT input carry a stream ID; it is never in a picture, a sentence or the text.
 */

const SECRET = 'sid-secret'
const marked = (g: FlowGraph) =>
  g.hops.flatMap((h) => h.nodes.filter((n) => n.pills.some((p) => p.id === 'loopback')).map((n) => `${h.vdcmName} ${n.row?.label ?? n.id}`))
const pillTitle = (g: FlowGraph) => g.hops.flatMap((h) => h.nodes).flatMap((n) => n.pills).find((p) => p.id === 'loopback')?.title

describe('an SRT loopback', () => {
  it('marks the listener output on the transcoder and says the address both ends meet on', () => {
    const p = goldenPath('checked_loopback_srt_chain', 's1')
    const g = buildFlow(p, true)
    expect(marked(g)).toEqual(['Transcoder OUT SRT listener :34003'])
    expect(pillTitle(g)).toBe(
      'Looped back: Transcoder also takes this output back in on its own input SRT caller :20001 over SRT 192.0.2.27:34003, for the service News 24 return. That return is not a step of this path.',
    )
    expect(g.wires.every((w) => w.ends.fromDevice !== w.ends.toDevice)).toBe(true)
    expect(loopbackNoteText(p.loopbacks?.[0] ?? (undefined as never))).toBe(
      'Transcoder sends SRT listener :34003 and also takes it back in on its own input SRT caller :20001 over SRT 192.0.2.27:34003',
    )
  })

  it('marks the caller input of the service the loopback starts', () => {
    const p = goldenPath('checked_loopback_srt_return', 's1')
    const g = buildFlow(p, true)
    expect(marked(g)).toEqual(['Transcoder IN SRT caller :20001'])
    expect(pillTitle(g)).toBe(
      "Looped back: this input takes back Transcoder's own output SRT listener :34003 over SRT 192.0.2.27:34003 (in the service News 24). Nothing else feeds it.",
    )
  })

  it('never shows the stream ID of the SRT input: not in the picture, the rows, the sentences or the text', () => {
    for (const name of ['checked_loopback_srt_chain', 'checked_loopback_srt_return']) {
      const p = goldenPath(name, 's1')
      expect(JSON.stringify(p)).not.toContain(SECRET)
      expect(JSON.stringify(buildFlow(p, true, { expandAll: true }))).not.toContain(SECRET)
      expect(JSON.stringify(buildModel(p, true, { expandAll: true }))).not.toContain(SECRET)
      expect(JSON.stringify(pathAsText(p))).not.toContain(SECRET)
    }
  })
})

describe('an HTTP loopback through the server the packager publishes to', () => {
  const p = goldenPath('checked_loopback_abr_packager', 's1')

  it('marks the packager, not a wire, and names the server', () => {
    const g = buildFlow(p, true, { expandAll: true })
    expect(marked(g)).toEqual(['Transcoder Packager DASH + HLS'])
    expect(pillTitle(g)).toBe(
      'Looped back: Transcoder also pulls what this packager publishes back in on its own input HLS :20002 through the server at https://cdn.example.net/hls/news24.m3u8, for the service News 24 check. That return is not a step of this path.',
    )
    expect(loopbackNoteText(p.loopbacks?.[0] ?? (undefined as never))).toBe(
      'Transcoder publishes with packager origin and also pulls it back in on its own input HLS :20002 through the server at https://cdn.example.net/hls/news24.m3u8',
    )
  })

  it('says it in "Path as text" on the line of the packager', () => {
    const lines = pathAsText(p).flatMap((h) => h.lines)
    expect(lines.filter((l) => l.startsWith('Looped back'))).toHaveLength(1)
  })
})
