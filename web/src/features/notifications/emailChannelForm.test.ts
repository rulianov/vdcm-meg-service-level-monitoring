import { channelFixture } from '@/test/fakeNotifyApi'
import { channelPayload, emptyChannelForm, formFromChannel, pemProblem, validateChannelForm, type ChannelForm } from './channelForm'
import { secretExpiry } from './secretExpiry'
import { failureHint, readDetail, reportText } from './testReport'

const GUID = '11111111-2222-3333-4444-555555555555'
const NOW = new Date('2026-11-18T10:00:00Z')

const smtp = (patch: Partial<ChannelForm> = {}): ChannelForm => ({
  ...emptyChannelForm('email'), name: 'M', host: 'smtp.example.com', from: 'Monitor <monitor@example.com>', to: ['noc@example.com'], ...patch,
})
const graph = (patch: Partial<ChannelForm> = {}): ChannelForm => ({
  ...emptyChannelForm('email'), name: 'G', transport: 'graph', tenantId: GUID, clientId: GUID, clientSecret: 'value', from: 'health@example.com', to: ['noc@example.com'], ...patch,
})
const errorsOf = (f: ChannelForm, existing?: Parameters<typeof validateChannelForm>[1]) => validateChannelForm(f, existing, NOW)

describe('email channel form: stored channels', () => {
  const stored = channelFixture({
    id: 'c', type: 'email', name: 'Old',
    config: { host: 'smtp.example.com', port: 587, security: 'starttls', username: 'monitor', from: 'm@example.com', to: ['n@example.com'], subjectPrefix: '[x]', tlsSkipVerify: false },
    secretsSet: { password: true },
  })

  it('opens as SMTP and Compact and saves exactly the body it always saved', () => {
    const f = formFromChannel(stored)
    expect(f.transport).toBe('smtp')
    expect(f.layout).toBe('')
    const body = channelPayload(f)
    expect(body.config).toEqual({ host: 'smtp.example.com', port: 587, security: 'starttls', username: 'monitor', from: 'm@example.com', to: ['n@example.com'], subjectPrefix: '[x]', tlsSkipVerify: false })
    expect(body.secrets).toEqual({})
    expect(errorsOf(f, stored)).toEqual({})
  })

  it('keeps every stored new key when the channel is saved again', () => {
    const rich = channelFixture({
      id: 'c', type: 'email',
      config: {
        host: 'h.example.com', port: 25, security: 'starttls', from: 'm@example.com', to: ['n@example.com'], authMechanism: 'auto', heloName: 'mon.example.com',
        tlsCaPem: '-----BEGIN CERTIFICATE-----\nAAA\n-----END CERTIFICATE-----\n', returnPath: 'bounce@example.com', cc: ['c@example.com'], bcc: ['b@example.com'],
        replyTo: 'r@example.com', layout: 'compact', subjectStyle: 'thread', importance: 'normal', timeZone: 'Europe/Berlin', secretExpiresAt: '2027-01-01',
      },
      secretsSet: { password: true },
    })
    const body = channelPayload(formFromChannel(rich))
    expect(body.config).toMatchObject({
      authMechanism: 'auto', heloName: 'mon.example.com', tlsCaPem: rich.config.tlsCaPem, returnPath: 'bounce@example.com', cc: ['c@example.com'], bcc: ['b@example.com'],
      replyTo: 'r@example.com', layout: 'compact', subjectStyle: 'thread', importance: 'normal', timeZone: 'Europe/Berlin', secretExpiresAt: '2027-01-01',
    })
  })

  it('opens a stored Graph channel as Graph, without any secret', () => {
    const g = channelFixture({ id: 'g', type: 'email', config: { transport: 'graph', tenantId: GUID, clientId: GUID, cloud: 'usgov', from: 'h@example.com', to: ['n@example.com'], layout: 'wide' }, secretsSet: { clientSecret: true } })
    const f = formFromChannel(g)
    expect(f.transport).toBe('graph')
    expect(f.cloud).toBe('usgov')
    expect(f.clientSecret).toBe('')
    expect(JSON.stringify(f)).not.toContain('"value"')
    expect(errorsOf(f, g)).toEqual({})
    const body = channelPayload(f)
    expect(body.secrets).toEqual({})
    expect(body.config).toEqual({ transport: 'graph', tenantId: GUID, clientId: GUID, cloud: 'usgov', from: 'h@example.com', to: ['n@example.com'], subjectPrefix: '', layout: 'wide' })
  })
})

