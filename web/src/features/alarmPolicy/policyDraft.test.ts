import { policyEntryFixture, defaultValues, POLICY_BOUNDS } from '@/test/fakeAlarmPolicyApi'
import { bodyOf, diffRows, draftOf, isEmpty, sameDraft, validate, warnings } from './policyDraft'

const pts = policyEntryFixture({ name: 'PTS Error', typeId: 933 })
const tsLoss = policyEntryFixture({
  name: 'TS Loss',
  typeId: 55,
  default: defaultValues({ category: 'loss', severity: 'critical', raiseSoakS: 0, clearSoakS: 10 }),
})

describe('override draft', () => {
  it('starts empty for an alarm with no override and turns empty fields into nulls', () => {
    const d = draftOf(pts)
    expect(isEmpty(d)).toBe(true)
    expect(bodyOf(d)).toEqual({
      severity: null,
      category: null,
      raiseSoakS: null,
      clearSoakS: null,
      flapCount: null,
      flapWindowS: null,
      flapHoldS: null,
      enabled: true,
      note: '',
    })
    expect(bodyOf({ ...d, severity: 'major', raiseSoakS: ' 7 ', note: ' why ' })).toMatchObject({ severity: 'major', raiseSoakS: 7, note: 'why' })
  })

  it('compares drafts ignoring surrounding blanks', () => {
    const d = draftOf(pts)
    expect(sameDraft(d, { ...d, note: '  ' })).toBe(true)
    expect(sameDraft(d, { ...d, severity: 'major' })).toBe(false)
    expect(sameDraft(d, { ...d, enabled: false })).toBe(false)
  })

  it('validates numbers against the bounds the server sent', () => {
    const d = draftOf(pts)
    expect(validate(d, POLICY_BOUNDS)).toEqual({})
    const e = validate({ ...d, raiseSoakS: '601', clearSoakS: '-1', flapCount: '1', flapWindowS: '9', flapHoldS: 'x' }, POLICY_BOUNDS)
    expect(Object.keys(e).sort()).toEqual(['clearSoakS', 'flapCount', 'flapHoldS', 'flapWindowS', 'raiseSoakS'])
    expect(validate({ ...d, raiseSoakS: '600', flapCount: '100' }, POLICY_BOUNDS)).toEqual({})
    expect(validate({ ...d, raiseSoakS: '1.5' }, POLICY_BOUNDS).raiseSoakS).toMatch(/whole number/)
    expect(validate({ ...d, note: 'x'.repeat(501) }, POLICY_BOUNDS).note).toBeDefined()
  })

  it('shows the default beside what the override gives', () => {
    const rows = diffRows(pts, { ...draftOf(pts), severity: 'critical', category: 'loss', raiseSoakS: '0' })
    const by = Object.fromEntries(rows.map((r) => [r.field, r]))
    expect(by.severity).toMatchObject({ from: 'minor', to: 'critical', changed: true })
    expect(by.category).toMatchObject({ from: 'etr290 p2', to: 'loss', changed: true })
    expect(by.serviceAffecting).toMatchObject({ from: 'no', to: 'yes', changed: true })
    expect(by.raiseSoakS).toMatchObject({ from: '15 s', to: '0 s', changed: true })
    // Timing the draft leaves out follows the class policy of the new category, which the client cannot know.
    expect(by.clearSoakS).toMatchObject({ to: 'class policy of loss', changed: true })
    // With the category unchanged, an empty field is the default.
    const same = Object.fromEntries(diffRows(pts, { ...draftOf(pts), severity: 'major' }).map((r) => [r.field, r]))
    expect(same.clearSoakS).toMatchObject({ from: '15 s', to: '15 s', changed: false })
    expect(same.severity?.changed).toBe(true)
  })

  it('an override that is switched off changes nothing', () => {
    const rows = diffRows(pts, { ...draftOf(pts), severity: 'critical', enabled: false })
    expect(rows.every((r) => !r.changed)).toBe(true)
    expect(warnings(pts, { ...draftOf(pts), severity: 'critical', category: 'loss', enabled: false })).toEqual([])
  })

  it('warns about what saving would do to service health and timing', () => {
    const alarmed = warnings(pts, { ...draftOf(pts), severity: 'critical', category: 'loss' })
    expect(alarmed.join(' ')).toMatch(/go to ALARM/)
    expect(alarmed.join(' ')).toMatch(/ETR 290 groups/)

    const softened = warnings(tsLoss, { ...draftOf(tsLoss), severity: 'minor' })
    expect(softened.join(' ')).toMatch(/no longer put a service in ALARM.*still recorded/)

    expect(warnings(pts, { ...draftOf(pts), severity: 'info' }).join(' ')).toMatch(/recorded and listed, but count nowhere/)
    expect(warnings(pts, { ...draftOf(pts), raiseSoakS: '120' }).join(' ')).toMatch(/only 120 s after/)
    expect(warnings(pts, draftOf(pts))).toEqual([])
    // Raising the severity of something that already alarms is not news.
    expect(warnings(tsLoss, { ...draftOf(tsLoss), clearSoakS: '30' })).toEqual([])
  })
})
