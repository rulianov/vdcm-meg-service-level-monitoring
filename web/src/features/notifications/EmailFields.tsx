import { useId, type ReactNode } from 'react'
import type { EmailLayout, EmailSubjectStyle, EmailTransport, GraphCloud, SecretsSet, SmtpAuthMechanism } from '@/api/notifications'
import { PRODUCT_NAME } from '@/domain/brand'
import { CheckboxField, FieldFrame, SelectField, TextField, control, describedBy } from '@/features/vdcms/fields'
import type { ChannelForm, FormErrors } from './channelForm'
import { SecretField, TagInput } from './common'

const SECURITY_OPTIONS = [
  { value: 'starttls', label: 'STARTTLS (port 587)' },
  { value: 'tls', label: 'TLS from the start (port 465)' },
  { value: 'none', label: 'None (port 25, a relay on a trusted network)' },
] as const

const TRANSPORT_OPTIONS: readonly { value: EmailTransport; label: string }[] = [
  { value: 'smtp', label: 'SMTP server' },
  { value: 'graph', label: 'Microsoft 365 / Exchange Online (Graph)' },
]

const AUTH_OPTIONS: readonly { value: SmtpAuthMechanism; label: string }[] = [
  { value: 'auto', label: 'Auto (PLAIN, else LOGIN, as the server offers)' },
  { value: 'plain', label: 'PLAIN' },
  { value: 'login', label: 'LOGIN' },
]

const CLOUD_OPTIONS: readonly { value: GraphCloud; label: string }[] = [
  { value: 'global', label: 'Commercial (also GCC)' },
  { value: 'usgov', label: 'US Government (GCC High, DoD)' },
  { value: 'china', label: 'China (21Vianet)' },
]

const LAYOUT_OPTIONS: readonly { value: EmailLayout; label: string }[] = [
  { value: 'wide', label: 'Wide (for a big screen)' },
  { value: 'compact', label: 'Compact (one narrow card)' },
]

const SUBJECT_OPTIONS: readonly { value: EmailSubjectStyle; label: string }[] = [
  { value: 'status', label: 'Status first (RESOLVED · name)' },
  { value: 'thread', label: 'Keep alarm and resolution in one thread' },
]

/** Zone names to pick from; any other IANA name can still be typed. */
export const COMMON_TIME_ZONES = [
  'UTC', 'Europe/London', 'Europe/Dublin', 'Europe/Lisbon', 'Europe/Madrid', 'Europe/Paris', 'Europe/Berlin', 'Europe/Amsterdam', 'Europe/Rome',
  'Europe/Zurich', 'Europe/Stockholm', 'Europe/Warsaw', 'Europe/Athens', 'Europe/Kyiv', 'Europe/Istanbul', 'Europe/Moscow', 'Africa/Cairo',
  'Africa/Johannesburg', 'Asia/Dubai', 'Asia/Kolkata', 'Asia/Bangkok', 'Asia/Singapore', 'Asia/Shanghai', 'Asia/Tokyo', 'Asia/Seoul',
  'Australia/Perth', 'Australia/Sydney', 'Pacific/Auckland', 'America/Sao_Paulo', 'America/New_York', 'America/Toronto', 'America/Chicago',
  'America/Denver', 'America/Los_Angeles', 'America/Mexico_City',
] as const

interface TextAreaFieldProps {
  label: string
  value: string
  onChange: (value: string) => void
  hint?: ReactNode
  error?: string
  placeholder?: string
  rows?: number
}

function TextAreaField({ label, value, onChange, hint, error, placeholder, rows = 5 }: TextAreaFieldProps) {
  const id = useId()
  return (
    <FieldFrame id={id} label={label} hint={hint} error={error}>
      <textarea
        id={id}
        value={value}
        rows={rows}
        placeholder={placeholder}
        spellCheck={false}
        autoCapitalize="off"
        autoComplete="off"
        aria-invalid={error !== undefined}
        aria-describedby={describedBy(id, hint, error)}
        onChange={(e) => {
          onChange(e.target.value)
        }}
        className={`${control} num resize-y text-data`}
      />
    </FieldFrame>
  )
}

interface EmailFieldsProps {
  form: ChannelForm
  patch: (p: Partial<ChannelForm>) => void
  errors: FormErrors
  /** The secrets the channel being edited holds; empty for a new channel. */
  set: SecretsSet
  editing: boolean
}

