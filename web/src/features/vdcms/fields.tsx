import { useId, type HTMLInputTypeAttribute, type ReactNode } from 'react'
import { cn } from '@/lib/cn'

export const control =
  'w-full rounded-chip border border-line bg-canvas px-2 py-1.5 text-fg placeholder:text-fg-muted aria-[invalid=true]:border-state-alarm disabled:opacity-60'

interface FieldFrameProps {
  id: string
  label: string
  required?: boolean
  hint?: ReactNode
  error?: string
  className?: string
  children: ReactNode
}

export function FieldFrame({ id, label, required, hint, error, className, children }: FieldFrameProps) {
  return (
    <div className={cn('flex min-w-0 flex-col gap-1', className)}>
      <label
        htmlFor={id}
        className={cn('font-medium', required && "after:ml-0.5 after:text-state-alarm after:content-['*']")}
      >
        {label}
      </label>
      {children}
      {hint !== undefined && (
        <p id={`${id}-hint`} className="text-data text-fg-2">
          {hint}
        </p>
      )}
      {error !== undefined && (
        <p id={`${id}-error`} className="text-data text-state-alarm">
          {error}
        </p>
      )}
    </div>
  )
}

export const describedBy = (id: string, hint: ReactNode, error: string | undefined) =>
  [hint !== undefined ? `${id}-hint` : '', error !== undefined ? `${id}-error` : ''].filter(Boolean).join(' ') || undefined

interface TextFieldProps {
  label: string
  value: string
  onChange: (value: string) => void
  type?: HTMLInputTypeAttribute
  required?: boolean
  hint?: ReactNode
  error?: string
  /** Addresses, ports and fingerprints use the monospace face (§3.4). */
  mono?: boolean
  inputMode?: 'numeric' | 'text'
  autoComplete?: string
  placeholder?: string
  className?: string
  disabled?: boolean
  /** The id of a <datalist> that offers suggestions; free text stays possible. */
  list?: string
}

export function TextField({
  label,
  value,
  onChange,
  type = 'text',
  required,
  hint,
  error,
  mono,
  inputMode,
  autoComplete = 'off',
  placeholder,
  className,
  disabled,
  list,
}: TextFieldProps) {
  const id = useId()
  return (
    <FieldFrame id={id} label={label} required={required} hint={hint} error={error} className={className}>
      <input
        id={id}
        type={type}
        value={value}
        onChange={(e) => {
          onChange(e.target.value)
        }}
        aria-required={required}
        aria-invalid={error !== undefined}
        aria-describedby={describedBy(id, hint, error)}
        autoComplete={autoComplete}
        autoCapitalize="off"
        spellCheck={false}
        inputMode={inputMode}
        placeholder={placeholder}
        disabled={disabled}
        list={list}
        className={cn(control, mono && 'num')}
      />
    </FieldFrame>
  )
}

interface SelectFieldProps<T extends string> {
  label: string
  value: T
  options: readonly { value: T; label: string }[]
  onChange: (value: T) => void
  hint?: ReactNode
  error?: string
  className?: string
}

export function SelectField<T extends string>({ label, value, options, onChange, hint, error, className }: SelectFieldProps<T>) {
  const id = useId()
  return (
    <FieldFrame id={id} label={label} hint={hint} error={error} className={className}>
      <select
        id={id}
        value={value}
        onChange={(e) => {
          const next = options.find((o) => o.value === e.target.value)
          if (next) onChange(next.value)
        }}
        aria-invalid={error !== undefined}
        aria-describedby={describedBy(id, hint, error)}
        className={control}
      >
        {options.map((o) => (
          <option key={o.value} value={o.value}>
            {o.label}
          </option>
        ))}
      </select>
    </FieldFrame>
  )
}

interface CheckboxFieldProps {
  label: ReactNode
  checked: boolean
  onChange: (checked: boolean) => void
  hint?: ReactNode
  className?: string
  disabled?: boolean
}

export function CheckboxField({ label, checked, onChange, hint, className, disabled }: CheckboxFieldProps) {
  const id = useId()
  return (
    <div className={cn('flex items-start gap-2', className)}>
      <input
        id={id}
        type="checkbox"
        checked={checked}
        disabled={disabled}
        aria-describedby={hint !== undefined ? `${id}-hint` : undefined}
        onChange={(e) => {
          onChange(e.target.checked)
        }}
        className="mt-0.5 size-4 accent-accent"
      />
      <div className="min-w-0">
        <label htmlFor={id} className="font-medium">
          {label}
        </label>
        {hint !== undefined && (
          <p id={`${id}-hint`} className="text-data text-fg-2">
            {hint}
          </p>
        )}
      </div>
    </div>
  )
}

interface SegmentedFieldProps<T extends string> {
  label: string
  value: T
  options: readonly { value: T; label: string }[]
  onChange: (value: T) => void
  hint?: ReactNode
  error?: string
  className?: string
}

/** A few mutually exclusive choices as one joined control. Real radios underneath: arrows, Tab and screen readers behave natively. */
export function SegmentedField<T extends string>({ label, value, options, onChange, hint, error, className }: SegmentedFieldProps<T>) {
  const id = useId()
  return (
    <fieldset className={cn('flex min-w-0 flex-col gap-1', className)} aria-describedby={describedBy(id, hint, error)}>
      <legend className="mb-1 font-medium">{label}</legend>
      <div className="inline-flex w-fit max-w-full overflow-hidden rounded-chip border border-line bg-canvas">
        {options.map((o) => (
          <label
            key={o.value}
            className={cn(
              'cursor-pointer border-l border-line px-3 py-1.5 font-medium first:border-l-0 has-[:focus-visible]:outline-2 has-[:focus-visible]:-outline-offset-2 has-[:focus-visible]:outline-accent',
              value === o.value ? 'bg-accent text-on-state' : 'text-fg hover:bg-surface',
            )}
          >
            <input
              type="radio"
              name={id}
              value={o.value}
              checked={value === o.value}
              onChange={() => {
                onChange(o.value)
              }}
              className="sr-only"
            />
            {o.label}
          </label>
        ))}
      </div>
      {hint !== undefined && (
        <p id={`${id}-hint`} className="text-data text-fg-2">
          {hint}
        </p>
      )}
      {error !== undefined && (
        <p id={`${id}-error`} className="text-data text-state-alarm">
          {error}
        </p>
      )}
    </fieldset>
  )
}
