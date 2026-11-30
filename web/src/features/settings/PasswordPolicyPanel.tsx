import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Loader2, TriangleAlert } from 'lucide-react'
import { useId, useMemo, useState } from 'react'
import { ApiError } from '@/api/client'
import {
  passwordPolicyQuery,
  policyOf,
  savePasswordPolicy,
  settingsKeys,
  type PasswordPolicy,
  type PasswordPolicyResponse,
} from '@/api/settings'
import { useSession } from '@/api/session'
import { Button } from '@/components/ui/Button'
import { QueryError } from '@/components/ui/QueryError'
import { RelativeTime } from '@/components/ui/RelativeTime'
import { SkeletonRows } from '@/components/ui/Skeleton'
import { useToast } from '@/components/ui/Toast'
import { hasRole } from '@/domain/roles'
import { errorText } from '@/features/admin/adminErrors'
import { weakPolicyReasons } from '@/features/admin/passwordPolicy'
import { CheckboxField } from '@/features/vdcms/fields'
import { useNow } from '@/lib/useNow'
import { usePreferences } from '@/preferences/PreferencesProvider'

type FieldErrors = Record<string, string>

function fieldErrors(e: unknown): FieldErrors {
  const out: FieldErrors = {}
  if (e instanceof ApiError) for (const f of e.problem?.errors ?? []) out[f.field] = f.message
  return out
}

function NumberField({
  label,
  unit,
  hint,
  value,
  onChange,
  min,
  max,
  error,
  disabled,
}: {
  label: string
  unit: string
  hint?: string
  value: number
  onChange: (v: number) => void
  min: number
  max: number
  error?: string
  disabled: boolean
}) {
  const id = useId()
  const describedBy = [hint !== undefined ? `${id}-hint` : '', error !== undefined ? `${id}-err` : ''].filter(Boolean).join(' ')
  return (
    <div className="flex flex-col gap-0.5">
      <label htmlFor={id} className="font-medium">
        {label}
      </label>
      <span className="flex items-center gap-1.5">
        <input
          id={id}
          type="number"
          inputMode="numeric"
          min={min}
          max={max}
          step={1}
          value={Number.isNaN(value) ? '' : value}
          disabled={disabled}
          aria-invalid={error !== undefined}
          aria-describedby={describedBy || undefined}
          onChange={(e) => {
            onChange(e.target.value === '' ? NaN : Number(e.target.value))
          }}
          className="num w-24 rounded-chip border border-line bg-canvas px-2 py-1.5 text-fg disabled:opacity-60 aria-[invalid=true]:border-state-alarm"
        />
        <span className="text-fg-2">{unit}</span>
      </span>
      {hint !== undefined && (
        <span id={`${id}-hint`} className="max-w-prose text-data text-fg-2">
          {hint}
        </span>
      )}
      {error !== undefined && (
        <span id={`${id}-err`} className="max-w-prose text-data text-state-alarm">
          {error}
        </span>
      )}
    </div>
  )
}

/**
 * Admin: what a password must satisfy when it is SET (a user is added, a password is reset). An administrator
 * edits it; an engineer sees it read-only. It is not retroactive: no stored password is checked again, nobody is
 * asked to change theirs, and sign-in never looks at the policy.
 */
export function PasswordPolicyPanel() {
  const query = useQuery(passwordPolicyQuery())
  if (query.isPending) return <SkeletonRows rows={5} label="Loading the password policy" />
  if (query.isError) return <QueryError what="the password policy" error={query.error} onRetry={() => void query.refetch()} />
  return <PolicyForm data={query.data} />
}