/** The email part of the channel form (design 7.6): the transport decides which of the connection fields exist. */
export function EmailFields({ form, patch, errors, set, editing }: EmailFieldsProps) {
  const zonesId = useId()
  const graph = form.transport === 'graph'
  const usesPassword = form.username.trim() !== '' && (form.password !== '' || set.password === true)
  return (
    <>
      <SelectField<EmailTransport>
        label="Transport"
        value={form.transport}
        options={TRANSPORT_OPTIONS}
        onChange={(transport) => {
          patch({ transport })
        }}
        error={errors.transport}
      />

      {!graph && (
        <>
          <div className="grid grid-cols-[1fr_7rem] gap-3">
            <TextField label="SMTP server" value={form.host} onChange={(host) => { patch({ host }) }} mono required error={errors.host} placeholder="smtp.example.com" />
            <TextField label="Port" value={form.port} onChange={(port) => { patch({ port }) }} mono inputMode="numeric" required error={errors.port} />
          </div>
          <SelectField<'starttls' | 'tls' | 'none'>
            label="Encryption"
            value={form.security}
            options={SECURITY_OPTIONS}
            onChange={(security) => {
              patch({ security, port: security === 'tls' ? '465' : security === 'none' ? '25' : '587' })
            }}
            error={errors.security}
          />
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <TextField label="User name" value={form.username} onChange={(username) => { patch({ username }) }} error={errors.username} hint="Empty for a relay without sign-in." autoComplete="off" />
            <SecretField label="Password" value={form.password} onChange={(password) => { patch({ password }) }} isSet={set.password === true} error={errors.password} />
          </div>
          <SelectField<SmtpAuthMechanism>
            label="Authentication"
            value={form.authMechanism === '' ? 'auto' : form.authMechanism}
            options={AUTH_OPTIONS}
            onChange={(authMechanism) => {
              patch({ authMechanism })
            }}
            error={errors.authMechanism}
            hint="Only used when a user name is set. Auto reads what the server offers."
          />
          {usesPassword && (
            <TextField
              label="Secret expires on"
              type="date"
              value={form.expiresOn}
              onChange={(expiresOn) => { patch({ expiresOn }) }}
              error={errors.secretExpiresAt}
              hint="Optional. This page warns 30 days before the password expires. Nothing else happens on that day."
            />
          )}
          <TextAreaField
            label="Trusted CA certificate (PEM)"
            value={form.tlsCaPem}
            onChange={(tlsCaPem) => { patch({ tlsCaPem }) }}
            error={errors.tlsCaPem}
            placeholder="-----BEGIN CERTIFICATE-----"
            hint="For a server whose certificate comes from your own CA (typical for Exchange on-premises). Paste the CA certificate here: this is better than “skip verification” because the server is still checked. Public data, not a secret."
          />
          <CheckboxField
            label="Accept a self-signed certificate"
            checked={form.tlsSkipVerify}
            onChange={(tlsSkipVerify) => { patch({ tlsSkipVerify }) }}
            hint="Encrypts, but does not check who the server is. Only for a relay you trust on a private network. Prefer the CA certificate above."
          />
        </>
      )}

      {graph && (
        <>
          <p className="text-fg-2">
            Sends through Microsoft Graph with an Entra application that has the Mail.Send permission. Use this for Exchange Online; for Exchange on-premises use an SMTP server.
          </p>
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <TextField label="Tenant ID" value={form.tenantId} onChange={(tenantId) => { patch({ tenantId }) }} mono required error={errors.tenantId} placeholder="Directory (tenant) ID" />
            <TextField label="Application (client) ID" value={form.clientId} onChange={(clientId) => { patch({ clientId }) }} mono required error={errors.clientId} placeholder="11111111-2222-3333-4444-555555555555" />
          </div>
          <SecretField
            label="Client secret"
            value={form.clientSecret}
            onChange={(clientSecret) => { patch({ clientSecret }) }}
            isSet={set.clientSecret === true}
            error={errors.clientSecret}
            hint="The secret’s Value, not its Secret ID. Stored encrypted, never shown again."
          />
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <SelectField<GraphCloud> label="Cloud" value={form.cloud} options={CLOUD_OPTIONS} onChange={(cloud) => { patch({ cloud }) }} error={errors.cloud} />
            <TextField
              label="Secret expires on"
              type="date"
              value={form.expiresOn}
              onChange={(expiresOn) => { patch({ expiresOn }) }}
              error={errors.secretExpiresAt}
              hint="Optional. This page warns 30 days before. Nothing else happens on that day."
            />
          </div>
          <p className="text-data text-fg-2">
            The monitor must reach login.microsoftonline.com and graph.microsoft.com on port 443 (for US Government and China the hosts of that cloud). If VDCM_MON_NOTIFY_ALLOW_HOSTS is set, add both names to it.
          </p>
        </>
      )}

      <TextField
        label="From"
        value={form.from}
        onChange={(from) => { patch({ from }) }}
        required
        error={errors.from}
        placeholder={graph ? 'service-health@example.com' : `${PRODUCT_NAME} <monitor@example.com>`}
        hint={graph ? 'The mailbox that sends. Prefer a shared mailbox that this app may send as and nothing else.' : undefined}
      />
      <TagInput label="Recipients" tags={form.to} onChange={(to) => { patch({ to }) }} error={errors.to} placeholder="noc@example.com" hint="To. Press Enter to add an address. At most 50 addresses in total with Cc and Bcc." />
      <TagInput label="Cc" tags={form.cc} onChange={(cc) => { patch({ cc }) }} error={errors.cc} placeholder="lead@example.com" hint="Optional. Recipients see Cc addresses." />
      <TagInput label="Bcc" tags={form.bcc} onChange={(bcc) => { patch({ bcc }) }} error={errors.bcc} placeholder="archive@example.com" hint="Optional. Bcc is not shown to recipients." />
      <TextField label="Reply-to" value={form.replyTo} onChange={(replyTo) => { patch({ replyTo }) }} error={errors.replyTo} placeholder="noc@example.com" hint="Optional. Where replies go; the sending mailbox is usually not read by anyone." />
      <TextField label="Subject prefix" value={form.subjectPrefix} onChange={(subjectPrefix) => { patch({ subjectPrefix }) }} error={errors.subjectPrefix} placeholder="[Service Health]" />

      <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
        <SelectField<EmailLayout>
          label="Layout"
          value={form.layout === '' ? 'compact' : form.layout}
          options={LAYOUT_OPTIONS}
          onChange={(layout) => { patch({ layout }) }}
          error={errors.layout}
        />
        <SelectField<EmailSubjectStyle>
          label="Subject style"
          value={form.subjectStyle === '' ? 'status' : form.subjectStyle}
          options={SUBJECT_OPTIONS}
          onChange={(subjectStyle) => { patch({ subjectStyle }) }}
          error={errors.subjectStyle}
        />
      </div>
      <TextField
        label="Time zone"
        value={form.timeZone}
        onChange={(timeZone) => { patch({ timeZone }) }}
        list={zonesId}
        mono
        error={errors.timeZone}
        placeholder="UTC"
        hint="An IANA name such as Europe/Berlin. Empty shows UTC. Times are then shown in this zone and in UTC."
      />
      <datalist id={zonesId}>
        {COMMON_TIME_ZONES.map((z) => (
          <option key={z} value={z} />
        ))}
      </datalist>
      <CheckboxField
        label="Mark critical alarms as high importance"
        checked={form.importance !== 'normal'}
        onChange={(on) => { patch({ importance: on ? 'auto' : 'normal' }) }}
        hint="Outlook shows a red exclamation mark on a critical alarm. Off sends every message with normal importance."
      />

      {!graph && (
        <details open={form.heloName !== '' || form.returnPath !== '' || errors.heloName !== undefined || errors.returnPath !== undefined ? true : undefined} className="rounded-card border border-line px-3 py-2">
          <summary className="cursor-pointer font-medium">Advanced</summary>
          <div className="mt-2 flex flex-col gap-3">
            <TextField
              label="HELO name"
              value={form.heloName}
              onChange={(heloName) => { patch({ heloName }) }}
              mono
              error={errors.heloName}
              placeholder="monitor.example.com"
              hint="How the monitor introduces itself to the server. Empty uses the domain of the From address."
            />
            <TextField
              label="Return path"
              value={form.returnPath}
              onChange={(returnPath) => { patch({ returnPath }) }}
              mono
              error={errors.returnPath}
              placeholder="bounces@example.com"
              hint="Where bounces go. Empty uses the From address."
            />
          </div>
        </details>
      )}

      <p className="text-data text-fg-2">
        {editing ? 'The Test button in the channel list sends with the saved settings: save your changes first.' : 'Save the channel first to test it: the Test button is in the channel list.'}
      </p>
    </>
  )
}
