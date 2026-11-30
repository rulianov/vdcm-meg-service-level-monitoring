import { describe, expect, it } from 'vitest'
import { EP } from '@/test/endpointFixtures'
import { compactNet, middleEllipsis, netJoined, netRowText, netText, netTitle, normaliseNetEndpoint, normaliseRef, withNet } from './netEndpoint'

describe('normaliseNetEndpoint', () => {
  it('reads what the server sends, backup leg and profile included', () => {
    expect(normaliseNetEndpoint(EP.ristListenerBound)).toEqual(EP.ristListenerBound)
    expect(normaliseNetEndpoint(EP.srtTwoLegs)).toEqual(EP.srtTwoLegs)
  })

  it('drops what it does not understand: absent, null, no text, an unknown mode, no port, a string', () => {
    expect(normaliseNetEndpoint(undefined)).toBeUndefined()
    expect(normaliseNetEndpoint(null)).toBeUndefined()
    expect(normaliseNetEndpoint('net :34004')).toBeUndefined()
    expect(normaliseNetEndpoint({ mode: 'listener', port: 34004 })).toBeUndefined()
    expect(normaliseNetEndpoint({ mode: 'multicast', port: 1, text: ':1', detail: 'x' })).toBeUndefined()
    expect(normaliseNetEndpoint({ mode: 'listener', text: ':1', detail: 'x' })).toBeUndefined()
  })

  it('falls back to the text when the sentence is missing, and ignores an unreadable backup leg', () => {
    expect(normaliseNetEndpoint({ mode: 'listener', port: 34004, text: ':34004', backup: { mode: 'caller' } })).toEqual({ mode: 'listener', port: 34004, text: ':34004', detail: ':34004' })
  })

  it('reads no stream ID: a field it does not know is not carried', () => {
    const ep = normaliseNetEndpoint({ ...EP.srtCallerIn, streamId: 'SENTINEL', passphrase: 'SENTINEL' })
    expect(JSON.stringify(ep)).not.toContain('SENTINEL')
  })
})

describe('normaliseRef', () => {
  it('is the same object when there is no endpoint', () => {
    const ref: { label: string; endpoint?: unknown } = { label: 'OUT UDP 233.1.1.1:5000' }
    expect(normaliseRef(ref)).toBe(ref)
  })

  it('keeps a readable endpoint and removes an unreadable one', () => {
    const ref: { label: string; endpoint?: unknown } = { label: 'OUT RIST listener :26000' }
    expect(normaliseRef({ ...ref, endpoint: EP.ristListenerOut }).endpoint).toEqual(EP.ristListenerOut)
    const bad = normaliseRef({ ...ref, endpoint: { mode: 'x' } })
    expect('endpoint' in bad).toBe(false)
    expect(bad.label).toBe(ref.label)
  })
})

describe('the text forms', () => {
  it('puts the word net before the server text; no word for a column that is already named for it', () => {
    expect(netText(EP.ristListenerOut)).toBe('net :34004')
    expect(netText(EP.srtCallerOut)).toBe('net → 203.0.113.12:5000')
    expect(netText(EP.srtCallerIn)).toBe('net ← 192.0.2.16:34001')
    expect(netText(EP.srtRendezvous)).toBe('net ↔ studio-b.example.net:34010')
    expect(netText(EP.ristListenerBound)).toBe('net 192.0.2.101:34004')
    expect(netText(EP.srtCallerOut, { prefix: false })).toBe('→ 203.0.113.12:5000')
  })

  it('shows both legs of dual streaming, and joins them itself when the server sent only the main text', () => {
    expect(netText(EP.srtTwoLegs)).toBe('net → 203.0.113.12:5000 + → 203.0.113.13:5000')
    const mainOnly = { ...EP.srtTwoLegs, text: '→ 203.0.113.12:5000', detail: 'SRT caller: sends to 203.0.113.12, UDP port 5000. The device chooses its own local port.' }
    expect(netJoined(mainOnly)).toBe('→ 203.0.113.12:5000 + → 203.0.113.13:5000')
    expect(netTitle(mainOnly)).toBe(EP.srtTwoLegs.detail)
    expect(netTitle(EP.srtTwoLegs)).toBe(EP.srtTwoLegs.detail)
  })

  it('names the mode and the address for the Selected panel', () => {
    expect(netRowText(EP.ristListenerOut)).toBe('listener :34004')
    expect(netRowText(EP.srtCallerOut)).toBe('caller → 203.0.113.12:5000')
    expect(netRowText(EP.srtTwoLegs)).toBe('caller → 203.0.113.12:5000 + caller → 203.0.113.13:5000')
  })

  it('adds the endpoint after a label without changing the label', () => {
    expect(withNet('OUT RIST listener :26000', EP.ristListenerOut)).toBe('OUT RIST listener :26000 (net :34004)')
    expect(withNet('OUT UDP 233.1.1.1:5000', undefined)).toBe('OUT UDP 233.1.1.1:5000')
  })
})

describe('middleEllipsis', () => {
  it('keeps the port and the two characters before it', () => {
    expect(middleEllipsis('203.0.113.12:5000', 12)).toBe('203.…12:5000')
    expect(middleEllipsis('192.0.2.16:34001', 12)).toBe('192…16:34001')
  })

  it('leaves a text that fits, and never grows', () => {
    expect(middleEllipsis(':34004', 12)).toBe(':34004')
    for (const max of [3, 5, 8, 12, 15, 19]) expect(middleEllipsis('[2001:db8:85a3::8a2e:370:7334]:5000', max).length).toBeLessThanOrEqual(max)
  })

  it('has a host without a port cut from the middle too', () => {
    expect(middleEllipsis('studio-b.example.net', 10)).toBe('studio…net')
  })
})

describe('compactNet', () => {
  it('is net and the text when that fits', () => {
    expect(compactNet(EP.ristListenerOut, 12)).toBe('net :34004')
    expect(compactNet(EP.srtCallerOut, 24)).toBe('net → 203.0.113.12:5000')
  })

  it('drops the word of an arrow form that does not fit, and cuts the middle of the address keeping the port (12, 15 and 19 characters)', () => {
    expect(compactNet(EP.srtCallerOut, 19)).toBe('→ 203.0.113.12:5000')
    expect(compactNet(EP.srtCallerOut, 15)).toBe('→ 203.0…12:5000')
    expect(compactNet(EP.srtCallerOut, 12)).toBe('→ 20…12:5000')
    for (const max of [12, 15, 19]) {
      const t = compactNet(EP.srtCallerOut, max)
      expect(t.length).toBeLessThanOrEqual(max)
      expect(t.startsWith('→ ')).toBe(true)
      expect(t.endsWith(':5000')).toBe(true)
    }
    for (const max of [12, 15, 19]) {
      const t = compactNet(EP.srtCallerIn, max)
      expect(t.length).toBeLessThanOrEqual(max)
      expect(t.startsWith('← ')).toBe(true)
      expect(t.endsWith(':34001')).toBe(true)
    }
  })

  it('keeps the word for a listener on an address and cuts the address', () => {
    const t = compactNet(EP.ristListenerBound, 15)
    expect(t.length).toBeLessThanOrEqual(15)
    expect(t.startsWith('net ')).toBe(true)
    expect(t.endsWith(':34004')).toBe(true)
  })

  it('draws the main leg only', () => {
    expect(compactNet(EP.srtTwoLegs, 40)).toBe('net → 203.0.113.12:5000')
    expect(compactNet(EP.srtTwoLegs, 14)).toMatch(/^→ .*:5000$/)
  })
})