describe('email channel form: payloads', () => {
  it('preselects Wide for a new channel and sends it', () => {
    expect(emptyChannelForm('email').layout).toBe('wide')
    expect(channelPayload(smtp()).config.layout).toBe('wide')
  })

  it('sends the SMTP fields that were filled in and a password only when typed', () => {
    const f = smtp({
      username: 'u', password: 'pw', authMechanism: 'login', heloName: ' mon.example.com ', cc: ['c@example.com'], bcc: ['b@example.com'], replyTo: 'r@example.com',
      subjectStyle: 'thread', importance: 'normal', timeZone: 'Europe/Berlin', expiresOn: '2027-06-01', layout: 'compact',
    })
    const body = channelPayload(f)
    expect(body.config).toEqual({
      host: 'smtp.example.com', port: 587, security: 'starttls', username: 'u', from: 'Monitor <monitor@example.com>', authMechanism: 'login', heloName: 'mon.example.com',
      to: ['noc@example.com'], cc: ['c@example.com'], bcc: ['b@example.com'], replyTo: 'r@example.com', subjectPrefix: '', tlsSkipVerify: false, layout: 'compact',
      subjectStyle: 'thread', importance: 'normal', timeZone: 'Europe/Berlin', secretExpiresAt: '2027-06-01',
    })
    expect(body.secrets).toEqual({ password: 'pw' })
    expect(channelPayload(smtp({ username: 'u' })).secrets).toEqual({})
    expect(body.config).not.toHaveProperty('transport')
  })

  it('sends only Graph fields for Graph, and the client secret only when typed', () => {
    const body = channelPayload(graph({ host: 'leftover.example.com', port: '25', username: 'u', password: 'pw', tlsSkipVerify: true, tlsCaPem: 'x', cc: ['c@example.com'], cloud: 'china', expiresOn: '2027-06-01', timeZone: 'UTC' }))
    expect(body.config).toEqual({
      transport: 'graph', tenantId: GUID, clientId: GUID, cloud: 'china', from: 'health@example.com', to: ['noc@example.com'], cc: ['c@example.com'], subjectPrefix: '',
      layout: 'wide', timeZone: 'UTC', secretExpiresAt: '2027-06-01',
    })
    expect(body.secrets).toEqual({ clientSecret: 'value' })
    expect(channelPayload(graph({ clientSecret: '' })).secrets).toEqual({})
    expect(channelPayload(smtp({ clientSecret: 'stale' })).secrets).toEqual({})
  })
})

