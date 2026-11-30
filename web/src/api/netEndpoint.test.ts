import { normaliseAlarm } from '@/api/alarms'
import { normaliseIncident } from '@/api/incidents'
import { normalisePath } from '@/api/path'
import { normalizeService } from '@/api/services'
import { EP } from '@/test/endpointFixtures'
import { singleHop } from '@/test/flowFixtures'
import { alarmFixture, serviceFixture } from '@/test/fakeVdcmApi'

/* What the read API makes of `endpoint` on the entity refs it hands the page: a readable one stays, a broken one goes, nothing else changes. */

const broken = { mode: 'listener' } as unknown as typeof EP.ristListenerOut

describe('the endpoint of an alarm subject', () => {
  it('stays when it is readable and is the same alarm object when there is none', () => {
    const plain = alarmFixture({ id: 'a1' })
    expect(normaliseAlarm(plain)).toBe(plain)
    const withNet = alarmFixture({ id: 'a2', subject: { ...plain.subject, endpoint: EP.ristListenerOut } })
    expect(normaliseAlarm(withNet).subject.endpoint).toEqual(EP.ristListenerOut)
  })

  it('goes when it cannot be read, the rest of the subject stays', () => {
    const a = alarmFixture({ id: 'a3' })
    const got = normaliseAlarm({ ...a, subject: { ...a.subject, endpoint: broken } })
    expect('endpoint' in got.subject).toBe(false)
    expect(got.subject.label).toBe('Source 1')
  })
})

describe('the endpoint of an incident root, a service issue and a path node', () => {
  it('is read on the root subject of an incident', () => {
    const a = alarmFixture({ id: 'a1' })
    const incident = { id: 'i1', root: { alarmId: 'a1', name: 'x', subject: { ...a.subject, endpoint: broken } } } as unknown as Parameters<typeof normaliseIncident>[0]
    expect('endpoint' in normaliseIncident(incident).root.subject).toBe(false)
  })

  it('is read on the worst issue of a service', () => {
    const a = alarmFixture({ id: 'a1' })
    const s = serviceFixture({ id: 's1', worstIssue: { alarmId: 'a1', title: 't', severity: 'major', since: '2026-11-05T20:00:00.000Z', where: { ...a.subject, endpoint: EP.srtCallerIn } } })
    expect(normalizeService(s).worstIssue?.where.endpoint).toEqual(EP.srtCallerIn)
    expect(normalizeService(serviceFixture({ id: 's2' })).worstIssue).toBeUndefined()
  })

  it('is read on the inputs and outputs of a path, and a path without any is returned as it is', () => {
    const plain = singleHop({ inputs: [{ id: 'i', label: 'IN UDP 233.1.1.1:5000', protocol: 'UDP' }], outputs: [{ id: 'o', label: 'OUT RIST listener :26000', protocol: 'RIST' }], edges: [['i', 'o']] })
    expect(normalisePath(plain)).toBe(plain)
    const withNet = singleHop({
      inputs: [{ id: 'i', label: 'IN SRT caller :25005', protocol: 'SRT', endpoint: EP.srtCallerIn }],
      outputs: [{ id: 'o', label: 'OUT RIST listener :26000', protocol: 'RIST', endpoint: broken }],
      edges: [['i', 'o']],
    })
    const got = normalisePath(withNet)
    expect(got.stages[0]?.hops[0]?.inputs[0]?.entity.endpoint).toEqual(EP.srtCallerIn)
    expect(got.stages[0]?.hops[0]?.outputs[0]?.entity).not.toHaveProperty('endpoint')
  })
})
