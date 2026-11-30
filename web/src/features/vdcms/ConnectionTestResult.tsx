import { Check, X } from 'lucide-react'
import type { TestResult } from '@/api/vdcms'
import { HA_ROLE_LABEL, TEST_STEP_LABEL, formatFingerprint, normalizeFingerprint, isHaRole } from '@/domain/vdcm'
import { CheckboxField } from './fields'

/** Steps of a connection test: ✓ or ✕, what was checked, the detail and how long it took. */
export function TestSteps({ result }: { result: TestResult }) {
  const facts = [
    result.deviceName && `Device ${result.deviceName}`,
    result.version && `version ${result.version}`,
    result.haRole && `HA role ${isHaRole(result.haRole) ? HA_ROLE_LABEL[result.haRole].toLowerCase() : result.haRole}`,
  ].filter((f): f is string => typeof f === 'string')
  return (
    <div className="flex flex-col gap-2">
      <p className="font-medium">
        {result.ok ? 'Connection test passed.' : 'Connection test failed.'}
        {facts.length > 0 && <span className="font-normal text-fg-2"> {facts.join(', ')}.</span>}
      </p>
      <ol aria-label="Connection test steps" className="flex flex-col divide-y divide-line rounded-card border border-line">
        {result.steps.map((step) => (
          <li key={step.name} className="flex items-start gap-2 px-2 py-1.5">
            {step.ok ? (
              <Check className="mt-0.5 size-4 shrink-0 text-state-ok" aria-hidden="true" strokeWidth={3} />
            ) : (
              <X className="mt-0.5 size-4 shrink-0 text-state-alarm" aria-hidden="true" strokeWidth={3} />
            )}
            <span className="min-w-0 flex-1">
              <span className="font-medium">{TEST_STEP_LABEL[step.name] ?? step.name}</span>
              <span className="sr-only">{step.ok ? ': passed' : ': failed'}</span>
              {step.detail !== '' && <span className="block break-words text-fg-2">{step.detail}</span>}
            </span>
            <span className="num shrink-0 text-fg-2">{Math.round(step.durationMs)} ms</span>
          </li>
        ))}
      </ol>
    </div>
  )
}

interface FingerprintReviewProps {
  /** The certificate fingerprint the device presented during the test. */
  presented: string
  /** What the user typed in the fingerprint field (empty = trust on first use). */
  typed: string
  verified: boolean
  onVerifiedChange: (verified: boolean) => void
}

/** Certificate shown after a test in pinned mode (UI_DESIGN §4.6: fingerprint display; trust on first use). */
export function FingerprintReview({ presented, typed, verified, onVerifiedChange }: FingerprintReviewProps) {
  const typedNorm = normalizeFingerprint(typed)
  const match = typedNorm === normalizeFingerprint(presented)
  return (
    <div className="flex flex-col gap-2 rounded-card border border-line p-2">
      <p className="section-label">Certificate presented by the device (SHA-256)</p>
      <p className="num break-all" data-testid="presented-fingerprint">
        {formatFingerprint(presented)}
      </p>
      {typedNorm === '' ? (
        <>
          <p>
            No fingerprint was entered, so this certificate will be pinned when you save (trust on first use). Compare it
            with the certificate shown on the device before you continue.
          </p>
          <CheckboxField label="I have verified this certificate" checked={verified} onChange={onVerifiedChange} />
        </>
      ) : match ? (
        <p className="inline-flex items-center gap-1 text-state-ok">
          <Check className="size-4" aria-hidden="true" strokeWidth={3} />
          <span className="text-fg">Matches the fingerprint you entered.</span>
        </p>
      ) : (
        <p role="alert" className="inline-flex items-center gap-1">
          <X className="size-4 shrink-0 text-state-alarm" aria-hidden="true" strokeWidth={3} />
          <span>Does not match the fingerprint you entered. Connections will be refused until they agree.</span>
        </p>
      )}
    </div>
  )
}