describe('email channel form: validation', () => {
  it('accepts a complete SMTP form and a complete Graph form', () => {
    expect(errorsOf(smtp())).toEqual({})
    expect(errorsOf(graph())).toEqual({})
  })

  it('requires the Graph fields and checks their shape', () => {
    const e = errorsOf(graph({ tenantId: '', clientId: '', clientSecret: '', from: '' }))
    expect(e).toMatchObject({ tenantId: 'Required', clientId: 'Required', clientSecret: 'Required' })
    expect(e.from).toMatch(/Required/)
    expect(errorsOf(graph({ clientId: 'not-a-guid' })).clientId).toMatch(/GUID/)
    expect(errorsOf(graph({ tenantId: 'bad id!' })).tenantId).toMatch(/GUID/)
    expect(errorsOf(graph({ tenantId: 'contoso.onmicrosoft.com' })).tenantId).toBeUndefined()
    // A stored secret satisfies the requirement.
    const stored = channelFixture({ id: 'g', type: 'email', secretsSet: { clientSecret: true } })
    expect(errorsOf(graph({ clientSecret: '' }), stored).clientSecret).toBeUndefined()
  })

  it('refuses a sender mailbox that could change the request path', () => {
    for (const from of ['a/b@example.com', 'a%40b@example.com', 'a?x@example.com', 'a#b@example.com', 'a\\b@example.com']) {
      expect(errorsOf(graph({ from })).from, from).toMatch(/must not contain|e-mail address/)
    }
    expect(errorsOf(graph({ from: 'Health <health@example.com>' })).from).toBeUndefined()
  })

  it('does not ask for SMTP fields on Graph and not for Graph fields on SMTP', () => {
    expect(errorsOf(graph({ host: '', port: 'x' }))).toEqual({})
    expect(errorsOf(smtp({ tenantId: '', clientSecret: '' }))).toEqual({})
  })

  it('counts at most 50 distinct recipients over To, Cc and Bcc', () => {
    const many = (n: number, d = 'a.example.com') => Array.from({ length: n }, (_, i) => `u${i}@${d}`)
    expect(errorsOf(smtp({ to: many(30), cc: many(10, 'b.example.com'), bcc: many(10, 'c.example.com') })).to).toBeUndefined()
    expect(errorsOf(smtp({ to: many(30), cc: many(10, 'b.example.com'), bcc: many(11, 'c.example.com') })).to).toMatch(/At most 50/)
    // The same address twice counts once (case-insensitively).
    expect(errorsOf(smtp({ to: [...many(50), 'U0@A.example.com'] })).to).toBeUndefined()
  })

  it('checks every address field', () => {
    expect(errorsOf(smtp({ cc: ['nope'] })).cc).toMatch(/Cc/)
    expect(errorsOf(smtp({ bcc: ['a@b.c', 'nope'] })).bcc).toMatch(/Bcc/)
    expect(errorsOf(smtp({ replyTo: 'nope' })).replyTo).toBeDefined()
    expect(errorsOf(smtp({ replyTo: 'Duty <duty@example.com>' })).replyTo).toBeUndefined()
    expect(errorsOf(smtp({ returnPath: 'nope' })).returnPath).toBeDefined()
    expect(errorsOf(smtp({ subjectPrefix: 'x'.repeat(101) })).subjectPrefix).toBeDefined()
  })

  it('checks the HELO name, the time zone and the CA certificate', () => {
    expect(errorsOf(smtp({ heloName: 'bad name' })).heloName).toBeDefined()
    expect(errorsOf(smtp({ heloName: 'mon.example.com' })).heloName).toBeUndefined()
    expect(errorsOf(smtp({ timeZone: 'Europe/Berlin' })).timeZone).toBeUndefined()
    expect(errorsOf(smtp({ timeZone: 'UTC' })).timeZone).toBeUndefined()
    expect(errorsOf(smtp({ timeZone: 'Mars/Olympus' })).timeZone).toMatch(/Unknown time zone/)
    expect(errorsOf(smtp({ timeZone: 'local' })).timeZone).toMatch(/IANA/)
    expect(errorsOf(smtp({ timeZone: 'a b' })).timeZone).toMatch(/IANA/)
    expect(errorsOf(smtp({ tlsCaPem: 'hello' })).tlsCaPem).toMatch(/BEGIN CERTIFICATE/)
    expect(errorsOf(smtp({ tlsCaPem: '-----BEGIN CERTIFICATE-----\nAAA\n-----END CERTIFICATE-----' })).tlsCaPem).toBeUndefined()
    expect(errorsOf(smtp({ tlsCaPem: '-----BEGIN CERTIFICATE-----\nAAA' })).tlsCaPem).toMatch(/BEGIN CERTIFICATE/)
  })

  it('refuses a private key in the CA field and an oversized PEM', () => {
    expect(pemProblem('-----BEGIN RSA PRIVATE KEY-----\nAAA\n-----END RSA PRIVATE KEY-----')).toMatch(/private key/)
    expect(pemProblem('-----BEGIN PRIVATE KEY-----\nAAA\n-----END PRIVATE KEY-----')).toMatch(/private key/)
    const big = `-----BEGIN CERTIFICATE-----\n${'A'.repeat(33 * 1024)}\n-----END CERTIFICATE-----`
    expect(pemProblem(big)).toBe('At most 32 KB')
  })

  it('checks the expiry date format and range, and refuses it on SMTP without a password', () => {
    const withPassword = (date: string) => smtp({ username: 'u', password: 'p', expiresOn: date })
    expect(errorsOf(withPassword('2027-06-01')).secretExpiresAt).toBeUndefined()
    expect(errorsOf(withPassword('01/06/2027')).secretExpiresAt).toMatch(/YYYY-MM-DD/)
    expect(errorsOf(withPassword('2027-02-30')).secretExpiresAt).toMatch(/calendar/)
    expect(errorsOf(withPassword('2031-11-20')).secretExpiresAt).toMatch(/5 years/)
    expect(errorsOf(withPassword('2031-11-19')).secretExpiresAt).toBeUndefined()
    expect(errorsOf(smtp({ expiresOn: '2027-06-01' })).secretExpiresAt).toMatch(/password/)
    // A stored password counts.
    const stored = channelFixture({ id: 'c', type: 'email', secretsSet: { password: true } })
    expect(errorsOf(smtp({ username: 'u', expiresOn: '2027-06-01' }), stored).secretExpiresAt).toBeUndefined()
    // Graph needs no password, but the date is still checked.
    expect(errorsOf(graph({ expiresOn: '2027-06-01' })).secretExpiresAt).toBeUndefined()
    expect(errorsOf(graph({ expiresOn: 'soon' })).secretExpiresAt).toMatch(/YYYY-MM-DD/)
  })

  it('does not let a channel change transport while it holds a secret that the other transport refuses', () => {
    const withPassword = channelFixture({ id: 'c', type: 'email', secretsSet: { password: true } })
    expect(errorsOf(graph(), withPassword).transport).toMatch(/SMTP password/)
    const withClientSecret = channelFixture({ id: 'c', type: 'email', secretsSet: { clientSecret: true } })
    expect(errorsOf(smtp(), withClientSecret).transport).toMatch(/client secret/)
  })

  it('keeps the old SMTP rules', () => {
    expect(errorsOf(smtp({ host: '' })).host).toBe('Required')
    expect(errorsOf(smtp({ username: 'u' })).password).toBe('A user name needs a password')
    expect(errorsOf(smtp({ username: 'u', password: 'p', security: 'none' })).security).toMatch(/in clear/)
  })
})

