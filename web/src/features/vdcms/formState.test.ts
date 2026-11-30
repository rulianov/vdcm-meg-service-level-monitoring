import { FP_A, vdcmFixture } from '@/test/fakeVdcmApi'
import {
  buildDefinition,
  buildPatch,
  connectionSignature,
  emptyValues,
  mapProblem,
  parseTags,
  retargetExplanation,
  retargetedFields,
  validate,
  valuesFromVdcm,
} from './formState'
import { validateDetailSearch, validateVdcmsSearch } from './search'

const stored = vdcmFixture({
  id: 'a',
  name: 'Alpha',
  credentials: { read: { username: 'guest', passwordSet: true }, privileged: { username: 'adm', passwordSet: true } },
  tags: ['x', 'y'],
})

describe('form values', () => {
  it('start with the registry defaults', () => {
    expect(emptyValues()).toMatchObject({ restPort: '8443', metricsServicePort: '9123', metricsHostPort: '9103', tlsMode: 'pinned', enabled: true })
  })

  it('come from the API without any password', () => {
    const v = valuesFromVdcm(stored)
    expect(v.readPassword).toBe('')
    expect(v.privPassword).toBe('')
    expect(v.readUsername).toBe('guest')
    expect(v.privUsername).toBe('adm')
    expect(v.tags).toBe('x, y')
  })

  it('parse tags: trimmed, no empties, no duplicates', () => {
    expect(parseTags(' a, b ,,a,c ')).toEqual(['a', 'b', 'c'])
  })
})

describe('validate', () => {
  const ok = { ...emptyValues(), mgmtHost: '10.0.0.1', readUsername: 'u', readPassword: 'p' }
  it('accepts a complete definition', () => {
    expect(validate(ok)).toEqual({})
  })
  it('flags missing host, bad ports and a malformed fingerprint', () => {
    const errors = validate({ ...ok, mgmtHost: ' ', restPort: '0', metricsHostPort: 'abc', fingerprint: 'zz' })
    expect(Object.keys(errors).sort()).toEqual(['fingerprint', 'metricsHostPort', 'mgmtHost', 'restPort'])
  })
  it('accepts a colon-separated upper-case fingerprint', () => {
    expect(validate({ ...ok, fingerprint: FP_A.match(/.{2}/g)?.join(':').toUpperCase() ?? '' })).toEqual({})
  })
  it('ignores the fingerprint outside pinned mode', () => {
    expect(validate({ ...ok, tlsMode: 'verify', fingerprint: 'nonsense' })).toEqual({})
  })
  it('needs both parts of a new privileged credential', () => {
    expect(validate({ ...ok, privUsername: 'adm' })).toEqual({ privPassword: 'Enter the password, or clear the user name.' })
    expect(validate({ ...ok, privPassword: 'x' })).toEqual({ privUsername: 'Enter the user name, or clear the password.' })
  })
  it('does not demand passwords when editing', () => {
    expect(validate(valuesFromVdcm(stored), { initial: stored })).toEqual({})
  })
})

describe('buildDefinition', () => {
  it('omits an empty name, pins the verified fingerprint, trims, and drops the fingerprint outside pinned mode', () => {
    const v = { ...emptyValues(), mgmtHost: ' 10.0.0.1 ', readUsername: ' u ', readPassword: 'p', tags: 'a, b' }
    expect(buildDefinition(v, FP_A)).toEqual({
      mgmtHost: '10.0.0.1',
      restPort: 8443,
      metricsServicePort: 9123,
      metricsHostPort: 9103,
      tls: { mode: 'pinned', fingerprint: FP_A },
      credentials: { read: { username: 'u', password: 'p' } },
      tags: ['a', 'b'],
      product: 'vdcm',
      enabled: true,
    })
    expect(buildDefinition({ ...v, tlsMode: 'verify', fingerprint: FP_A }).tls).toEqual({ mode: 'verify' })
  })
  it('sends the product, and tags trimmed and without repeats in any case', () => {
    const v = { ...emptyValues(), mgmtHost: 'h', readUsername: 'u', readPassword: 'p' }
    expect(buildDefinition(v)).toMatchObject({ product: 'vdcm', tags: [] })
    expect(buildDefinition(v)).not.toHaveProperty('location')
    expect(buildDefinition({ ...v, product: 'meg', tags: ' Lab, dallas ,LAB,, Dallas ' })).toMatchObject({ product: 'meg', tags: ['Lab', 'dallas'] })
  })
  it('prefers the typed fingerprint over a discovered one', () => {
    const v = { ...emptyValues(), mgmtHost: 'h', readUsername: 'u', readPassword: 'p', fingerprint: FP_A.toUpperCase() }
    expect(buildDefinition(v, 'f'.repeat(64)).tls.fingerprint).toBe(FP_A)
  })
})

