import { mainBackupInput } from '@/test/flowFixtures'
import { goldPlaza, goldPlazaContext, inputUrl, inputUrlWithTs, megGridcastIdle, sameNameBackup, splicing } from '@/test/groupFixtures'
import { buildFlow, nodeSentence } from './flowModel'

/* The flow graph of a path of schema v3: pills, sentences and groups on the hop; a path without groups is unchanged. */

const flowOf = (p: Parameters<typeof buildFlow>[0], shared?: ReturnType<typeof goldPlazaContext>) => buildFlow(p, true, { ...(shared && { shared }) })
const lastHop = (g: ReturnType<typeof buildFlow>) => {
  const h = g.hops[g.hops.length - 1]
  if (!h) throw new Error('no hop')
  return h
}
const nodeOf = (g: ReturnType<typeof buildFlow>, id: string) => {
  const n = lastHop(g).nodes.find((x) => x.id === id)
  if (!n) throw new Error(`no node ${id}`)
  return n
}

describe('buildFlow of a path with groups', () => {
  it('carries the groups of the device, boxed, in drawing order', () => {
    const g = flowOf(goldPlaza(), goldPlazaContext())
    expect(lastHop(g).groups.map((x) => x.id)).toEqual(['x-a:input_ts', 'tc:svc_alternate', 'o-26007:out_alternate'])
    expect(g.hops[0]?.groups).toEqual([])
    expect(g.nodeCount).toBe(g.hops.reduce((n, h) => n + h.nodes.length, 0))
  })

  it('puts the leg pills on the inputs once, and the sentence says what the leg is', () => {
    const g = flowOf(goldPlaza(), goldPlazaContext())
    expect(nodeOf(g, 'x-a').pills.map((p) => p.text)).toEqual(['A', 'MAIN · ACTIVE'])
    const b = nodeOf(g, 'x-b')
    expect(b.pills.map((p) => p.text)).toEqual(['B', 'BACKUP · STANDBY', 'Backup service: Nova Tournament'])
    expect(nodeSentence(lastHop(g), b)).toContain('backup leg of input ts backup: standby, Backup service: Nova Tournament')
    expect(b.facts.find((f) => f.label === 'Redundancy')?.value).toBe(
      'backup leg of the input ts backup group (Floating · Always, ok): standby, Backup service: Nova Tournament',
    )
    expect(b.pills.some((p) => p.id === 'standby')).toBe(false)
    // The leg's words replace the stored role and active words of the parameter line.
    expect(b.param).toBe('SRT')
  })

  it('the same-name case: only the letter and the two pills, no group box', () => {
    const g = flowOf(sameNameBackup())
    expect(lastHop(g).groups.filter((x) => x.boxed)).toEqual([])
    expect(nodeOf(g, 'in-m').pills.map((p) => p.text)).toEqual(['A', 'MAIN · ACTIVE'])
    expect(nodeOf(g, 'in-k').pills.map((p) => p.text)).toEqual(['B', 'BACKUP · STANDBY'])
  })

  it('an idle standby has the IDLE pill', () => {
    expect(nodeOf(flowOf(megGridcastIdle()), 'in-k').pills.map((p) => p.text)).toEqual(['B', 'BACKUP · STANDBY', 'IDLE'])
  })

  it('a splice is a pill and a sentence on the output, and changes no health', () => {
    const g = flowOf(splicing({ lastError: 3 }))
    const out = nodeOf(g, 'o-1')
    expect(out.pills.map((p) => p.text)).toEqual(expect.arrayContaining(['SPLICE: insertion', 'SPLICE ERROR 3']))
    expect(out.pills.find((p) => p.id.startsWith('splice:'))?.tone).toBe('info')
    expect(out.health).toBe('OK')
    expect(out.splice[0]).toContain('insertion active')
    expect(out.facts.some((f) => f.label === 'Splice')).toBe(true)
  })
})

describe('buildFlow of a path without groups', () => {
  it('is what it was: the stored role pill, the STANDBY pill, no group, no redundancy words', () => {
    const g = flowOf(mainBackupInput())
    const hop = lastHop(g)
    expect(hop.groups).toEqual([])
    expect(hop.nodes.find((n) => n.id === 'in-m')?.pills.map((p) => p.text)).toEqual(['A · MAIN'])
    expect(hop.nodes.find((n) => n.id === 'in-k')?.pills.map((p) => p.text)).toEqual(['B · BACKUP', 'STANDBY'])
    expect(hop.nodes.every((n) => n.redundancy.length === 0 && n.splice.length === 0)).toBe(true)
    expect(hop.nodes.find((n) => n.id === 'in-k')?.param).toBe('SRT · backup · standby')
  })
})

describe('buildFlow of an ABR2TS source with URLs', () => {
  it('gives the source one neutral pill and no group on the hop: nothing to draw as a selector', () => {
    const g = flowOf(inputUrl(4))
    expect(lastHop(g).groups).toEqual([])
    const n = nodeOf(g, 'in-abr')
    expect(n.pills.filter((p) => p.id.startsWith('urls:')).map((p) => [p.text, p.tone])).toEqual([['4 URLs', 'neutral']])
    expect(n.pills.some((p) => /ON AIR|STANDBY|ACTIVE|MAIN|BACKUP/.test(p.text))).toBe(false)
    expect(nodeOf(flowOf(inputUrl(2)), 'in-abr').pills.some((p) => p.text === 'URLs 2/4')).toBe(true)
  })

  it('has one row per URL in the details, labelled by role, valued by the masked URL, in mono, with no state words', () => {
    const n = nodeOf(flowOf(inputUrl(4)), 'in-abr')
    const rows = n.facts.filter((f) => f.label.endsWith('URL') || f.label.includes('URL ('))
    expect(rows.map((f) => f.label)).toEqual(['Main URL', 'Backup URL', 'Secondary main URL (backup CDN)', 'Secondary backup URL (backup CDN)'])
    expect(rows.map((f) => f.value)).toEqual([
      'https://cdn1.example.com/live/main/index.m3u8?token=***',
      'https://cdn2.example.com/live/backup/index.m3u8?token=***',
      'https://cdn3.example.com/live/secondary_main/index.m3u8?token=***',
      'https://cdn4.example.com/live/secondary_backup/index.m3u8?token=***',
    ])
    expect(rows.every((f) => f.mono === true)).toBe(true)
    expect(n.facts.some((f) => f.label === 'Redundancy')).toBe(false)
    const said = nodeSentence(lastHop(flowOf(inputUrl(4))), n)
    expect(said).toContain('Input URLs: 4 URLs')
    expect(said).not.toMatch(/leg of|carrying|on air|standby/i)
  })

  it('with a TS group too, only the TS group is on the hop and the source keeps both its pills', () => {
    const g = flowOf(inputUrlWithTs(4))
    expect(lastHop(g).groups.map((x) => x.level)).toEqual(['input_ts'])
    expect(nodeOf(g, 'in-abr').pills.map((p) => p.text)).toEqual(['A', 'MAIN · ACTIVE', '4 URLs', 'ABR2TS'])
    expect(nodeOf(g, 'in-abr').facts.filter((f) => f.label === 'Redundancy').map((f) => f.value)).toEqual(['main leg of the input ts backup group (Floating · Always, ok): carrying'])
  })
})
