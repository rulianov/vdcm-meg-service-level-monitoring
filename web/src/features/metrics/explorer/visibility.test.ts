import { relevanceCatalogue } from '@/test/relevanceFixtures'
import { buildServiceSections } from './model'
import {
  DEFAULT_PREFS,
  EMPTY_VISIBILITY,
  effectiveDisabled,
  hidePanel,
  hideSection,
  parsePrefs,
  parseVisibility,
  peekKey,
  prefsFor,
  prefsKey,
  resolveVisibility,
  unhide,
  unhideAll,
  visibilityKey,
  type StoredVisibility,
  type VisibilityInput,
} from './visibility'

const sections = buildServiceSections(relevanceCatalogue('abr'))
const base: VisibilityInput = { sections, stored: EMPTY_VISIBILITY, disabled: new Set(), showAll: false, peek: new Set() }
const resolve = (patch: Partial<VisibilityInput> = {}) => resolveVisibility({ ...base, ...patch })
const ids = (r: ReturnType<typeof resolve>) => r.visible.map((s) => s.id)
const stored = (patch: Partial<StoredVisibility>): StoredVisibility => ({ ...EMPTY_VISIBILITY, ...patch })

describe('stored visibility', () => {
  it('is kept per user and per service or vDCM, apart from the explorer\'s own key', () => {
    expect(visibilityKey('alice', 'service', 's1')).toBe('vdcm.metricsVisibility.v1.alice.service.s1')
    expect(visibilityKey('alice', 'service', 's1')).not.toBe(visibilityKey('alice', 'service', 's2'))
    expect(visibilityKey('alice', 'service', 's1')).not.toBe(visibilityKey('bob', 'service', 's1'))
    expect(visibilityKey('alice', 'service', 'x')).not.toBe(visibilityKey('alice', 'vdcm', 'x'))
    expect(prefsKey('alice')).toBe('vdcm.metrics.prefs.v1.alice')
  })

  it('reads what was written and trusts nothing else', () => {
    const v = { hiddenSections: ['fec'], hiddenPanels: ['a', 'a', 'b'], shownSections: [], shownPanels: ['c'] }
    expect(parseVisibility(v)).toEqual({ hiddenSections: ['fec'], hiddenPanels: ['a', 'b'], shownSections: [], shownPanels: ['c'] })
    expect(parseVisibility(null)).toBe(EMPTY_VISIBILITY)
    expect(parseVisibility('x')).toBe(EMPTY_VISIBILITY)
    expect(parseVisibility([1])).toBe(EMPTY_VISIBILITY)
    expect(parseVisibility({ hiddenPanels: [1, '', {}, 'ok'], junk: 1 })).toEqual({ hiddenSections: [], hiddenPanels: ['ok'], shownSections: [], shownPanels: [] })
    expect(parseVisibility({ hiddenPanels: 'ok' })).toBe(EMPTY_VISIBILITY)
    expect(parseVisibility({ hiddenPanels: Array.from({ length: 1000 }, (_, i) => `p${String(i)}`) }).hiddenPanels).toHaveLength(400)
  })

  it('reads the preferences the same way', () => {
    expect(parsePrefs({ disabled: ['a', 'a', 3, 'b'] })).toEqual({ disabled: ['a', 'b'] })
    expect(parsePrefs({ disabled: [] })).toBe(DEFAULT_PREFS)
    expect(parsePrefs(undefined)).toBe(DEFAULT_PREFS)
    expect(parsePrefs({ disabled: 'a' })).toBe(DEFAULT_PREFS)
  })
})