describe('HA is not part of the device form', () => {
  it('has no HA value, and neither the create body nor the patch carries `ha`: the server keeps the stored membership', () => {
    expect(emptyValues()).not.toHaveProperty('haRole')
    expect(valuesFromVdcm(stored)).not.toHaveProperty('haRole')
    const v = { ...emptyValues(), mgmtHost: 'h', readUsername: 'u', readPassword: 'p' }
    expect(buildDefinition(v)).not.toHaveProperty('ha')
    expect(buildPatch(stored, { ...valuesFromVdcm(stored), name: 'x' }, { removePrivileged: false })).not.toHaveProperty('ha')
  })
})

describe('buildPatch', () => {
  const base = valuesFromVdcm(stored)
  const none = { removePrivileged: false }
  it('is empty when nothing changed', () => {
    expect(buildPatch(stored, base, none)).toEqual({})
  })
  it('contains only what changed', () => {
    expect(buildPatch(stored, { ...base, name: ' Beta ', enabled: false }, none)).toEqual({ name: 'Beta', enabled: false })
  })
  it('sends a username change without a password, and a password without a username', () => {
    expect(buildPatch(stored, { ...base, readUsername: 'other' }, none)).toEqual({ credentials: { read: { username: 'other' } } })
    expect(buildPatch(stored, { ...base, privPassword: 'n' }, none)).toEqual({ credentials: { privileged: { password: 'n' } } })
  })
  it('handles removal of the privileged credential and ignores its fields', () => {
    expect(buildPatch(stored, { ...base, privUsername: '', privPassword: 'zzz' }, { removePrivileged: true })).toEqual({ removePrivileged: true })
  })
  it('sets the TLS mode and fingerprint, each with the fresh credentials it needs', () => {
    const typed = { readPassword: 'rp', privPassword: 'pp' }
    const creds = { credentials: { read: { username: 'guest', password: 'rp' }, privileged: { username: 'adm', password: 'pp' } } }
    expect(buildPatch(stored, { ...base, ...typed, tlsMode: 'insecure' }, none)).toEqual({ tls: { mode: 'insecure' }, ...creds })
    expect(buildPatch(stored, { ...base, ...typed, fingerprint: 'f'.repeat(64) }, none)).toEqual({ tls: { fingerprint: 'f'.repeat(64) }, ...creds })
  })
  it('uses a verified fingerprint when the field is empty', () => {
    const noFp = vdcmFixture({ id: 'n', tls: { mode: 'verify' }, credentials: { read: { username: 'guest', passwordSet: true } } })
    expect(
      buildPatch(noFp, { ...valuesFromVdcm(noFp), tlsMode: 'pinned', readPassword: 'rp' }, { removePrivileged: false, pin: FP_A }),
    ).toEqual({
      tls: { mode: 'pinned', fingerprint: FP_A },
      credentials: { read: { username: 'guest', password: 'rp' } },
    })
  })
})

