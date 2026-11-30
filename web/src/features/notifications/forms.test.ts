import type { Channel } from '@/api/notifications'
import { channelFixture, ruleFixture, windowFixture } from '@/test/fakeNotifyApi'
import { channelPayload, emptyChannelForm, formFromChannel, validateChannelForm, type ChannelForm } from './channelForm'
import { describeMatch, describeTiming, emptyRuleForm, formFromRule, rulePayload, validateRuleForm } from './ruleForm'
import { validateNotificationsSearch } from './search'
import { defaultWindowForm, formFromWindow, recurrenceText, validateWindowForm, windowPayload } from './windowForm'
import { instantToZoned, zonedToInstant } from './zoned'

const webhook = (patch: Partial<ChannelForm> = {}): ChannelForm => ({ ...emptyChannelForm('webhook'), name: 'Hook', url: 'https://hooks.example.com/x', ...patch })

describe('channel form', () => {
  it('requires the secret of a new channel but not of an existing one', () => {
    const fresh = { ...emptyChannelForm('slack'), name: 'NOC' }
    expect(validateChannelForm(fresh).webhookUrl).toBe('Required')
    const stored = channelFixture({ id: 'c1' })
    expect(validateChannelForm({ ...formFromChannel(stored) }, stored).webhookUrl).toBeUndefined()
  })

  it.each([
    ['not a url', 'Not a valid URL'],
    ['ftp://x.example/hook', 'Must start with http:// or https://'],
    ['https://user:pw@x.example/hook', 'Must not contain a user name or password'],
  ])('rejects the webhook URL %s', (url, message) => {
    expect(validateChannelForm(webhook({ url })).url).toBe(message)
  })

  it('checks the telegram token and chat', () => {
    const f = { ...emptyChannelForm('telegram'), name: 'T', botToken: 'abc', chatId: 'me' }
    const e = validateChannelForm(f)
    expect(e.botToken).toMatch(/bot token/)
    expect(e.chatId).toMatch(/chat ID/)
    expect(validateChannelForm({ ...f, botToken: '123456789:AAH-abcdefghijklmnopqrstuvwxyz0123', chatId: '-1001234567890' })).toEqual({})
    expect(validateChannelForm({ ...f, botToken: '123456789:AAH-abcdefghijklmnopqrstuvwxyz0123', chatId: '@noc_alerts' })).toEqual({})
  })

  it('checks email addresses, the port and the sign-in rules', () => {
    const base: ChannelForm = { ...emptyChannelForm('email'), name: 'M', host: 'smtp.example.com', from: 'Monitor <monitor@example.com>', to: ['noc@example.com'] }
    expect(validateChannelForm(base)).toEqual({})
    expect(validateChannelForm({ ...base, to: [] }).to).toBe('At least one recipient')
    expect(validateChannelForm({ ...base, to: ['noc@example.com', 'oops'] }).to).toMatch(/e-mail address/)
    expect(validateChannelForm({ ...base, from: 'nobody' }).from).toMatch(/e-mail address/)
    expect(validateChannelForm({ ...base, port: '70000' }).port).toMatch(/1 and 65535/)
    expect(validateChannelForm({ ...base, username: 'u' }).password).toBe('A user name needs a password')
    expect(validateChannelForm({ ...base, password: 'p' }).username).toBe('A password needs a user name')
    expect(validateChannelForm({ ...base, username: 'u', password: 'p', security: 'none' }).security).toMatch(/in clear/)
    // A stored password satisfies a user name.
    const stored: Channel = channelFixture({ id: 'c', type: 'email', secretsSet: { password: true } })
    expect(validateChannelForm({ ...base, username: 'u' }, stored).password).toBeUndefined()
  })

  it('rejects reserved and duplicate header names and multi-line values', () => {
    const headers = (list: [string, string][]) => webhook({ replaceHeaders: true, headers: list.map(([name, value]) => ({ name, value })) })
    expect(validateChannelForm(headers([['Host', 'x']])).headers).toMatch(/set by the monitor/)
    expect(validateChannelForm(headers([['X-Vdcm-Signature', 'x']])).headers).toMatch(/set by the monitor/)
    expect(validateChannelForm(headers([['A', '1'], ['a', '2']])).headers).toMatch(/twice/)
    expect(validateChannelForm(headers([['A B', '1']])).headers).toMatch(/not valid/)
    expect(validateChannelForm(headers([['A', 'x\ny']])).headers).toMatch(/one-line/)
    expect(validateChannelForm(headers([['Authorization', 'Bearer x']])).headers).toBeUndefined()
  })

  it('sends only the secrets that were typed', () => {
    expect(channelPayload({ ...emptyChannelForm('slack'), name: ' NOC ' }).secrets).toEqual({})
    expect(channelPayload({ ...emptyChannelForm('slack'), name: 'NOC', webhookUrl: ' https://x.example/h ' }).secrets).toEqual({ webhookUrl: 'https://x.example/h' })
    const p = channelPayload(webhook({ hmacSecret: 's3', rateLimit: '12' }))
    expect(p).toMatchObject({ name: 'Hook', type: 'webhook', config: { url: 'https://hooks.example.com/x', format: 'json', rateLimitPerMinute: 12 }, secrets: { hmacSecret: 's3' } })
    expect(p.secrets).not.toHaveProperty('headers') // not replaced: the stored ones stay
    expect(channelPayload(webhook({ replaceHeaders: true, headers: [] })).secrets).toEqual({ headers: {} })
  })

  it('never carries a stored secret into the editing form', () => {
    const stored = channelFixture({ id: 'c', type: 'email', config: { host: 'h', port: 25, security: 'none', from: 'a@b.c', to: ['d@e.f'] }, secretsSet: { password: true } })
    const f = formFromChannel(stored)
    expect(f.password).toBe('')
    expect(JSON.stringify(f)).not.toContain('secret')
  })
})

