import type { SendStep, TestDetail, TestResult } from '@/api/notifications'

/** Common failures and what to do about them (design 8.4). The server's own text always stays visible below the hint. */
const HINTS: { match: RegExp; text: string }[] = [
  { match: /AADSTS90002/i, text: 'Microsoft does not know this tenant ID. Copy the Directory (tenant) ID from the app’s Overview page in the Entra admin center.' },
  { match: /AADSTS700016/i, text: 'No application with this client ID exists in this tenant. Copy the Application (client) ID from the app’s Overview page.' },
  { match: /AADSTS7000215|AADSTS7000222/i, text: 'The client secret is wrong or has expired. Create a new one and paste its Value (not the Secret ID).' },
  { match: /Authorization_RequestDenied/i, text: 'The app has no Mail.Send application permission with admin consent. A tenant administrator must press Grant admin consent.' },
  {
    match: /ErrorAccessDenied/i,
    text: 'Access was denied. Either the app has no Mail.Send application permission with admin consent (a tenant administrator must press Grant admin consent), or an Exchange access policy does not allow this app to send as this mailbox (check the policy; a change can take up to an hour).',
  },
  { match: /ErrorInvalidUser|MailboxNotEnabledForRESTAPI/i, text: 'This sender mailbox does not exist in Exchange Online, is not licensed, or lives on-premises.' },
  { match: /InvalidAuthenticationToken/i, text: 'Microsoft rejected the access token. The monitor’s clock may be wrong: check NTP.' },
  { match: /5\.7\.139|5\.7\.57\b/, text: 'SMTP sign-in with a password is switched off for this tenant or mailbox. Use the Microsoft 365 (Graph) transport.' },
  { match: /5\.7\.60\b/, text: 'The signed-in account may not send as this From address. Use that account’s own address, or grant it Send As.' },
  { match: /5\.7\.13[34]\b/, text: 'The recipient group accepts mail only from authenticated senders. Sign in with a user name and password, or use another recipient.' },
  { match: /5\.7\.1\b.*relay|unable to relay/i, text: 'The server does not relay for this sender. Use authentication, or add this host to a relay connector.' },
  { match: /\b535\b|5\.7\.3\b|5\.7\.8\b/, text: 'The server rejected the user name or password, or sign-in with a password is disabled for this account or tenant.' },
  { match: /x509: certificate is valid for/i, text: 'The certificate does not match the server name you entered. Use the name the certificate was issued for.' },
  { match: /x509: certificate signed by unknown authority|unknown authority/i, text: 'The server’s certificate is not trusted. Paste your CA certificate in Trusted CA certificate, or fix the server name.' },
  { match: /is not in the allowed host list/i, text: 'The monitor’s list of allowed hosts blocks this server. Add its host name to VDCM_MON_NOTIFY_ALLOW_HOSTS (for Microsoft 365: login.microsoftonline.com and graph.microsoft.com).' },
  { match: /\b429\b|throttl/i, text: 'Microsoft is throttling this mailbox. The monitor retries later by itself; nothing to change unless it keeps happening.' },
  { match: /\b5\.1\.(?:10|1)\b/, text: 'The server rejected a recipient. The others were delivered; remove or correct the address that was refused.' },
]

/** What a test result tells beyond `ok`, checked field by field because it comes from a server we do not control. */
export interface ReadableDetail {
  reply?: string
  steps: SendStep[]
  warnings: string[]
}

const isText = (v: unknown): v is string => typeof v === 'string' && v.trim() !== ''

/** Keeps the parts of `detail` that have the expected shape and ignores the rest, so an odd answer never breaks the panel. */
export function readDetail(detail: unknown): ReadableDetail {
  const out: ReadableDetail = { steps: [], warnings: [] }
  if (typeof detail !== 'object' || detail === null) return out
  const d = detail as Partial<Record<keyof TestDetail, unknown>>
  if (isText(d.reply)) out.reply = d.reply
  if (Array.isArray(d.steps)) {
    for (const raw of d.steps as unknown[]) {
      if (typeof raw !== 'object' || raw === null) continue
      const s = raw as Record<string, unknown>
      if (!isText(s.name)) continue
      out.steps.push({
        name: s.name,
        ok: s.ok === true,
        ms: typeof s.ms === 'number' && Number.isFinite(s.ms) ? s.ms : 0,
        ...(isText(s.note) && { note: s.note }),
      })
    }
  }
  if (Array.isArray(d.warnings)) out.warnings = (d.warnings as unknown[]).filter(isText)
  return out
}

/** The plain-language cause and fix for a failed test, or undefined when the failure is not one we know. */
export function failureHint(result: Pick<TestResult, 'ok' | 'error' | 'httpStatus' | 'detail'>): string | undefined {
  if (result.ok) return undefined
  const d = readDetail(result.detail)
  const failed = d.steps.filter((s) => !s.ok).map((s) => s.note ?? '')
  const haystack = [result.error ?? '', d.reply ?? '', ...failed, result.httpStatus === 429 ? '429' : ''].join('\n')
  return HINTS.find((h) => h.match.test(haystack))?.text
}

/** The whole result as plain text, for the copy button and for a message to an administrator. Never holds a secret: the server scrubs them. */
export function reportText(result: TestResult, hint?: string): string {
  const d = readDetail(result.detail)
  const lines = [`Channel: ${result.channelName}`, `Result: ${result.ok ? 'sent' : 'failed'} in ${result.durationMs} ms`]
  if (result.httpStatus !== undefined && result.httpStatus > 0) lines.push(`HTTP status: ${result.httpStatus}`)
  if (result.deliveryId !== undefined) lines.push(`Delivery: ${result.deliveryId}`)
  if (hint !== undefined) lines.push(`Likely cause: ${hint}`)
  if (result.error !== undefined && result.error !== '') lines.push(`Error: ${result.error}`)
  if (d.reply !== undefined) lines.push(`Server reply: ${d.reply}`)
  if (d.steps.length > 0) {
    lines.push('Steps:')
    for (const s of d.steps) lines.push(`  ${s.ok ? 'ok    ' : 'FAILED'} ${s.name} (${s.ms} ms)${s.note !== undefined ? `: ${s.note}` : ''}`)
  }
  for (const w of d.warnings) lines.push(`Warning: ${w}`)
  return lines.join('\n')
}