// S-1 (docs/AUDIT_2026-11-13.md): a change that points the stored credentials at another endpoint needs fresh ones.
describe('retargeting a device', () => {
  const base = valuesFromVdcm(stored)
  const none = { removePrivileged: false }
  const retargets: [string, Partial<typeof base>, string][] = [
    ['host', { mgmtHost: '10.9.9.9' }, 'address'],
    ['REST port', { restPort: '9000' }, 'REST port'],
    ['service metrics port', { metricsServicePort: '9999' }, 'service metrics port'],
    ['host metrics port', { metricsHostPort: '9998' }, 'host metrics port'],
    ['TLS mode', { tlsMode: 'verify' }, 'TLS mode'],
    ['fingerprint', { fingerprint: 'f'.repeat(64) }, 'certificate fingerprint'],
    ['cleared fingerprint (re-pin)', { fingerprint: '' }, 'certificate fingerprint'],
  ]

  it.each(retargets)('detects a change of the %s', (_name, change, label) => {
    expect(retargetedFields(stored, { ...base, ...change })).toEqual([label])
  })
  it('compares normalised values: the same host in another case, spaces, a final dot, or the same fingerprint written differently', () => {
    expect(retargetedFields(stored, base)).toEqual([])
    expect(retargetedFields(stored, { ...base, mgmtHost: ` ${stored.mgmtHost.toUpperCase()}. ` })).toEqual([])
    expect(retargetedFields(stored, { ...base, fingerprint: FP_A.match(/.{2}/g)?.join(':').toUpperCase() ?? '' })).toEqual([])
    expect(retargetedFields(stored, { ...base, name: 'x', tags: 'q', enabled: false, product: 'meg', readUsername: 'z' })).toEqual([])
  })
  it('ignores the fingerprint when the mode is not pinned', () => {
    const verify = vdcmFixture({ id: 'v', tls: { mode: 'verify' } })
    expect(retargetedFields(verify, { ...valuesFromVdcm(verify), fingerprint: 'f'.repeat(64) })).toEqual([])
  })

  it('requires the read password and the privileged password again, and never fills them', () => {
    for (const [, change] of retargets) {
      const errors = validate({ ...base, ...change }, { initial: stored })
      expect(errors.readPassword).toMatch(/Enter the password again/)
      expect(errors.privPassword).toMatch(/privileged password again/)
      expect(valuesFromVdcm(stored).readPassword).toBe('')
    }
    expect(validate({ ...base, mgmtHost: '10.9.9.9', readPassword: 'a', privPassword: 'b' }, { initial: stored })).toEqual({})
  })
  it('does not ask for a privileged password that is being removed, or that does not exist', () => {
    const moved = { ...base, mgmtHost: '10.9.9.9', readPassword: 'a', privUsername: '' }
    expect(validate(moved, { initial: stored, removePrivileged: true })).toEqual({})
    const plain = vdcmFixture({ id: 'p', credentials: { read: { username: 'guest', passwordSet: true } } })
    const errors = validate({ ...valuesFromVdcm(plain), mgmtHost: '10.9.9.9' }, { initial: plain })
    expect(Object.keys(errors)).toEqual(['readPassword'])
  })
  it('asks for nothing when only other fields changed', () => {
    expect(validate({ ...base, name: 'x', tags: 'a', enabled: false }, { initial: stored })).toEqual({})
  })
  it('sends user name and password together for every credential the device has', () => {
    expect(buildPatch(stored, { ...base, mgmtHost: '10.9.9.9', readPassword: 'rp', privPassword: 'pp' }, none)).toEqual({
      mgmtHost: '10.9.9.9',
      credentials: { read: { username: 'guest', password: 'rp' }, privileged: { username: 'adm', password: 'pp' } },
    })
  })
  it('with the privileged credential removed, sends the removal and no privileged secret', () => {
    expect(
      buildPatch(stored, { ...base, restPort: '9000', readPassword: 'rp', privUsername: '', privPassword: 'zzz' }, { removePrivileged: true }),
    ).toEqual({ restPort: 9000, credentials: { read: { username: 'guest', password: 'rp' } }, removePrivileged: true })
  })
  it('explains the reason in words', () => {
    expect(retargetExplanation(['address'], false)).toMatch(/You changed the address\. The stored password is never sent to a different endpoint/)
    expect(retargetExplanation(['address', 'REST port', 'TLS mode'], true)).toMatch(/address, REST port and TLS mode.*privileged credential/)
  })
})

describe('buildPatch: type and tags', () => {
  const tagged = vdcmFixture({ id: 'p', tags: ['Dallas', 'Lab'], product: 'meg' })
  const base = valuesFromVdcm(tagged)
  const none = { removePrivileged: false }
  it('reads the product and the tags from the device', () => {
    expect(base).toMatchObject({ product: 'meg', tags: 'Dallas, Lab' })
    expect(valuesFromVdcm(stored)).toMatchObject({ product: 'vdcm' })
    expect(buildPatch(tagged, base, none)).toEqual({})
  })
  it('sends the new product and the new tag list, an empty list to clear, and nothing when only the spacing changed', () => {
    expect(buildPatch(tagged, { ...base, product: 'vdcm', tags: 'Dallas, Lab, Austin' }, none)).toEqual({ product: 'vdcm', tags: ['Dallas', 'Lab', 'Austin'] })
    expect(buildPatch(tagged, { ...base, tags: '' }, none)).toEqual({ tags: [] })
    expect(buildPatch(tagged, { ...base, tags: ' Dallas ,Lab,, ' }, none)).toEqual({})
  })
})