describe('rule form', () => {
  const channels = [channelFixture({ id: 'c1' })]
  const valid = () => ({ ...emptyRuleForm(), name: 'R', channelIds: ['c1'] })

  it('accepts the defaults once named and given a channel', () => {
    expect(validateRuleForm(valid(), channels)).toEqual({})
  })

  it('finds each mistake', () => {
    expect(validateRuleForm({ ...valid(), name: ' ' }, channels).name).toBeDefined()
    expect(validateRuleForm({ ...valid(), channelIds: [] }, channels).channelIds).toBe('Choose at least one channel')
    expect(validateRuleForm({ ...valid(), channelIds: ['gone'] }, channels).channelIds).toMatch(/no longer exists/)
    expect(validateRuleForm({ ...valid(), onOpen: false, onFlapping: false }, channels).events).toBeDefined()
    expect(validateRuleForm({ ...valid(), pattern: '([' }, channels).pattern).toMatch(/regular expression/)
    expect(validateRuleForm({ ...valid(), pattern: 'x'.repeat(201) }, channels).pattern).toBe('At most 200 characters')
    expect(validateRuleForm({ ...valid(), groupWait: '4000' }, channels).groupWait).toBeDefined()
    expect(validateRuleForm({ ...valid(), groupWait: '-1' }, channels).groupWait).toBeDefined()
    expect(validateRuleForm({ ...valid(), repeatMinutes: '10081' }, channels).repeatMinutes).toBeDefined()
    expect(validateRuleForm({ ...valid(), repeatMinutes: '0' }, channels).repeatMinutes).toBeUndefined()
    const sched = { ...valid(), scheduleOn: true }
    expect(validateRuleForm({ ...sched, from: '8:00' }, channels).from).toBeDefined()
    expect(validateRuleForm({ ...sched, from: '24:00' }, channels).from).toBeDefined()
    expect(validateRuleForm({ ...sched, to: '24:00' }, channels)).toEqual({})
    expect(validateRuleForm({ ...sched, to: '25:00' }, channels).to).toBeDefined()
  })

  it('round-trips a rule through the form', () => {
    const rule = ruleFixture({
      id: 'r', name: 'Night', channelIds: ['c1'], groupWaitSeconds: 0, repeatSeconds: 5400, stopOnMatch: true, notifyOnResolve: false,
      match: {
        minSeverity: 'minor', events: ['open', 'flapping'], categories: ['etr290_p2'], serviceTags: ['premium'], vdcmIds: ['v1'], haGroupIds: ['g1'],
        alarmNamePattern: '^SRT', schedule: { tz: 'Europe/Berlin', days: [6, 7], from: '22:00', to: '06:00' },
      },
    })
    const expected: Partial<typeof rule> = { ...rule }
    delete expected.id
    delete expected.position
    expect(rulePayload(formFromRule(rule))).toEqual(expected)
  })

  it('reads a rule with no events as notifying on open', () => {
    const f = formFromRule(ruleFixture({ id: 'r', match: {} }))
    expect(f.onOpen).toBe(true)
    expect(f.onFlapping).toBe(false)
  })

  it('describes a rule in words', () => {
    const rule = ruleFixture({ id: 'r', match: { minSeverity: 'major', categories: ['etr290_p1', 'etr290_p3'], vdcmIds: ['v1'], events: ['open', 'flapping'] }, notifyOnResolve: true })
    const names = { vdcm: () => 'vdcm-lab-1', haGroup: () => 'Pair A' }
    expect(describeMatch(rule, names)).toBe('When an alarm is opened, flapping, resolved · severity ≥ major · category P1 or P3 · device vdcm-lab-1')
    expect(describeTiming(rule)).toBe('Groups alarms for 30 s, reminds every 1 h while open')
    expect(describeTiming({ ...rule, groupWaitSeconds: 0, repeatSeconds: 900 })).toBe('Sends at once, reminds every 15 min while open')
    expect(describeTiming({ ...rule, repeatSeconds: 0 })).toBe('Groups alarms for 30 s, no reminders')
  })
})

