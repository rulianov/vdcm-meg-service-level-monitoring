import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { createChannel, notifyKeys, updateChannel, type Channel, type ChannelType, CHANNEL_TYPES, CHANNEL_TYPE_LABEL } from '@/api/notifications'
import { useSession } from '@/api/session'
import { Button } from '@/components/ui/Button'
import { CheckboxField, SelectField, TextField } from '@/features/vdcms/fields'
import { channelPayload, emptyChannelForm, formFromChannel, validateChannelForm, type ChannelForm, type FormErrors } from './channelForm'
import { SecretField, serverFieldErrors, writeError } from './common'
import { EmailFields } from './EmailFields'
import { FormDialog } from './FormDialog'

interface ChannelDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  /** The channel to edit; absent creates one. */
  channel?: Channel
  onSaved: (channel: Channel) => void
}

/** The type list names Microsoft Exchange Online as its own entry: it is an email channel with the Graph transport. */
const EXCHANGE_ONLINE = 'exchange_online'
type ChannelKind = ChannelType | typeof EXCHANGE_ONLINE
const KIND_OPTIONS: readonly { value: ChannelKind; label: string }[] = [
  { value: 'email', label: CHANNEL_TYPE_LABEL.email },
  { value: EXCHANGE_ONLINE, label: 'Email (Microsoft 365 / Exchange Online)' },
  ...CHANNEL_TYPES.filter((t) => t !== 'email').map((t) => ({ value: t, label: CHANNEL_TYPE_LABEL[t] })),
]

export function ChannelDialog({ open, onOpenChange, channel, onSaved }: ChannelDialogProps) {
  // The form lives in a child that is mounted only while the dialog is open, so every opening starts fresh.
  return (
    <FormShell open={open} onOpenChange={onOpenChange} channel={channel} onSaved={onSaved} key={channel?.id ?? 'new'} />
  )
}

function FormShell({ open, onOpenChange, channel, onSaved }: ChannelDialogProps) {
  const session = useSession()
  const queryClient = useQueryClient()
  const [form, setForm] = useState<ChannelForm>(() => (channel ? formFromChannel(channel) : emptyChannelForm()))
  const [errors, setErrors] = useState<FormErrors>({})
  const [failure, setFailure] = useState<string | null>(null)
  const editing = channel !== undefined
  const set = channel?.secretsSet ?? {}
  const patch = (p: Partial<ChannelForm>) => {
    setForm((f) => ({ ...f, ...p }))
  }

  const save = useMutation({
    mutationFn: (f: ChannelForm) => {
      const body = channelPayload(f)
      return editing ? updateChannel(channel.id, body, session.csrfToken) : createChannel(body, session.csrfToken)
    },
    onSuccess: async (saved) => {
      await queryClient.invalidateQueries({ queryKey: notifyKeys.channels })
      onSaved(saved)
      onOpenChange(false)
    },
    onError: (error) => {
      setErrors(Object.fromEntries(Object.entries(serverFieldErrors(error)).map(([k, v]) => [k.replace(/^config\./, '').replace(/^secrets\./, ''), v])))
      setFailure(writeError(error, editing ? 'save the channel' : 'create the channel'))
    },
  })

  function submit() {
    const found = validateChannelForm(form, channel)
    setErrors(found)
    setFailure(null)
    if (Object.keys(found).length === 0) save.mutate(form)
  }

  const type = form.type
  return (
    <FormDialog
      open={open}
      onOpenChange={onOpenChange}
      title={editing ? `Edit channel “${channel.name}”` : 'New channel'}
      description="Secrets are stored encrypted and can only be replaced, never read back."
      submitLabel={editing ? 'Save changes' : 'Create channel'}
      pending={save.isPending}
      error={failure}
      onSubmit={submit}
    >
      <TextField label="Name" value={form.name} onChange={(name) => { patch({ name }) }} required error={errors.name} />
      {!editing && (
        <SelectField<ChannelKind>
          label="Type"
          value={type === 'email' && form.transport === 'graph' ? EXCHANGE_ONLINE : type}
          options={KIND_OPTIONS}
          onChange={(k) => {
            if (k === EXCHANGE_ONLINE) patch({ type: 'email', transport: 'graph' })
            else patch({ type: k, ...(k === 'email' ? { transport: 'smtp' as const } : {}), port: k === 'email' && form.security === 'tls' ? '465' : form.port })
            setErrors({})
          }}
        />
      )}
      {editing && <p className="text-fg-2">Type: {type === 'email' && form.transport === 'graph' ? 'Email (Microsoft 365 / Exchange Online)' : CHANNEL_TYPE_LABEL[type]}. The type of a channel cannot change.</p>}

      {type === 'email' && <EmailFields form={form} patch={patch} errors={errors} set={set} editing={editing} />}

      {(type === 'slack' || type === 'teams') && (
        <SecretField
          label="Webhook URL"
          value={form.webhookUrl}
          onChange={(webhookUrl) => { patch({ webhookUrl }) }}
          isSet={set.webhookUrl === true}
          error={errors.webhookUrl}
          placeholder={type === 'slack' ? 'https://hooks.slack.com/services/…' : 'https://….logic.azure.com/workflows/…'}
          hint={
            type === 'slack'
              ? 'The incoming webhook of the Slack app. The URL is the credential: stored encrypted and never shown again.'
              : 'The URL of a Workflows “post to a channel when a webhook request is received” trigger. The URL is the credential: stored encrypted and never shown again.'
          }
        />
      )}

      {type === 'telegram' && (
        <>
          <SecretField label="Bot token" value={form.botToken} onChange={(botToken) => { patch({ botToken }) }} isSet={set.botToken === true} error={errors.botToken} placeholder="123456789:AA…" />
          <TextField label="Chat ID" value={form.chatId} onChange={(chatId) => { patch({ chatId }) }} mono required error={errors.chatId} hint="A numeric chat ID (groups are negative) or @channelname. The bot must be a member." />
        </>
      )}

      {type === 'webhook' && (
        <>
          <TextField label="URL" value={form.url} onChange={(url) => { patch({ url }) }} mono required error={errors.url} placeholder="https://hooks.example.com/vdcm" />
          <SelectField<'json' | 'alertmanager'>
            label="Format"
            value={form.format}
            options={[
              { value: 'json', label: 'JSON (documented in the API specification)' },
              { value: 'alertmanager', label: 'Alertmanager webhook (version 4)' },
            ]}
            onChange={(format) => { patch({ format }) }}
          />
          <SecretField
            label="Signing secret"
            value={form.hmacSecret}
            onChange={(hmacSecret) => { patch({ hmacSecret }) }}
            isSet={set.hmacSecret === true}
            hint="Optional. Every call carries X-VDCM-Signature, an HMAC-SHA256 of the timestamp and the body. Write-only."
          />
          <HeadersEditor form={form} set={set.headers === true} names={channel?.config.headerNames ?? []} patch={patch} error={errors.headers} />
        </>
      )}

      <TextField
        label="Rate limit (messages per minute)"
        value={form.rateLimit}
        onChange={(rateLimit) => { patch({ rateLimit }) }}
        inputMode="numeric"
        error={errors.rateLimit}
        hint="Empty uses the default of 30. Messages over the limit wait; they are not dropped."
      />
      <CheckboxField label="Enabled" checked={form.enabled} onChange={(enabled) => { patch({ enabled }) }} hint="A disabled channel receives nothing; rules that list it skip it." />
    </FormDialog>
  )
}