describe('parseTags and the limits', () => {
  it('splits at commas, trims, and keeps the first spelling of a repeat in any case', () => {
    expect(parseTags(' Lab, dallas ,LAB,, Dallas ')).toEqual(['Lab', 'dallas'])
    expect(parseTags('')).toEqual([])
  })
  it('refuses more than 20 tags or a tag over 40 characters before the round trip', () => {
    const v = { ...emptyValues(), mgmtHost: 'h', readUsername: 'u', readPassword: 'p' }
    expect(validate({ ...v, tags: 'a, b' }).tags).toBeUndefined()
    expect(validate({ ...v, tags: Array.from({ length: 21 }, (_, i) => `t${i}`).join(',') }).tags).toMatch(/At most 20 tags/)
    expect(validate({ ...v, tags: Array.from({ length: 20 }, (_, i) => `t${i}`).join(',') }).tags).toBeUndefined()
    expect(validate({ ...v, tags: 'x'.repeat(41) }).tags).toMatch(/at most 40 characters/)
    expect(validate({ ...v, tags: 'x'.repeat(40) }).tags).toBeUndefined()
  })
})

describe('connectionSignature', () => {
  it('changes with anything a test depends on and not with the rest', () => {
    const base = valuesFromVdcm(stored)
    const sig = connectionSignature(base)
    expect(connectionSignature({ ...base, name: 'other', tags: 'q', enabled: false, product: 'meg' })).toBe(sig)
    for (const change of [{ mgmtHost: 'x' }, { restPort: '1' }, { tlsMode: 'verify' as const }, { readPassword: 'p' }, { readUsername: 'z' }]) {
      expect(connectionSignature({ ...base, ...change })).not.toBe(sig)
    }
  })
})

describe('mapProblem', () => {
  it('maps known fields, collects the others, and explains a 422', () => {
    const m = mapProblem(
      422,
      { errors: [{ field: 'tls.fingerprint', code: 'invalid', message: 'bad' }, { field: 'ha.groupId', code: 'unknown', message: 'no such HA group' }] },
      'x',
    )
    expect(m.fields).toEqual({ fingerprint: 'bad' })
    expect(m.general).toEqual(['ha.groupId: no such HA group'])
  })
  it('shows the credentials problem of a retargeting save at the read password', () => {
    const m = mapProblem(422, { errors: [{ field: 'credentials', code: 'credentials_required', message: 'enter them again' }] }, 'x')
    expect(m.fields).toEqual({ readPassword: 'enter them again' })
  })
  it('maps the tags and product problems of the server onto their fields', () => {
    const m = mapProblem(422, { errors: [{ field: 'tags', code: 'invalid', message: 'at most 20 tags per device' }, { field: 'product', code: 'invalid', message: 'must be vdcm or meg' }] }, 'x')
    expect(m.fields).toEqual({ tags: 'at most 20 tags per device', product: 'must be vdcm or meg' })
  })
  it('shows a 400 that has no field as the general message', () => {
    expect(mapProblem(400, { detail: 'at most 20 tags per device' }, 'x').general).toEqual(['at most 20 tags per device'])
  })
  it('puts a 409 on the address field', () => {
    expect(mapProblem(409, { detail: 'already registered' }, 'x')).toEqual({ fields: { mgmtHost: 'already registered' }, general: [] })
  })
  it('falls back to the problem text, then to a generic message', () => {
    expect(mapProblem(500, { detail: 'boom' }, 'Failed').general).toEqual(['boom'])
    expect(mapProblem(502, undefined, 'Failed').general).toEqual(['Failed (status 502).'])
  })
})

describe('search', () => {
  it('keeps valid list filters and drops the rest', () => {
    expect(validateVdcmsSearch({ q: ' abc ', health: ['ALARM', 'BOGUS'], tag: 'prod', other: 1 })).toEqual({ q: 'abc', health: ['ALARM'], tag: ['prod'] })
    expect(validateVdcmsSearch({ q: 123 })).toEqual({ q: '123' })
    expect(validateVdcmsSearch({})).toEqual({})
  })
  it('keeps this page\'s own type and tag filters (never the global tags)', () => {
    expect(validateVdcmsSearch({ product: ['meg', 'x'], tag: ['Dallas', 'Lab'], tags: 'Austin' })).toEqual({ product: ['meg'], tag: ['Dallas', 'Lab'] })
    expect(validateVdcmsSearch({ product: 'bogus', tag: '' })).toEqual({})
  })
  it('accepts only known tabs and treats overview as the default', () => {
    expect(validateDetailSearch({ tab: 'alarms' })).toEqual({ tab: 'alarms' })
    expect(validateDetailSearch({ tab: 'overview' })).toEqual({})
    expect(validateDetailSearch({ tab: 'nope' })).toEqual({})
  })
})
