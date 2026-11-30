import { validateReportsSearch } from './search'

describe('validateReportsSearch', () => {
  it('drops defaults and anything unknown', () => {
    expect(
      validateReportsSearch({
        report: 'availability',
        groupBy: 'service',
        junk: 1,
      }),
    ).toEqual({})
    expect(
      validateReportsSearch({
        report: 'nope',
        period: 'forever',
        groupBy: 'colour',
      }),
    ).toEqual({})
  })
  it('keeps what differs from the defaults', () => {
    expect(
      validateReportsSearch({
        report: 'failovers',
        groupBy: 'haGroup',
        tag: ' uk ',
        maint: 'on',
        unk: 'on',
      }),
    ).toEqual({
      report: 'failovers',
      groupBy: 'haGroup',
      tag: 'uk',
      maint: 'on',
      unk: 'on',
    })
  })
  it('keeps `period` only so that an old link can be rewritten, and leaves from and to to the shared window', () => {
    expect(validateReportsSearch({ period: '7d' })).toEqual({ period: '7d' })
    expect(validateReportsSearch({ period: 'custom', from: '2026-10-01', to: '2026-10-31' })).toEqual({ period: 'custom' })
    expect(validateReportsSearch({ from: 'now-7d' })).toEqual({})
  })
})