function HeadersEditor({ form, set, names, patch, error }: { form: ChannelForm; set: boolean; names: string[]; patch: (p: Partial<ChannelForm>) => void; error?: string }) {
  const editing = form.replaceHeaders || !set
  return (
    <fieldset className="flex flex-col gap-2 rounded-card border border-line p-3">
      <legend className="px-1 font-semibold">Custom headers</legend>
      {set && !form.replaceHeaders && (
        <div className="flex flex-wrap items-center gap-2">
          <p className="text-fg-2">
            {names.length} {names.length === 1 ? 'header is' : 'headers are'} set ({names.join(', ')}). Values are write-only.
          </p>
          <Button
            onClick={() => {
              patch({ replaceHeaders: true, headers: [] })
            }}
          >
            Replace all headers
          </Button>
        </div>
      )}
      {editing && (
        <>
          {form.headers.map((h, i) => (
            <div key={i} className="grid grid-cols-[1fr_1fr_auto] items-end gap-2">
              <TextField label="Name" value={h.name} mono onChange={(name) => { patch({ headers: form.headers.map((x, j) => (j === i ? { ...x, name } : x)), replaceHeaders: true }) }} placeholder="Authorization" />
              <TextField label="Value" type="password" value={h.value} mono autoComplete="new-password" onChange={(value) => { patch({ headers: form.headers.map((x, j) => (j === i ? { ...x, value } : x)), replaceHeaders: true }) }} />
              <Button
                aria-label={`Remove header ${h.name || i + 1}`}
                onClick={() => {
                  patch({ headers: form.headers.filter((_, j) => j !== i), replaceHeaders: true })
                }}
              >
                Remove
              </Button>
            </div>
          ))}
          <div>
            <Button
              onClick={() => {
                patch({ headers: [...form.headers, { name: '', value: '' }], replaceHeaders: true })
              }}
            >
              Add header
            </Button>
          </div>
          {set && form.headers.length === 0 && <p className="text-state-warning">Saving with no headers removes the stored ones.</p>}
        </>
      )}
      <p className="text-data text-fg-2">For tokens such as Authorization. Header values are secrets: stored encrypted and never shown again.</p>
      {error !== undefined && <p className="text-data text-state-alarm">{error}</p>}
    </fieldset>
  )
}