function PolicyForm({ data }: { data: PasswordPolicyResponse }) {
  const session = useSession()
  const canChange = hasRole(session.role, 'admin')
  const toast = useToast()
  const qc = useQueryClient()
  const { preferences } = usePreferences()
  const now = useNow()
  // What was typed; null shows the stored policy.
  const [edit, setEdit] = useState<PasswordPolicy | null>(null)
  const [conflict, setConflict] = useState(false)
  const current = useMemo(() => policyOf(data), [data])
  const draft = edit ?? current
  const set = (patch: Partial<PasswordPolicy>) => {
    setEdit({ ...draft, ...patch })
  }
  const changed = JSON.stringify(draft) !== JSON.stringify(current)
  const numbers = [draft.minLength, draft.maxLength, draft.minClasses, draft.skipClassesFrom]
  const complete = numbers.every((n) => Number.isInteger(n))

  const save = useMutation({
    mutationFn: () => savePasswordPolicy(draft, data.etag, session.csrfToken),
    onSuccess: (res) => {
      qc.setQueryData(settingsKeys.passwordPolicy, res)
      setEdit(null)
      setConflict(false)
      toast.success('Password policy saved. It applies to the next password that is set; existing passwords keep working.')
    },
    onError: (e) => {
      if (e instanceof ApiError && e.status === 412) {
        setConflict(true)
        setEdit(null)
        void qc.invalidateQueries({ queryKey: settingsKeys.passwordPolicy })
      }
    },
  })
  const errs = fieldErrors(save.error)
  const off = !canChange
  const weak = weakPolicyReasons(draft)
  const sameAs = (p: PasswordPolicy) => JSON.stringify(draft) === JSON.stringify(p)
  const { limits } = data

  return (
    <form
      aria-label="Password policy"
      noValidate
      className="flex max-w-prose flex-col gap-5"
      onSubmit={(e) => {
        e.preventDefault()
        if (canChange && changed && complete && !save.isPending) save.mutate()
      }}
    >
      <p className="text-fg-2">
        These rules apply when a password is <em>set</em>: when you add a user or reset a password in Admin &gt; Users. They are
        not applied to passwords that already exist, nobody is asked to change theirs, and signing in is not affected. Password
        hashing and the lock after failed sign-ins do not change with the policy.
      </p>

      {weak.length > 0 && (
        <div role="note" className="flex gap-2 rounded-chip border border-state-warning px-2 py-1.5 text-state-warning">
          <TriangleAlert className="mt-0.5 size-4 shrink-0" aria-hidden="true" />
          <div>
            <p>Weak passwords can be guessed quickly; keep the UI off the public internet.</p>
            <ul className="list-disc pl-5 text-data">
              {weak.map((w) => (
                <li key={w}>{w}</li>
              ))}
            </ul>
            <p className="text-data">Sign-in attempts are rate limited and an account locks after repeated failures, but a short password still falls quickly.</p>
          </div>
        </div>
      )}

      <fieldset className="flex flex-col gap-3" disabled={off}>
        <legend className="mb-1 font-semibold">Length</legend>
        <div className="flex flex-wrap gap-x-6 gap-y-3">
          <NumberField
            label="Minimum length"
            unit="characters"
            hint={`1 to ${limits.minLengthMax}. The default is ${data.defaults.minLength}.`}
            value={draft.minLength}
            onChange={(v) => { set({ minLength: v }) }}
            min={1}
            max={limits.minLengthMax}
            error={errs.minLength}
            disabled={off}
          />
          <NumberField
            label="Maximum length"
            unit="bytes"
            hint={`Not shorter than the minimum, at most ${limits.maxLengthMax}: the longest password that is hashed.`}
            value={draft.maxLength}
            onChange={(v) => { set({ maxLength: v }) }}
            min={1}
            max={limits.maxLengthMax}
            error={errs.maxLength}
            disabled={off}
          />
        </div>
      </fieldset>

      <fieldset className="flex flex-col gap-3" disabled={off}>
        <legend className="mb-1 font-semibold">Characters</legend>
        <div className="flex flex-wrap gap-x-6 gap-y-3">
          <NumberField
            label="Classes to mix"
            unit="of 4"
            hint="Lower case, upper case, digits and symbols are the four classes. 0 asks for none."
            value={draft.minClasses}
            onChange={(v) => { set({ minClasses: v }) }}
            min={0}
            max={4}
            error={errs.minClasses}
            disabled={off}
          />
          <NumberField
            label="Classes not needed from length"
            unit="characters"
            hint="A long passphrase is strong by its length. 0 means the classes are always needed."
            value={draft.skipClassesFrom}
            onChange={(v) => { set({ skipClassesFrom: v }) }}
            min={0}
            max={limits.maxLengthMax}
            error={errs.skipClassesFrom}
            disabled={off}
          />
        </div>
        <div className="flex flex-col gap-2" role="group" aria-label="Classes that are always required">
          <CheckboxField label="Require a lower case letter" checked={draft.requireLowercase} onChange={(v) => { set({ requireLowercase: v }) }} disabled={off} />
          <CheckboxField label="Require an upper case letter" checked={draft.requireUppercase} onChange={(v) => { set({ requireUppercase: v }) }} disabled={off} />
          <CheckboxField label="Require a digit" checked={draft.requireDigit} onChange={(v) => { set({ requireDigit: v }) }} disabled={off} />
          <CheckboxField label="Require a symbol or space" checked={draft.requireSymbol} onChange={(v) => { set({ requireSymbol: v }) }} disabled={off} />
        </div>
      </fieldset>

      <fieldset className="flex flex-col gap-2" disabled={off}>
        <legend className="mb-1 font-semibold">Refuse</legend>
        <CheckboxField
          label="Common passwords"
          hint="A short built-in list such as password, 123456 and qwerty."
          checked={draft.rejectCommon}
          onChange={(v) => { set({ rejectCommon: v }) }}
          disabled={off}
        />
        <CheckboxField
          label="A password that contains the user name"
          hint="Only for user names of three characters or more."
          checked={draft.rejectUsernameInPassword}
          onChange={(v) => { set({ rejectUsernameInPassword: v }) }}
          disabled={off}
        />
        <CheckboxField
          label="One character repeated"
          hint="Such as aaaaaaaaaaaa. Also refuses a single character."
          checked={draft.rejectRepeatedChar}
          onChange={(v) => { set({ rejectRepeatedChar: v }) }}
          disabled={off}
        />
      </fieldset>

      {conflict && (
        <p role="alert" className="rounded-chip border border-state-warning px-2 py-1.5 text-state-warning">
          Someone else changed the password policy while you were editing. The current values are shown; check your entries and save again.
        </p>
      )}
      {save.isError && !conflict && (
        <p role="alert" className="rounded-chip border border-state-alarm px-2 py-1.5 text-state-alarm">
          {errorText(save.error, 'save the password policy')}
        </p>
      )}

      {canChange ? (
        <div className="flex flex-wrap items-center gap-2">
          <Button type="submit" variant="primary" disabled={!changed || !complete || save.isPending}>
            {save.isPending && <Loader2 className="size-4 animate-spin" aria-hidden="true" />} Save password policy
          </Button>
          <Button disabled={!changed || save.isPending} onClick={() => { setEdit(null); setConflict(false) }}>
            Discard changes
          </Button>
          <Button disabled={sameAs(data.simple) || save.isPending} onClick={() => { setEdit(policyOf(data.simple)) }}>
            Simple preset
          </Button>
          <Button disabled={sameAs(data.defaults) || save.isPending} onClick={() => { setEdit(policyOf(data.defaults)) }}>
            Default
          </Button>
        </div>
      ) : (
        <p className="text-fg-2">An administrator can change the password policy.</p>
      )}
      <p className="text-data text-fg-2">
        The simple preset asks for one character at least, no classes, and does not refuse common passwords. Both presets fill the
        form; nothing changes until you save.
      </p>
      {data.custom && data.updatedAt && (
        <p className="text-fg-2">
          Changed <RelativeTime iso={data.updatedAt} now={now} zone={preferences.timeZone} />
          {data.updatedBy ? ` by ${data.updatedBy}` : ''}
        </p>
      )}
    </form>
  )
}
