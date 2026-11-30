import { legacyRangeRedirect, validateAlarmsSearch } from './search'

describe('validateAlarmsSearch', () => {
  it('keeps the text and the filters, and a service or vDCM to limit the list to', () => {
    expect(validateAlarmsSearch({ q: ' ap-bot ', serviceId: 's1', vdcmId: 'a' })).toEqual({ q: 'ap-bot', serviceId: 's1', vdcmId: 'a' })
  })

  it('leaves the time window to the router: from and to are not part of this page search', () => {
    expect(validateAlarmsSearch({ from: '2026-11-05T20:00:00Z', to: '2026-11-05T21:30:00Z', q: 'x' })).toEqual({ q: 'x' })
  })

  it('keeps an explicit open (it means something while a window is set) and any other state for the server to judge', () => {
    expect(validateAlarmsSearch({ state: 'open' })).toEqual({ state: 'open' })
    expect(validateAlarmsSearch({ state: 'bogus' })).toEqual({ state: 'bogus' })
  })

  it('reads a number in the URL as text: a PID is a search too', () => {
    expect(validateAlarmsSearch({ q: 481 })).toEqual({ q: '481' })
  })

  it('still reads the presets of earlier links, so that the route can rewrite them', () => {
    for (const range of ['15m', '1h', '6h', '24h', '7d', '30d']) expect(validateAlarmsSearch({ range })).toEqual({ range })
    expect(validateAlarmsSearch({ range: '2w' })).toEqual({})
    expect(validateAlarmsSearch({ range: 'toString' })).toEqual({})
  })

  it('drops what is blank', () => {
    expect(validateAlarmsSearch({ q: '   ', serviceId: '' })).toEqual({})
  })

  it('limits the text to what the server takes', () => {
    expect(validateAlarmsSearch({ q: 'x'.repeat(200) }).q).toHaveLength(120)
  })
})

describe('legacyRangeRedirect', () => {
  it('has nothing to do for a link without a range', () => {
    expect(legacyRangeRedirect({ state: 'all', from: 'now-6h' })).toBeUndefined()
  })

  it('turns range=24h into the shared window and drops the old key', () => {
    expect(legacyRangeRedirect({ range: '24h', state: 'all', q: 'pts' })).toEqual({ state: 'all', q: 'pts', from: 'now-24h' })
    expect(legacyRangeRedirect({ range: '30d' })).toEqual({ from: 'now-30d' })
  })

  it('lets a window the link carries win over the old range', () => {
    expect(legacyRangeRedirect({ range: '1h', from: '2026-11-05T19:05:00Z', to: '2026-11-05T19:30:00Z' })).toEqual({
      from: '2026-11-05T19:05:00Z',
      to: '2026-11-05T19:30:00Z',
    })
  })

  it('drops a range that is not one', () => {
    expect(legacyRangeRedirect({ range: 'soon', q: 'x' })).toEqual({ q: 'x' })
  })
})
