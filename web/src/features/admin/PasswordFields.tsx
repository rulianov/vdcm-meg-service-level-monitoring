import { Check, Circle } from 'lucide-react'
import { cn } from '@/lib/cn'
import { TextField } from '@/features/vdcms/fields'
import type { PasswordPolicy } from '@/api/settings'
import { checkPassword, describePolicy } from './passwordPolicy'

interface PasswordFieldsProps {
  username: string
  password: string
  confirm: string
  /** The policy in force (from the API); undefined while it loads or when it cannot be read: the server then decides. */
  policy: PasswordPolicy | undefined
  onPassword: (value: string) => void
  onConfirm: (value: string) => void
  /** Server-side problem with the password (shown under the field). */
  error?: string
  label?: string
}

const SEGMENT = ['bg-line', 'bg-state-alarm', 'bg-state-warning', 'bg-state-ok', 'bg-state-ok'] as const

/**
 * A new password typed twice, with the policy shown as it is met (docs/UI_DESIGN.md §5: no surprises on submit).
 * The values stay in the form's state only; nothing here stores, logs or displays them after the dialog closes.
 */
export function PasswordFields({ username, password, confirm, policy, onPassword, onConfirm, error, label = 'Password' }: PasswordFieldsProps) {
  const check = checkPassword(password, username, policy)
  const mismatch = confirm !== '' && confirm !== password
  return (
    <div className="flex flex-col gap-2">
      <TextField
        label={label}
        type="password"
        value={password}
        onChange={onPassword}
        required
        autoComplete="new-password"
        hint={policy ? `Rules: ${describePolicy(policy).join('; ')}.` : 'The monitor checks the password when you save.'}
        error={error}
      />
      <div className="flex items-center gap-2" aria-live="polite">
        <div
          role="meter"
          aria-label="Password strength"
          aria-valuemin={0}
          aria-valuemax={4}
          aria-valuenow={check.score}
          aria-valuetext={check.label}
          className="flex flex-1 gap-1"
        >
          {[1, 2, 3, 4].map((i) => (
            <span key={i} className={cn('h-1.5 flex-1 rounded-chip', check.score >= i ? SEGMENT[check.score] : 'bg-line')} />
          ))}
        </div>
        <span className="w-28 text-right text-data text-fg-2">{check.label}</span>
      </div>
      {password !== '' && (
        <ul className="flex flex-col gap-0.5 text-data" aria-label="Password rules">
          {check.problems.length === 0 ? (
            <li className="flex items-center gap-1.5 text-state-ok">
              <Check className="size-3.5" aria-hidden="true" /> Meets the policy
            </li>
          ) : (
            check.problems.map((p) => (
              <li key={p} className="flex items-center gap-1.5 text-fg-2">
                <Circle className="size-3 shrink-0" aria-hidden="true" /> {p}
              </li>
            ))
          )}
        </ul>
      )}
      <TextField
        label="Repeat password"
        type="password"
        value={confirm}
        onChange={onConfirm}
        required
        autoComplete="new-password"
        error={mismatch ? 'The passwords do not match' : undefined}
      />
    </div>
  )
}

/**
 * True when the password meets the policy in force and was repeated correctly. When the policy could not be read
 * only the repeat is checked: the server refuses what the policy does not allow and says why.
 */
export function passwordReady(username: string, password: string, confirm: string, policy: PasswordPolicy | undefined): boolean {
  return password !== '' && checkPassword(password, username, policy).problems.length === 0 && password === confirm
}