describe('what is on the page', () => {
  it('shows the sections that fit and lists the one that does not, as not relevant', () => {
    const r = resolve()
    expect(ids(r)).not.toContain('fec')
    expect(ids(r)).toContain('abr2ts-input')
    expect(r.hidden).toEqual([expect.objectContaining({ kind: 'section', id: 'fec', reason: 'irrelevant', pin: true })])
  })

  it('"Show all sections" brings the one that does not fit back, and lists nothing', () => {
    const r = resolve({ showAll: true })
    expect(ids(r)).toContain('fec')
    expect(r.hidden).toEqual([])
  })

  it('a section the reader hid is gone and listed; its charts are not asked for', () => {
    const r = resolve({ stored: hideSection(EMPTY_VISIBILITY, 'ts-cc') })
    expect(ids(r)).not.toContain('ts-cc')
    expect(r.hidden.find((e) => e.id === 'ts-cc')).toMatchObject({ reason: 'user', pin: false })
    expect(r.visible.flatMap((s) => s.keys)).not.toContain('input.cc_errors')
    // ... but search can still find its charts: they have a reason.
    expect(r.panelReasons.get('ts-cc|ts-cc-errors')).toBe('user')
  })

  it('a chart the reader hid is gone with the donuts that total it, and the keys of the section follow', () => {
    const before = resolve().visible.find((s) => s.id === 'ts-cc')
    expect(before?.panels.map((p) => p.id)).toContain('ts-cc-errors-pid')
    expect(before?.keys).toContain('input.cc_errors')
    const r = resolve({ stored: hidePanel(EMPTY_VISIBILITY, 'ts-cc-errors') })
    const ts = r.visible.find((s) => s.id === 'ts-cc')
    expect(ts?.panels.map((p) => p.id)).not.toContain('ts-cc-errors')
    expect(ts?.panels.map((p) => p.id)).not.toContain('ts-cc-errors-pid')
    expect(ts?.panels.map((p) => p.id)).not.toContain('ts-cc-errors-src')
    expect(ts?.keys).not.toContain('input.cc_errors') // not fetched
    expect(ts?.keys).toContain('input.ts_bitrate')
    // The list shows the chart once, not its donuts.
    expect(r.hidden.filter((e) => e.sectionId === 'ts-cc').map((e) => e.id)).toEqual(['ts-cc-errors'])
  })

  it('a donut can be hidden alone', () => {
    const r = resolve({ stored: hidePanel(EMPTY_VISIBILITY, 'ts-cc-errors-pid') })
    const ts = r.visible.find((s) => s.id === 'ts-cc')
    expect(ts?.panels.map((p) => p.id)).toContain('ts-cc-errors')
    expect(ts?.panels.map((p) => p.id)).not.toContain('ts-cc-errors-pid')
    expect(ts?.keys).toContain('input.cc_errors')
  })

  it('a chart switched off in the display preferences is gone and listed with that reason', () => {
    const r = resolve({ disabled: new Set(['abr2ts-rtt-avg']) })
    expect(r.hidden).toContainEqual(expect.objectContaining({ kind: 'panel', id: 'abr2ts-rtt-avg', reason: 'preference', pin: true }))
    // Its section had only that chart: nothing left, so the section is not drawn.
    expect(ids(r)).not.toContain('abr2ts-metrics')
    expect(r.visible.flatMap((s) => s.keys)).not.toContain('abr2ts.rtt_avg')
  })

  it('an explicit unhide beats the display preferences and the relevance rule', () => {
    const r = resolve({ disabled: new Set(['abr2ts-rtt-avg']), stored: stored({ shownPanels: ['abr2ts-rtt-avg'], shownSections: ['fec'] }) })
    expect(ids(r)).toContain('abr2ts-metrics')
    expect(ids(r)).toContain('fec')
    expect(r.hidden).toEqual([])
  })

  it('what the reader hid stays hidden even when the preferences allow it, and wins over an earlier unhide', () => {
    const v = hidePanel(stored({ shownPanels: ['ts-cc-errors'] }), 'ts-cc-errors')
    expect(v.shownPanels).toEqual([])
    expect(resolve({ stored: v }).hidden.map((e) => e.id)).toContain('ts-cc-errors')
  })

  it('a peek shows a hidden chart for now, without un-hiding it', () => {
    const v = hidePanel(hideSection(EMPTY_VISIBILITY, 'ts-cc'), 'ts-cc-errors')
    const r = resolve({ stored: v, peek: new Set([peekKey('section', 'ts-cc'), peekKey('panel', 'ts-cc-errors')]) })
    const ts = r.visible.find((s) => s.id === 'ts-cc')
    expect(ts?.panels.map((p) => p.id)).toContain('ts-cc-errors')
    expect(r.peeked.map((e) => e.id).sort()).toEqual(['ts-cc'])
    expect(r.hidden.map((e) => e.id)).toContain('ts-cc')
  })
})