describe('time zones', () => {
  it('reads a wall-clock time in a zone as an instant, also across a daylight-saving change', () => {
    expect(zonedToInstant('2026-11-10T22:00', 'Europe/Berlin')?.toISOString()).toBe('2026-11-10T21:00:00.000Z') // UTC+1
    expect(zonedToInstant('2026-07-10T22:00', 'Europe/Berlin')?.toISOString()).toBe('2026-07-10T20:00:00.000Z') // UTC+2
    expect(zonedToInstant('2026-10-25T01:30', 'Europe/Berlin')?.toISOString()).toBe('2026-10-24T23:30:00.000Z') // still summer time
    expect(zonedToInstant('2026-10-25T04:00', 'Europe/Berlin')?.toISOString()).toBe('2026-10-25T03:00:00.000Z') // after the change
    expect(zonedToInstant('2026-11-10T09:00', 'America/New_York')?.toISOString()).toBe('2026-11-10T14:00:00.000Z')
    expect(zonedToInstant('2026-11-10T09:00', 'UTC')?.toISOString()).toBe('2026-11-10T09:00:00.000Z')
    expect(zonedToInstant('garbage', 'UTC')).toBeNull()
  })

  it('shows an instant as the wall clock of a zone', () => {
    expect(instantToZoned('2026-11-10T21:00:00.000Z', 'Europe/Berlin')).toBe('2026-11-10T22:00')
    expect(instantToZoned('2026-07-10T20:00:00.000Z', 'Europe/Berlin')).toBe('2026-07-10T22:00')
    expect(instantToZoned('2026-11-10T00:00:00.000Z', 'Asia/Tokyo')).toBe('2026-11-10T09:00')
    expect(instantToZoned('nope', 'UTC')).toBe('')
  })

  it('round-trips', () => {
    for (const tz of ['UTC', 'Europe/Berlin', 'America/Los_Angeles', 'Asia/Kolkata', 'Australia/Lord_Howe']) {
      for (const naive of ['2026-01-15T03:45', '2026-07-15T23:59', '2026-11-06T00:00']) {
        const instant = zonedToInstant(naive, tz)
        expect(instant && instantToZoned(instant.toISOString(), tz)).toBe(naive)
      }
    }
  })
})

