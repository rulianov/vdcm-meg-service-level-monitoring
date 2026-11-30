import { useQuery } from '@tanstack/react-query'
import { passwordPolicyQuery, type PasswordPolicy } from '@/api/settings'

/*
 * The password policy as the server enforces it (internal/auth/policy.go PasswordPolicy.Validate). The policy is an
 * administrator setting read from the API (GET /settings/password-policy); nothing here is hard-coded except the
 * short list of common passwords, which the server applies only when `rejectCommon` is on. The server is
 * authoritative: this mirror only tells the person typing what is missing before they submit, and the forms never
 * block on a rule the server did not report.
 */

/** Mirror of commonPasswords in internal/auth/policy.go (lower case). */
const COMMON = new Set([
  'password1234', 'password12345', 'passw0rd1234', 'qwertyuiop12', '123456789012', '1234567890123',
  'administrator', 'welcome12345', 'changeme1234', 'letmein12345', 'iloveyou1234', 'abcdefghijkl',
  'password', 'password1', 'password123', 'passw0rd', 'p@ssw0rd',
  '123456', '1234567', '12345678', '123456789', '1234567890',
  'qwerty', 'qwerty123', 'qwertyuiop', 'abc123', '111111',
  'letmein', 'welcome', 'admin', 'admin123', 'changeme',
  'iloveyou', 'monkey', 'dragon', 'master', 'login',
])

export interface PasswordCheck {
  /** What is still wrong; empty when the server will accept the password (or the policy is not known). */
  problems: string[]
  /** 0 (empty) to 4 (strong), for the meter. */
  score: 0 | 1 | 2 | 3 | 4
  label: 'Empty' | 'Not acceptable' | 'Weak' | 'Acceptable' | 'Good' | 'Strong'
}

function classesOf(password: string): { lower: boolean; upper: boolean; digit: boolean; other: boolean; count: number } {
  const lower = /\p{Ll}/u.test(password)
  const upper = /\p{Lu}/u.test(password)
  const digit = /\p{Nd}/u.test(password)
  const other = /[^\p{L}\p{Nd}]/u.test(password)
  return { lower, upper, digit, other, count: [lower, upper, digit, other].filter(Boolean).length }
}

const plural = (n: number, one: string) => `${n} ${one}${n === 1 ? '' : 's'}`

/** The rules in force as short phrases, for the hint under a password field. */
export function describePolicy(policy: PasswordPolicy): string[] {
  const out = [`At least ${plural(policy.minLength, 'character')}`]
  if (policy.maxLength < 256) out.push(`at most ${plural(policy.maxLength, 'byte')}`)
  if (policy.minClasses > 0) {
    out.push(
      `mix at least ${policy.minClasses} of lower case, upper case, digits, symbols` +
        (policy.skipClassesFrom > 0 ? ` (not needed from ${plural(policy.skipClassesFrom, 'character')})` : ''),
    )
  }
  const must = [
    policy.requireLowercase && 'a lower case letter',
    policy.requireUppercase && 'an upper case letter',
    policy.requireDigit && 'a digit',
    policy.requireSymbol && 'a symbol or space',
  ].filter((x): x is string => x !== false)
  if (must.length > 0) out.push(`contain ${must.join(', ')}`)
  if (policy.rejectCommon) out.push('not a common password')
  if (policy.rejectUsernameInPassword) out.push('not containing the user name')
  if (policy.rejectRepeatedChar) out.push('not one repeated character')
  return out
}

/** The policy in force, read from the API; undefined while it loads or when it cannot be read. */
export function usePasswordPolicy(): PasswordPolicy | undefined {
  const query = useQuery(passwordPolicyQuery())
  return query.data
}

export function checkPassword(password: string, username = '', policy?: PasswordPolicy): PasswordCheck {
  if (password === '') {
    return { problems: policy ? [`At least ${plural(Math.max(policy.minLength, 1), 'character')}`] : [], score: 0, label: 'Empty' }
  }
  const chars = Array.from(password)
  const problems: string[] = []
  const classes = classesOf(password)
  if (policy) {
    const lower = password.toLowerCase()
    const user = username.trim().toLowerCase()
    if (chars.length < policy.minLength) {
      problems.push(`At least ${plural(policy.minLength, 'character')} (${chars.length} so far)`)
    }
    if (new TextEncoder().encode(password).length > policy.maxLength) problems.push(`At most ${plural(policy.maxLength, 'byte')}`)
    if (policy.rejectUsernameInPassword && user.length >= 3 && lower.includes(user)) problems.push('Must not contain the user name')
    if (policy.rejectCommon && COMMON.has(lower)) problems.push('Too common')
    if (policy.rejectRepeatedChar && chars.every((c) => c === chars[0])) problems.push('Must not be one repeated character')
    if (policy.requireLowercase && !classes.lower) problems.push('Must contain a lower case letter')
    if (policy.requireUppercase && !classes.upper) problems.push('Must contain an upper case letter')
    if (policy.requireDigit && !classes.digit) problems.push('Must contain a digit')
    if (policy.requireSymbol && !classes.other) problems.push('Must contain a symbol or space')
    const classesApply = policy.minClasses > 0 && (policy.skipClassesFrom === 0 || chars.length < policy.skipClassesFrom)
    // Reported once the length is met, so that a short password is not met with a list of everything missing.
    if (classesApply && chars.length >= policy.minLength && classes.count < policy.minClasses) {
      problems.push(
        policy.skipClassesFrom === 0
          ? `Mix at least ${policy.minClasses} of: lower case, upper case, digits, symbols`
          : `Under ${policy.skipClassesFrom} characters, mix at least ${policy.minClasses} of: lower case, upper case, digits, symbols`,
      )
    }
  }
  if (problems.length > 0) return { problems, score: 1, label: 'Not acceptable' }
  // How strong it is does not depend on the policy: a short password the policy allows is still weak.
  const n = chars.length
  if (n < 8) return { problems, score: 1, label: 'Weak' }
  if (n >= 24 || (n >= 16 && classes.count >= 3)) return { problems, score: 4, label: 'Strong' }
  if (n >= 20 || (n >= 10 && classes.count >= 4)) return { problems, score: 3, label: 'Good' }
  return { problems, score: 2, label: 'Acceptable' }
}

/** True when a policy is weak enough to warrant the warning: a minimum under 8 characters or common passwords allowed. */
export function weakPolicyReasons(policy: PasswordPolicy): string[] {
  const out: string[] = []
  if (policy.minLength < 8) out.push(`The minimum length is ${plural(policy.minLength, 'character')}, below 8.`)
  if (!policy.rejectCommon) out.push('Common passwords are allowed.')
  return out
}