describe('unhiding', () => {
  const entryOf = (r: ReturnType<typeof resolve>, id: string) => {
    const e = r.hidden.find((x) => x.id === id)
    if (!e) throw new Error(`${id} is not hidden`)
    return e
  }

  it('forgets a hide, and records an explicit "show" only where the preferences or the relevance rule would hide it again', () => {
    const hidden = hidePanel(EMPTY_VISIBILITY, 'ts-cc-errors')
    expect(unhide(hidden, entryOf(resolve({ stored: hidden }), 'ts-cc-errors'))).toEqual(EMPTY_VISIBILITY)
    expect(unhide(EMPTY_VISIBILITY, entryOf(resolve({ disabled: new Set(['ts-cc-errors']) }), 'ts-cc-errors')).shownPanels).toEqual(['ts-cc-errors'])
    expect(unhide(EMPTY_VISIBILITY, entryOf(resolve(), 'fec')).shownSections).toEqual(['fec'])
    // hidden by the reader and switched off: unhiding removes the hide and pins the show
    const both = unhide(hidden, entryOf(resolve({ stored: hidden, disabled: new Set(['ts-cc-errors']) }), 'ts-cc-errors'))
    expect(both).toEqual({ ...EMPTY_VISIBILITY, shownPanels: ['ts-cc-errors'] })
  })

  it('the unhidden chart is on the page again', () => {
    const hidden = hidePanel(EMPTY_VISIBILITY, 'ts-cc-errors')
    const back = unhide(hidden, entryOf(resolve({ stored: hidden }), 'ts-cc-errors'))
    expect(resolve({ stored: back }).visible.find((s) => s.id === 'ts-cc')?.keys).toContain('input.cc_errors')
  })

  it('"Unhide all" clears every hide and shows what the preferences or the relevance rule would still hide', () => {
    const v = hidePanel(hideSection(EMPTY_VISIBILITY, 'dejitter'), 'ts-cc-errors')
    const r = resolve({ stored: v, disabled: new Set(['abr2ts-rtt-avg']) })
    expect(r.hidden.map((e) => e.id).sort()).toEqual(['abr2ts-rtt-avg', 'dejitter', 'fec', 'ts-cc-errors'])
    const next = unhideAll(v, r.hidden)
    expect(next.hiddenPanels).toEqual([])
    expect(next.hiddenSections).toEqual([])
    expect(next.shownPanels).toEqual(['abr2ts-rtt-avg'])
    expect(next.shownSections).toEqual(['fec'])
    const after = resolve({ stored: next, disabled: new Set(['abr2ts-rtt-avg']) })
    expect(after.hidden).toEqual([])
    expect(ids(after)).toEqual(expect.arrayContaining(['dejitter', 'fec', 'abr2ts-metrics']))
  })

  it('unhiding everything that was only hidden by the reader leaves nothing stored', () => {
    const v = hidePanel(hideSection(EMPTY_VISIBILITY, 'dejitter'), 'ts-cc-errors')
    expect(unhideAll(v, resolve({ stored: v, showAll: true }).hidden)).toBe(EMPTY_VISIBILITY)
  })
})

describe('the organisation default for hidden charts', () => {
  it('hides what the administrator hides, for a reader who has chosen nothing', () => {
    expect(effectiveDisabled(DEFAULT_PREFS, ['a', 'overview:svc-bitrate'])).toEqual(['a', 'overview:svc-bitrate'])
    expect(effectiveDisabled(DEFAULT_PREFS, [])).toEqual([])
  })

  it('lets the reader own choice win: what he switched on stays on, what he switched off stays off', () => {
    const prefs = { disabled: ['mine'], enabled: ['a'] }
    expect(effectiveDisabled(prefs, ['a', 'b']).sort()).toEqual(['b', 'mine'])
    // His own switch-off holds although the default does not hide the chart, and when the default stops hiding it.
    expect(effectiveDisabled({ disabled: ['b'] }, []).sort()).toEqual(['b'])
    expect(effectiveDisabled({ disabled: ['b'] }, ['b']).sort()).toEqual(['b'])
  })

  it('ignores ids that match no chart: they only sit in the list', () => {
    const plain = resolve()
    const stale = resolve({ disabled: new Set(effectiveDisabled({ disabled: ['custom-gone'], enabled: ['custom-gone-too'] }, ['custom-removed'])) })
    expect(ids(stale)).toEqual(ids(plain))
    expect(stale.hidden).toEqual(plain.hidden)
  })

  it('stores only the differences from the default, so that a reset is the default itself', () => {
    expect(prefsFor(['a', 'b'], ['a', 'b'])).toBe(DEFAULT_PREFS)
    expect(prefsFor(['a', 'b', 'c'], ['a', 'b'])).toEqual({ disabled: ['c'] })
    expect(prefsFor(['b', 'c'], ['a', 'b'])).toEqual({ disabled: ['c'], enabled: ['a'] })
    expect(prefsFor([], ['a'])).toEqual({ disabled: [], enabled: ['a'] })
    // And back: what is stored gives the choice again on top of the same default.
    const stored = prefsFor(['b', 'c'], ['a', 'b'])
    expect(effectiveDisabled(stored, ['a', 'b']).sort()).toEqual(['b', 'c'])
    // A changed default moves the readers who did not choose, and only them.
    expect(effectiveDisabled(stored, ['a', 'b', 'z']).sort()).toEqual(['b', 'c', 'z'])
  })

  it('reads and writes the stored choices, with the old shape still valid', () => {
    expect(parsePrefs({ disabled: ['x'] })).toEqual({ disabled: ['x'] })
    expect(parsePrefs({ disabled: [], enabled: ['a', 'a', 3] })).toEqual({ disabled: [], enabled: ['a'] })
    expect(parsePrefs({ enabled: [] })).toBe(DEFAULT_PREFS)
  })
})
