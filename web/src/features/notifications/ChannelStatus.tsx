import { AlertTriangle, CheckCircle2, Copy, X, XCircle } from 'lucide-react'
import { useState } from 'react'
import type { Channel, TestResult } from '@/api/notifications'
import { Button } from '@/components/ui/Button'
import { cn } from '@/lib/cn'
import { secretExpiry } from './secretExpiry'
import { failureHint, readDetail, reportText } from './testReport'

/** Warns about a channel whose secret expires within 30 days or has expired. Renders nothing otherwise. */
export function SecretExpiryBanner({ channel, now }: { channel: Channel; now: Date }) {
  const expiry = secretExpiry(channel.config.secretExpiresAt, now)
  if (expiry === undefined) return null
  const expired = expiry.state === 'expired'
  return (
    <p
      role={expired ? 'alert' : 'status'}
      data-testid={`secret-expiry-${channel.id}`}
      className={cn('flex items-start gap-2 rounded-chip border px-2 py-1.5', expired ? 'border-state-alarm' : 'border-state-warning')}
    >
      <AlertTriangle className={cn('mt-0.5 size-4 shrink-0', expired ? 'text-state-alarm' : 'text-state-warning')} aria-hidden="true" />
      <span className="min-w-0">{expiry.message}</span>
    </p>
  )
}

type CopyState = 'idle' | 'copied' | 'failed'

/** The outcome of a test send: ok or failed, the steps with their times, the server's own reply, warnings and a cause-and-fix line. */
export function TestResultPanel({ result, onDismiss }: { result: TestResult; onDismiss: () => void }) {
  const [copy, setCopy] = useState<CopyState>('idle')
  const detail = readDetail(result.detail)
  const hint = failureHint(result)
  const text = reportText(result, hint)
  const facts = [result.httpStatus !== undefined && result.httpStatus > 0 ? `HTTP ${result.httpStatus}` : undefined, `${result.durationMs} ms`].filter(Boolean).join(', ')
  const Icon = result.ok ? CheckCircle2 : XCircle

  async function copyText() {
    try {
      await navigator.clipboard.writeText(text)
      setCopy('copied')
    } catch {
      setCopy('failed')
    }
  }

  return (
    <section aria-label={`Test result for ${result.channelName}`} className={cn('flex min-w-0 flex-col gap-2 rounded-chip border px-3 py-2', result.ok ? 'border-state-ok' : 'border-state-alarm')}>
      <div className="flex flex-wrap items-start gap-2">
        <p role={result.ok ? 'status' : 'alert'} className="flex min-w-0 flex-1 items-start gap-2 font-medium">
          <Icon className={cn('mt-0.5 size-4 shrink-0', result.ok ? 'text-state-ok' : 'text-state-alarm')} aria-hidden="true" />
          <span className="min-w-0">
            {result.ok ? `Test message sent to “${result.channelName}”` : `Test message to “${result.channelName}” failed`} ({facts})
          </span>
        </p>
        <Button onClick={() => { void copyText() }} aria-label={`Copy the test result of ${result.channelName}`}>
          <Copy className="size-4" aria-hidden="true" />
          Copy details
        </Button>
        <Button variant="ghost" onClick={onDismiss} aria-label={`Dismiss the test result of ${result.channelName}`}>
          <X className="size-4" aria-hidden="true" />
          Dismiss
        </Button>
      </div>
      <p role="status" className="sr-only">{copy === 'copied' ? 'Copied to the clipboard.' : copy === 'failed' ? 'Could not copy. Select the text and copy it.' : ''}</p>
      {copy === 'copied' && <p className="text-data text-fg-2" aria-hidden="true">Copied.</p>}
      {copy === 'failed' && <p className="text-data text-state-warning" aria-hidden="true">Could not copy. Select the text below and copy it.</p>}

      {hint !== undefined && (
        <p className="rounded-chip bg-surface px-2 py-1.5" data-testid="test-hint">
          <span className="font-semibold">Likely cause and fix: </span>
          {hint}
        </p>
      )}
      {result.error !== undefined && result.error !== '' && (
        <div>
          <p className="text-data text-fg-2">The server said</p>
          <p className="num rounded-chip border border-line bg-canvas px-2 py-1 text-data [overflow-wrap:anywhere] whitespace-pre-wrap">{result.error}</p>
        </div>
      )}
      {detail.steps.length > 0 && (
        <div>
          <p className="text-data text-fg-2">Steps</p>
          <ol aria-label="Steps of the test" className="flex flex-col gap-0.5">
            {detail.steps.map((s, i) => (
              <li key={i} className="flex flex-wrap items-baseline gap-x-2">
                <span className={cn('font-medium', s.ok ? 'text-state-ok' : 'text-state-alarm')}>{s.ok ? 'OK' : 'Failed'}</span>
                <span>{s.name}</span>
                <span className="num text-data text-fg-2">{s.ms} ms</span>
                {s.note !== undefined && <span className="num min-w-0 text-data [overflow-wrap:anywhere] text-fg-2">{s.note}</span>}
              </li>
            ))}
          </ol>
        </div>
      )}
      {detail.reply !== undefined && (
        <div>
          <p className="text-data text-fg-2">Server reply</p>
          <p className="num rounded-chip border border-line bg-canvas px-2 py-1 text-data [overflow-wrap:anywhere] whitespace-pre-wrap">{detail.reply}</p>
        </div>
      )}
      {detail.warnings.length > 0 && (
        <ul aria-label="Warnings" className="flex flex-col gap-0.5">
          {detail.warnings.map((w, i) => (
            <li key={i} className="flex items-start gap-1.5 text-state-warning">
              <AlertTriangle className="mt-0.5 size-4 shrink-0" aria-hidden="true" />
              <span className="min-w-0 text-fg">{w}</span>
            </li>
          ))}
        </ul>
      )}
      {result.deliveryId !== undefined && <p className="num text-data text-fg-2">Delivery {result.deliveryId}</p>}
    </section>
  )
}