describe('secret expiry warning', () => {
  const at = (date: string) => secretExpiry(date, NOW)
  it('stays silent beyond 30 days, warns at 30 and fewer, and reports a past date', () => {
    expect(at('2026-12-19')).toBeUndefined() // 31 days
    expect(at('2026-12-18')).toMatchObject({ days: 30, state: 'soon' })
    expect(at('2026-12-17')).toMatchObject({ days: 29, state: 'soon' })
    expect(at('2026-11-19')).toMatchObject({ days: 1, state: 'soon' })
    expect(at('2026-11-18')).toMatchObject({ days: 0, state: 'today' })
    expect(at('2026-11-17')).toMatchObject({ days: -1, state: 'expired' })
    expect(at('2025-01-01')?.state).toBe('expired')
  })
  it('does not depend on the time of day and ignores what is not a date', () => {
    expect(secretExpiry('2026-12-18', new Date('2026-11-18T23:59:59Z'))?.days).toBe(30)
    expect(secretExpiry('2026-12-19', new Date('2026-11-18T00:00:00Z'))).toBeUndefined()
    expect(secretExpiry(undefined, NOW)).toBeUndefined()
    expect(secretExpiry('', NOW)).toBeUndefined()
    expect(secretExpiry('soon', NOW)).toBeUndefined()
  })
  it('speaks plainly', () => {
    expect(at('2026-12-17')?.message).toMatch(/expires on 2026-12-17, in 29 days/)
    expect(at('2026-11-19')?.message).toMatch(/in 1 day\./)
    expect(at('2026-11-10')?.message).toMatch(/expired on 2026-11-10 \(8 days ago\)/)
  })
})