describe('window form', () => {
  const ok = () => ({ ...defaultWindowForm(new Date('2026-11-06T10:20:00Z'), 'UTC'), reason: 'Upgrade', tags: ['lab'] })

  it('starts at the next full hour and lasts two hours', () => {
    const f = defaultWindowForm(new Date('2026-11-06T10:20:00Z'), 'UTC')
    expect(f.from).toBe('2026-11-06T11:00')
    expect(f.to).toBe('2026-11-06T13:00')
  })

  it('finds each mistake', () => {
    expect(validateWindowForm(ok())).toEqual({})
    expect(validateWindowForm({ ...ok(), reason: ' ' }).reason).toBeDefined()
    expect(validateWindowForm({ ...ok(), tags: [] }).scope).toBeDefined()
    expect(validateWindowForm({ ...ok(), to: '2026-11-06T10:00' }).to).toBe('The end must be after the start')
    expect(validateWindowForm({ ...ok(), to: '2026-12-30T10:00' }).to).toBe('A window lasts at most 31 days')
    expect(validateWindowForm({ ...ok(), repeat: 'daily', to: '2026-11-07T12:00' }).to).toMatch(/daily window/)
    expect(validateWindowForm({ ...ok(), repeat: 'weekly', to: '2026-11-20T12:00' }).to).toMatch(/weekly window/)
    expect(validateWindowForm({ ...ok(), repeat: 'daily', until: '2026-11-01' }).until).toBeDefined()
    expect(validateWindowForm({ ...ok(), from: '' }).from).toBeDefined()
  })

  it('writes the times as instants in the chosen zone, with the recurrence', () => {
    const p = windowPayload({ ...ok(), tz: 'Europe/Berlin', from: '2026-11-10T02:00', to: '2026-11-10T04:00', repeat: 'weekly', days: [2, 4], until: '2026-12-31', serviceIds: ['s1'] })
    expect(p).toEqual({
      scope: { serviceIds: ['s1'], vdcmIds: [], haGroupIds: [], tags: ['lab'] },
      from: '2026-11-10T01:00:00.000Z', to: '2026-11-10T03:00:00.000Z', tz: 'Europe/Berlin',
      recurrence: { freq: 'weekly', days: [2, 4], until: '2026-12-31T22:59:00.000Z' }, reason: 'Upgrade',
    })
    expect(windowPayload(ok()).recurrence).toBeNull()
  })

  it('loads a stored window back into the form in its own zone', () => {
    const w = windowFixture({ id: 'w', tz: 'Europe/Berlin', from: '2026-11-10T21:00:00.000Z', to: '2026-11-11T01:00:00.000Z', recurrence: { freq: 'daily', until: '2026-12-31T22:59:00.000Z' } })
    const f = formFromWindow(w)
    expect([f.from, f.to, f.repeat, f.until]).toEqual(['2026-11-10T22:00', '2026-11-11T02:00', 'daily', '2026-12-31'])
  })

  it('describes recurrences', () => {
    expect(recurrenceText(undefined)).toBe('Once')
    expect(recurrenceText({ freq: 'daily' })).toBe('Every day')
    expect(recurrenceText({ freq: 'weekly', days: [1, 3], until: '2026-12-31T00:00:00Z' })).toBe('Every week on Mon, Wed, until 2026-12-31')
    expect(recurrenceText({ freq: 'weekly' })).toBe('Every week on the start day')
  })
})

describe('notifications search', () => {
  it('keeps the known values and drops the rest (explicitly, so the router overwrites them)', () => {
    expect(validateNotificationsSearch({ tab: 'deliveries', status: 'dead', channel: ' c1 ', q: 'srt', range: '24h' })).toEqual({
      tab: 'deliveries', status: 'dead', channel: 'c1', q: 'srt', range: '24h',
    })
    expect(validateNotificationsSearch({ tab: 'nope', status: 'weird', range: 'forever', q: '  ' })).toEqual({
      tab: undefined, status: undefined, channel: undefined, q: undefined, range: undefined,
    })
  })

  it('keeps range only as a legacy value to be rewritten to the shared window', () => {
    for (const range of ['24h', '7d', '30d'] as const) expect(validateNotificationsSearch({ range }).range).toBe(range)
    expect(validateNotificationsSearch({ range: '1y' }).range).toBeUndefined()
  })
})
