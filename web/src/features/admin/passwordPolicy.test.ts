import type { PasswordPolicy } from '@/api/settings'
import { defaultPasswordPolicy, simplePasswordPolicy } from '@/test/fakeAdminApi'
import { checkPassword, describePolicy, weakPolicyReasons } from './passwordPolicy'

const DEFAULT = defaultPasswordPolicy()
const SIMPLE = simplePasswordPolicy()
const policy = (patch: Partial<PasswordPolicy>): PasswordPolicy => ({ ...SIMPLE, ...patch })
const ok = (password: string, p: PasswordPolicy, user = '') => checkPassword(password, user, p).problems.length === 0

describe('checkPassword with the default policy (mirror of internal/auth/policy.go)', () => {
  it.each([
    ['Tr0ub4dor&3x', true],
    ['correct horse battery', true], // a passphrase: length instead of classes
    ['short1A!', false],
    ['alllowercaseonly', false],
    ['lowerUPPERonly', false],
    ['aaaaaaaaaaaaaaaaaaaaaaaa', false],
    ['Password1234', false],
    ['пароль-Очень-Длинный-1', true], // letters beyond ASCII count as letters
  ])('%s -> acceptable: %s', (password, accepted) => {
    expect(ok(password, DEFAULT)).toBe(accepted)
  })

  it('refuses a password that contains the user name, but not a name shorter than three characters', () => {
    expect(checkPassword('xx-Alice-2026-yy', 'alice', DEFAULT).problems).toContain('Must not contain the user name')
    expect(checkPassword('xx-Alice-2026-yy', 'al', DEFAULT).problems).toEqual([])
  })

  it('says what is missing and never echoes the password', () => {
    const { problems } = checkPassword('hunter2hunt', 'bob', DEFAULT)
    expect(problems).toEqual(['At least 12 characters (11 so far)'])
    expect(JSON.stringify(problems)).not.toContain('hunter2')
  })

  it('scores from not acceptable to strong', () => {
    expect(checkPassword('', '', DEFAULT).score).toBe(0)
    expect(checkPassword('abc', '', DEFAULT).label).toBe('Not acceptable')
    expect(checkPassword('Abcdefghij12', '', DEFAULT).label).toBe('Acceptable')
    expect(checkPassword('correct horse battery', '', DEFAULT).label).toBe('Good')
    expect(checkPassword('correct horse battery staple', '', DEFAULT).label).toBe('Strong')
  })
})

describe('checkPassword follows the policy it is given', () => {
  it('takes one character under the simple preset, and still asks for something', () => {
    expect(ok('1', SIMPLE)).toBe(true)
    expect(ok('1234', SIMPLE)).toBe(true)
    expect(ok('password', SIMPLE)).toBe(true)
    expect(checkPassword('', '', SIMPLE).problems).toEqual(['At least 1 character'])
  })

  it('applies the minimum and maximum length', () => {
    expect(checkPassword('abc', '', policy({ minLength: 4 })).problems).toEqual(['At least 4 characters (3 so far)'])
    expect(ok('abcd', policy({ minLength: 4 }))).toBe(true)
    expect(ok('éééé', policy({ minLength: 4 }))).toBe(true) // characters, not bytes
    expect(checkPassword('abcdefghi', '', policy({ maxLength: 8 })).problems).toEqual(['At most 8 bytes'])
    expect(checkPassword('ééé', '', policy({ maxLength: 4 })).problems).toEqual(['At most 4 bytes'])
  })

  it.each([
    ['requireLowercase', 'ABC123', 'abC123', 'Must contain a lower case letter'],
    ['requireUppercase', 'abc123', 'abC123', 'Must contain an upper case letter'],
    ['requireDigit', 'abcDEF', 'abcDE7', 'Must contain a digit'],
    ['requireSymbol', 'abcDEF123', 'abc 123', 'Must contain a symbol or space'],
  ] as const)('%s', (field, bad, good, message) => {
    const p = policy({ [field]: true })
    expect(checkPassword(bad, '', p).problems).toEqual([message])
    expect(ok(good, p)).toBe(true)
  })

  it('applies the classes to mix, unless the password is long enough', () => {
    const p = policy({ minClasses: 3, skipClassesFrom: 10 })
    expect(checkPassword('abcdefghi', '', p).problems).toEqual(['Under 10 characters, mix at least 3 of: lower case, upper case, digits, symbols'])
    expect(ok('abcdefghij', p)).toBe(true)
    expect(checkPassword('aaaa', '', policy({ minClasses: 2 })).problems).toEqual(['Mix at least 2 of: lower case, upper case, digits, symbols'])
    expect(ok('aA', policy({ minClasses: 2 }))).toBe(true)
    expect(ok('aaaa', policy({ minClasses: 0 }))).toBe(true)
  })

  it('applies the common list only when it is on', () => {
    expect(checkPassword('Password', '', policy({ rejectCommon: true })).problems).toEqual(['Too common'])
    expect(checkPassword('123456', '', policy({ rejectCommon: true })).problems).toEqual(['Too common'])
    expect(ok('Password', policy({ rejectCommon: false }))).toBe(true)
  })

  it('applies the user name and repeated character checks only when they are on', () => {
    expect(ok('alice1', policy({ rejectUsernameInPassword: false }), 'alice')).toBe(true)
    expect(ok('alice1', policy({ rejectUsernameInPassword: true }), 'alice')).toBe(false)
    expect(ok('aaaa', policy({ rejectRepeatedChar: false }))).toBe(true)
    expect(checkPassword('aaaa', '', policy({ rejectRepeatedChar: true })).problems).toEqual(['Must not be one repeated character'])
    expect(ok('a', policy({ rejectRepeatedChar: true }))).toBe(false) // as the server does: a single character repeats
  })

  it('has no opinion about the rules when the policy is not known, so the server decides', () => {
    expect(checkPassword('1', '', undefined).problems).toEqual([])
    expect(checkPassword('', '', undefined).label).toBe('Empty')
  })

  it('still calls a short password weak, however permissive the policy is', () => {
    expect(checkPassword('1234', '', SIMPLE).label).toBe('Weak')
    expect(checkPassword('1234', '', SIMPLE).problems).toEqual([])
  })
})

describe('describePolicy and weakPolicyReasons', () => {
  it('lists the rules of the default policy', () => {
    expect(describePolicy(DEFAULT)).toEqual([
      'At least 12 characters',
      'mix at least 3 of lower case, upper case, digits, symbols (not needed from 20 characters)',
      'not a common password',
      'not containing the user name',
      'not one repeated character',
    ])
  })

  it('lists the simple preset and the required classes', () => {
    expect(describePolicy(SIMPLE)).toEqual(['At least 1 character', 'not containing the user name'])
    expect(describePolicy(policy({ maxLength: 20, requireDigit: true, requireSymbol: true }))).toEqual([
      'At least 1 character',
      'at most 20 bytes',
      'contain a digit, a symbol or space',
      'not containing the user name',
    ])
  })

  it('calls a policy weak below 8 characters or when common passwords are allowed', () => {
    expect(weakPolicyReasons(DEFAULT)).toEqual([])
    expect(weakPolicyReasons(policy({ minLength: 8, rejectCommon: true }))).toEqual([])
    expect(weakPolicyReasons(policy({ minLength: 7, rejectCommon: true }))).toEqual(['The minimum length is 7 characters, below 8.'])
    expect(weakPolicyReasons(policy({ minLength: 12, rejectCommon: false }))).toEqual(['Common passwords are allowed.'])
    expect(weakPolicyReasons(SIMPLE)).toHaveLength(2)
  })
})