describe('test result reading', () => {
  it('maps the common failures to a cause and a fix', () => {
    const fail = (error: string, extra: object = {}) => failureHint({ ok: false, error, ...extra })
    expect(fail('token: AADSTS90002 tenant not found')).toMatch(/Directory \(tenant\) ID/)
    expect(fail('AADSTS700016: Application not found')).toMatch(/client ID/)
    expect(fail('AADSTS7000215: Invalid client secret')).toMatch(/Value \(not the Secret ID\)/)
    expect(fail('AADSTS7000222: expired')).toMatch(/expired/)
    expect(fail('graph: 403 Authorization_RequestDenied')).toMatch(/Grant admin consent/)
    expect(fail('graph: 403 ErrorAccessDenied')).toMatch(/access policy/)
    expect(fail('graph: 404 ErrorInvalidUser')).toMatch(/does not exist in Exchange Online/)
    expect(fail('graph: 404 MailboxNotEnabledForRESTAPI')).toMatch(/on-premises/)
    expect(fail('graph: 401 InvalidAuthenticationToken')).toMatch(/NTP/)
    expect(fail('graph: throttled', { httpStatus: 429 })).toMatch(/throttling/)
    expect(fail('535 5.7.3 Authentication unsuccessful')).toMatch(/user name or password/)
    expect(fail('535 5.7.139 Authentication unsuccessful, SmtpClientAuthentication is disabled')).toMatch(/Graph/)
    expect(fail('550 5.7.57 Client not authenticated')).toMatch(/Graph/)
    expect(fail('550 5.7.60 SMTP; Client does not have permissions to send as this sender')).toMatch(/send as/)
    expect(fail('550 5.7.1 Unable to relay')).toMatch(/relay/)
    expect(fail('550 5.7.133 RESOLVER.RST.SenderNotAuthenticatedForGroup')).toMatch(/authenticated senders/)
    expect(fail('550 5.1.10 RESOLVER.ADR.RecipientNotFound')).toMatch(/recipient/)
    expect(fail('x509: certificate signed by unknown authority')).toMatch(/Trusted CA certificate/)
    expect(fail('x509: certificate is valid for a.example.com, not b.example.com')).toMatch(/does not match/)
    expect(fail('host smtp.example.com is not in the allowed host list')).toMatch(/VDCM_MON_NOTIFY_ALLOW_HOSTS/)
  })

  it('also looks at the failed steps and the reply, and says nothing about an unknown failure or a success', () => {
    expect(failureHint({ ok: false, error: 'send failed', detail: { steps: [{ name: 'auth', ok: false, ms: 5, note: '535 5.7.8 bad credentials' }] } })).toMatch(/user name or password/)
    expect(failureHint({ ok: false, error: 'connection refused' })).toBeUndefined()
    expect(failureHint({ ok: true, error: '535 5.7.3' })).toBeUndefined()
  })

  it('reads an unexpected detail without failing', () => {
    expect(readDetail(undefined)).toEqual({ steps: [], warnings: [] })
    expect(readDetail('oops')).toEqual({ steps: [], warnings: [] })
    expect(readDetail(null)).toEqual({ steps: [], warnings: [] })
    expect(readDetail({ reply: 7, steps: 'x', warnings: { a: 1 } })).toEqual({ steps: [], warnings: [] })
    expect(readDetail({ reply: '250 ok', steps: [null, 3, { ok: true }, { name: 'connect', ok: true, ms: 'slow' }, { name: 'data', ok: false, ms: 4, note: 'refused' }], warnings: ['a', 5, ''] })).toEqual({
      reply: '250 ok',
      steps: [{ name: 'connect', ok: true, ms: 0 }, { name: 'data', ok: false, ms: 4, note: 'refused' }],
      warnings: ['a'],
    })
  })

  it('writes a plain-text report', () => {
    const text = reportText(
      { channelId: 'c', channelName: 'NOC', ok: false, error: '535 5.7.3 no', durationMs: 120, httpStatus: 0, deliveryId: 'd1', detail: { reply: '535 no', steps: [{ name: 'auth', ok: false, ms: 9 }], warnings: ['w'] } },
      'hint',
    )
    expect(text).toContain('Channel: NOC')
    expect(text).toContain('failed in 120 ms')
    expect(text).not.toContain('HTTP status')
    expect(text).toContain('Likely cause: hint')
    expect(text).toContain('FAILED auth (9 ms)')
    expect(text).toContain('Warning: w')
    expect(text).toContain('Delivery: d1')
  })
})
