import * as Dialog from '@radix-ui/react-dialog'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Loader2, X } from 'lucide-react'
import { useEffect, useId, useRef, useState, type SubmitEvent } from 'react'
import { ApiError } from '@/api/client'
import { useSession } from '@/api/session'
import {
  createVdcm,
  testStoredVdcm,
  testVdcmDefinition,
  updateVdcm,
  vdcmKeys,
  type TestResult,
  type Vdcm,
  type VdcmCreateRequest,
  type VdcmUpdateRequest,
} from '@/api/vdcms'
import { Button } from '@/components/ui/Button'
import { useToast } from '@/components/ui/Toast'
import {
  PRODUCTS,
  PRODUCT_LABEL,
  TLS_MODES,
  TLS_MODE_LABEL,
  normalizeFingerprint,
} from '@/domain/vdcm'
import { FingerprintReview, TestSteps } from './ConnectionTestResult'
import { displayName } from './display'
import { deviceTagKeys } from '@/api/deviceTags'
import { CheckboxField, SegmentedField, TextField } from './fields'
import { DeviceHaBlock } from './DeviceHaBlock'
import { HaGroupsDialog, type GroupsIntent } from './HaGroupsDialog'
import { TagsField } from './TagsField'
import {
  ADVANCED_FIELDS,
  buildDefinition,
  buildPatch,
  connectionSignature,
  emptyValues,
  mapProblem,
  retargetExplanation,
  retargetedFields,
  validate,
  valuesFromVdcm,
  type FieldErrors,
  type FieldKey,
  type VdcmFormValues,
} from './formState'

/** Fields a connection test depends on; the rest of the form is not needed to run one. */
const TEST_FIELDS: readonly FieldKey[] = [
  'mgmtHost', 'restPort', 'metricsServicePort', 'metricsHostPort', 'fingerprint', 'readUsername', 'readPassword',
]

type TestJob = { signature: string } & ({ kind: 'definition'; body: VdcmCreateRequest } | { kind: 'saved'; id: string })
type SaveJob = { kind: 'create'; body: VdcmCreateRequest } | { kind: 'update'; id: string; body: VdcmUpdateRequest }

interface TestOutcome {
  signature: string
  result: TestResult
  source: 'form' | 'saved'
}

const MEG_HELP = 'MEG uses the same REST API; metric and alarm coverage for MEG is still being verified.'

function networkMessage(error: unknown, what: string): string {
  return error instanceof ApiError ? error.message : `Could not reach the monitor to ${what}. Check your network connection.`
}

interface VdcmFormDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  /** Present = edit this device; absent = add a new one. */
  vdcm?: Vdcm
}

/** Add / Edit device (UI_DESIGN §4.6). The form is mounted only while open, so every opening starts clean. */
export function VdcmFormDialog({ open, onOpenChange, vdcm }: VdcmFormDialogProps) {
  const contentRef = useRef<HTMLDivElement>(null)
  const editing = vdcm !== undefined
  // The HA group dialog opens on top of this one (the membership is edited there only), so a half-filled form stays.
  const [groups, setGroups] = useState<GroupsIntent | null>(null)
  return (
    <Dialog.Root open={open} onOpenChange={onOpenChange}>
      <Dialog.Portal>
        <Dialog.Overlay className="fixed inset-0 z-40 bg-scrim data-[state=open]:animate-[fade-in_150ms_ease-out]" />
        <Dialog.Content
          ref={contentRef}
          // A half-filled form must not vanish on a stray click; Esc and Cancel still close it.
          onInteractOutside={(event) => {
            event.preventDefault()
          }}
          onOpenAutoFocus={(event) => {
            event.preventDefault()
            contentRef.current?.querySelector<HTMLElement>('input, select')?.focus()
          }}
          className="fixed top-1/2 left-1/2 z-50 flex max-h-[calc(100dvh-2rem)] w-[min(42rem,calc(100vw-2rem))] -translate-x-1/2 -translate-y-1/2 flex-col rounded-card border border-line bg-raised text-fg shadow-raised data-[state=open]:animate-[fade-in_150ms_ease-out]"
        >
          <header className="flex items-start gap-3 border-b border-line px-4 py-3">
            <div className="min-w-0 flex-1">
              <Dialog.Title className="text-title font-semibold">
                {editing ? `Edit ${displayName(vdcm)}` : 'Add device'}
              </Dialog.Title>
              <Dialog.Description className="mt-0.5 text-fg-2">
                {editing
                  ? 'Passwords are never shown. Leave a password empty to keep the stored one, unless you change the address, a port or the TLS settings: then enter it again.'
                  : 'Register a device to monitor. Passwords are stored encrypted and are not shown again.'}
              </Dialog.Description>
            </div>
            <Dialog.Close aria-label="Close" className="rounded-chip p-1 text-fg-2 hover:bg-surface hover:text-fg">
              <X className="size-4" aria-hidden="true" />
            </Dialog.Close>
          </header>
          <VdcmForm
            vdcm={vdcm}
            onClose={() => {
              onOpenChange(false)
            }}
            onOpenGroups={setGroups}
          />
          {groups !== null && (
            <HaGroupsDialog
              open
              intent={groups}
              onOpenChange={(next) => {
                if (!next) setGroups(null)
              }}
            />
          )}
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  )
}

function VdcmForm({ vdcm, onClose, onOpenGroups }: { vdcm: Vdcm | undefined; onClose: () => void; onOpenGroups: (intent: GroupsIntent) => void }) {
  const session = useSession()
  const queryClient = useQueryClient()
  const toast = useToast()
  const radioName = useId()
  const formRef = useRef<HTMLFormElement>(null)
  const editing = vdcm !== undefined

  const [values, setValues] = useState<VdcmFormValues>(() => (vdcm ? valuesFromVdcm(vdcm) : emptyValues()))
  const [removePrivileged, setRemovePrivileged] = useState(false)
  const [errors, setErrors] = useState<FieldErrors>({})
  const [general, setGeneral] = useState<string[]>([])
  const [advancedOpen, setAdvancedOpen] = useState(false)
  const [test, setTest] = useState<TestOutcome | null>(null)
  const [testError, setTestError] = useState<string | null>(null)
  /** The presented fingerprint the user has confirmed; ticking applies to that exact value. */
  const [verifiedFingerprint, setVerifiedFingerprint] = useState('')
  const [focusRequest, setFocusRequest] = useState(0)

  useEffect(() => {
    if (focusRequest > 0) formRef.current?.querySelector<HTMLElement>('[aria-invalid="true"]')?.focus()
  }, [focusRequest])

  function set<K extends FieldKey>(key: K, value: VdcmFormValues[K]) {
    setValues((v) => ({ ...v, [key]: value }))
    setErrors((e) => (e[key] === undefined ? e : Object.fromEntries(Object.entries(e).filter(([k]) => k !== key))))
  }

  function showErrors(fields: FieldErrors, messages: string[]) {
    setErrors(fields)
    setGeneral(messages)
    if (ADVANCED_FIELDS.some((k) => fields[k] !== undefined)) setAdvancedOpen(true)
    setFocusRequest((n) => n + 1)
  }

  // ---- connection test ---------------------------------------------------------------

  const signature = connectionSignature(values)
  const currentTest = test?.signature === signature ? test : null
  const presented = currentTest?.result.fingerprint
  const typedFingerprint = normalizeFingerprint(values.fingerprint)
  const pinned = values.tlsMode === 'pinned'
  /** Trust on first use: pinned, and the user did not supply the fingerprint. */
  const needsVerification = pinned && typedFingerprint === ''
  const verified = presented !== undefined && presented !== '' && verifiedFingerprint === presented

  const savedConnection = vdcm ? connectionSignature(valuesFromVdcm(vdcm)) : null
  const testMode: 'definition' | 'saved' | 'needs-password' =
    !editing || values.readPassword !== '' ? 'definition' : signature === savedConnection ? 'saved' : 'needs-password'

  const testMutation = useMutation({
    mutationFn: (job: TestJob) =>
      job.kind === 'definition' ? testVdcmDefinition(job.body, session.csrfToken) : testStoredVdcm(job.id, session.csrfToken),
    onMutate: () => {
      setTestError(null)
    },
    onSuccess: (result, job) => {
      setTest({ signature: job.signature, result, source: job.kind === 'definition' ? 'form' : 'saved' })
    },
    onError: (error) => {
      if (error instanceof ApiError && error.status === 422) {
        const mapped = mapProblem(error.status, error.problem, 'The connection test was rejected')
        showErrors(mapped.fields, mapped.general)
      } else {
        setTestError(networkMessage(error, 'run the test'))
      }
    },
  })

  function runTest() {
    if (testMode === 'needs-password') return
    const found = validate(values, { initial: vdcm, removePrivileged })
    const blocking = Object.fromEntries(
      Object.entries(found).filter(([key]) => TEST_FIELDS.includes(key as FieldKey)),
    ) as FieldErrors
    // Testing the saved definition needs no password in the form; testing the form's does.
    if (testMode === 'saved') delete blocking.readPassword
    if (Object.keys(blocking).length > 0) {
      showErrors(blocking, [])
      return
    }
    setGeneral([])
    if (testMode === 'saved' && vdcm) testMutation.mutate({ kind: 'saved', id: vdcm.id, signature })
    else testMutation.mutate({ kind: 'definition', body: buildDefinition(values), signature })
  }

  // ---- save --------------------------------------------------------------------------

  const pin = verified ? presented : undefined
  const patch = vdcm ? buildPatch(vdcm, values, { removePrivileged, pin }) : null
  const unchanged = patch !== null && Object.keys(patch).length === 0

  let blockedReason: string | null = null
  if (needsVerification && presented === undefined) {
    blockedReason = 'Run “Test connection” first. In pinned mode you must review the certificate before it is trusted.'
  } else if (needsVerification && !verified) {
    blockedReason = 'Tick “I have verified this certificate” to continue.'
  } else if (unchanged) {
    blockedReason = 'There are no changes to save.'
  }

  const saveMutation = useMutation({
    mutationFn: (job: SaveJob) =>
      job.kind === 'create' ? createVdcm(job.body, session.csrfToken) : updateVdcm(job.id, job.body, session.csrfToken),
    onSuccess: (saved, job) => {
      if (job.kind === 'update') queryClient.setQueryData(vdcmKeys.detail(saved.id), saved)
      void queryClient.invalidateQueries({ queryKey: vdcmKeys.all })
      void queryClient.invalidateQueries({ queryKey: deviceTagKeys.all }) // the tags and their device counts changed
      toast.success(
        job.kind === 'create' ? `Added device ${displayName(saved)}.` : `Saved changes to ${displayName(saved)}.`,
      )
      onClose()
    },
    onError: (error) => {
      if (error instanceof ApiError) {
        const mapped = mapProblem(error.status, error.problem, 'The device could not be saved')
        showErrors(mapped.fields, mapped.general)
      } else {
        showErrors({}, [networkMessage(error, 'save the device')])
      }
    },
  })

  function onSubmit(event: SubmitEvent<HTMLFormElement>) {
    event.preventDefault()
    if (saveMutation.isPending) return
    const found = validate(values, { initial: vdcm, removePrivileged })
    if (Object.keys(found).length > 0) {
      showErrors(found, [])
      return
    }
    if (blockedReason !== null) return
    setGeneral([])
    if (vdcm && patch) saveMutation.mutate({ kind: 'update', id: vdcm.id, body: patch })
    else saveMutation.mutate({ kind: 'create', body: buildDefinition(values, pin) })
  }

  const hadPrivileged = vdcm?.credentials.privileged !== undefined
  const keepingPrivileged = hadPrivileged && !removePrivileged
  const blockedId = `${radioName}-blocked`
  // The edit points the stored credentials at another endpoint: the passwords must be typed again (never prefilled).
  const retargeted = vdcm ? retargetedFields(vdcm, values) : []
  const mustReenter = retargeted.length > 0
  const retargetNoteId = `${radioName}-retarget`

  return (
    <form ref={formRef} noValidate onSubmit={onSubmit} className="flex min-h-0 flex-1 flex-col">
      <div className="grid min-h-0 flex-1 grid-cols-1 gap-x-3 gap-y-4 overflow-y-auto px-4 py-3 sm:grid-cols-2">
        <TextField
          label="Display name"
          value={values.name}
          onChange={(v) => { set('name', v) }}
          error={errors.name}
          hint="Optional. Defaults to the device's own name."
          className="sm:col-span-2"
        />
        <SegmentedField
          label="Type"
          value={values.product}
          options={PRODUCTS.map((p) => ({ value: p, label: PRODUCT_LABEL[p] }))}
          onChange={(v) => { set('product', v) }}
          error={errors.product}
          hint={values.product === 'meg' ? MEG_HELP : undefined}
        />
        <TextField
          label="Management IP or host name"
          value={values.mgmtHost}
          onChange={(v) => { set('mgmtHost', v) }}
          error={errors.mgmtHost}
          required
          mono
          placeholder="10.0.0.10"
        />
        <TextField
          label="REST port"
          value={values.restPort}
          onChange={(v) => { set('restPort', v) }}
          error={errors.restPort}
          required
          mono
          inputMode="numeric"
        />

        <fieldset className="flex flex-col gap-2 sm:col-span-2">
          <legend className="mb-1 font-medium">TLS verification</legend>
          {TLS_MODES.map((mode) => (
            <label key={mode} className="flex items-center gap-2">
              <input
                type="radio"
                name={`${radioName}-tls`}
                checked={values.tlsMode === mode}
                onChange={() => { set('tlsMode', mode) }}
                className="size-4 accent-accent"
              />
              {TLS_MODE_LABEL[mode]}
            </label>
          ))}
          {errors.tlsMode !== undefined && <p className="text-data text-state-alarm">{errors.tlsMode}</p>}
          {values.tlsMode === 'insecure' && (
            <p className="text-data text-fg-2">The certificate is not checked, so anyone on the network path could impersonate the device.</p>
          )}
          {pinned && (
            <TextField
              label="Certificate fingerprint (SHA-256)"
              value={values.fingerprint}
              onChange={(v) => { set('fingerprint', v) }}
              error={errors.fingerprint}
              mono
              placeholder="aa:bb:cc:…"
              hint="Optional. Leave empty to read the certificate from the device when you test the connection, then review and pin it."
            />
          )}
        </fieldset>

        <fieldset className="grid grid-cols-1 gap-3 sm:col-span-2 sm:grid-cols-2">
          <legend className="mb-1 font-medium">Read credential</legend>
          {mustReenter && (
            <p
              id={retargetNoteId}
              role="status"
              className="rounded-chip border border-line bg-surface px-2 py-1.5 text-fg-2 sm:col-span-2"
            >
              {retargetExplanation(retargeted, keepingPrivileged)}
            </p>
          )}
          <TextField
            label="Read user name"
            value={values.readUsername}
            onChange={(v) => { set('readUsername', v) }}
            error={errors.readUsername}
            required
            autoComplete="off"
          />
          <TextField
            label="Read password"
            type="password"
            value={values.readPassword}
            onChange={(v) => { set('readPassword', v) }}
            error={errors.readPassword}
            required={!editing || mustReenter}
            autoComplete="new-password"
            hint={
              editing
                ? mustReenter
                  ? 'Required: the stored password is not sent to a changed endpoint.'
                  : vdcm.credentials.read.passwordSet
                    ? 'Password set — leave blank to keep.'
                    : 'No password is stored.'
                : undefined
            }
          />
        </fieldset>

        <fieldset className="grid grid-cols-1 gap-3 sm:col-span-2 sm:grid-cols-2">
          <legend className="mb-1 font-medium">Privileged credential (optional)</legend>
          {removePrivileged ? (
            <div className="flex items-center gap-3 sm:col-span-2">
              <p>The privileged credential will be removed when you save.</p>
              <Button
                onClick={() => {
                  setRemovePrivileged(false)
                  set('privUsername', vdcm?.credentials.privileged?.username ?? '')
                }}
              >
                Keep it
              </Button>
            </div>
          ) : (
            <>
              <TextField
                label="Privileged user name"
                value={values.privUsername}
                onChange={(v) => { set('privUsername', v) }}
                error={errors.privUsername}
                autoComplete="off"
                hint={hadPrivileged ? undefined : 'Used only to remediate alarm settings.'}
              />
              <TextField
                label="Privileged password"
                type="password"
                value={values.privPassword}
                onChange={(v) => { set('privPassword', v) }}
                error={errors.privPassword}
                required={mustReenter && keepingPrivileged}
                autoComplete="new-password"
                hint={
                  keepingPrivileged
                    ? mustReenter
                      ? 'Required: the stored password is not sent to a changed endpoint.'
                      : 'Password set — leave blank to keep.'
                    : undefined
                }
              />
              {keepingPrivileged && (
                <div className="sm:col-span-2">
                  <Button
                    onClick={() => {
                      setRemovePrivileged(true)
                      set('privUsername', '')
                      set('privPassword', '')
                    }}
                  >
                    Remove privileged credential
                  </Button>
                </div>
              )}
            </>
          )}
        </fieldset>

        {vdcm && <DeviceHaBlock vdcm={vdcm} onOpenGroups={onOpenGroups} />}
        <TagsField value={values.tags} onChange={(v) => { set('tags', v) }} error={errors.tags} />
        <CheckboxField
          label="Monitor this device"
          checked={values.enabled}
          onChange={(v) => { set('enabled', v) }}
          hint="When off, the monitor stops polling it."
          className="sm:col-span-2"
        />

        <details
          className="sm:col-span-2"
          open={advancedOpen}
          onToggle={(event) => {
            setAdvancedOpen(event.currentTarget.open)
          }}
        >
          <summary className="cursor-pointer font-medium">Advanced</summary>
          <div className="mt-2 grid grid-cols-1 gap-3 sm:grid-cols-2">
            <TextField
              label="Service metrics port"
              value={values.metricsServicePort}
              onChange={(v) => { set('metricsServicePort', v) }}
              error={errors.metricsServicePort}
              mono
              inputMode="numeric"
            />
            <TextField
              label="Host metrics port"
              value={values.metricsHostPort}
              onChange={(v) => { set('metricsHostPort', v) }}
              error={errors.metricsHostPort}
              mono
              inputMode="numeric"
            />
          </div>
        </details>

        <section aria-labelledby={`${radioName}-test`} className="flex flex-col gap-2 border-t border-line pt-3 sm:col-span-2">
          <div className="flex flex-wrap items-center gap-3">
            <h3 id={`${radioName}-test`} className="font-medium">
              Connection
            </h3>
            <Button
              onClick={runTest}
              disabled={testMutation.isPending || testMode === 'needs-password'}
              aria-describedby={testMode === 'needs-password' ? `${radioName}-test-hint` : undefined}
            >
              {testMutation.isPending && <Loader2 className="size-4 animate-spin motion-reduce:animate-none" aria-hidden="true" />}
              {testMutation.isPending ? 'Testing…' : 'Test connection'}
            </Button>
            {testMode === 'needs-password' && (
              <span id={`${radioName}-test-hint`} className="text-data text-fg-2">
                Enter the read password to test the changed settings.
              </span>
            )}
          </div>
          <div role="status" aria-live="polite" className="flex flex-col gap-2">
            {testError !== null && <p role="alert">{testError}</p>}
            {currentTest && (
              <>
                {currentTest.source === 'saved' && <p className="text-data text-fg-2">Result for the saved definition.</p>}
                <TestSteps result={currentTest.result} />
              </>
            )}
          </div>
          {pinned && presented !== undefined && presented !== '' && (
            <FingerprintReview
              presented={presented}
              typed={values.fingerprint}
              verified={verified}
              onVerifiedChange={(checked) => {
                setVerifiedFingerprint(checked ? presented : '')
              }}
            />
          )}
        </section>
      </div>

      <footer className="flex flex-col gap-2 border-t border-line px-4 py-3">
        {general.length > 0 && (
          <div role="alert" className="rounded-chip border border-state-alarm px-2 py-1.5">
            {general.map((message) => (
              <p key={message}>{message}</p>
            ))}
          </div>
        )}
        <div className="flex items-center justify-end gap-3">
          {blockedReason !== null && (
            <p id={blockedId} className="mr-auto text-data text-fg-2">
              {blockedReason}
            </p>
          )}
          <Button onClick={onClose} disabled={saveMutation.isPending}>
            Cancel
          </Button>
          <Button
            type="submit"
            variant="primary"
            disabled={saveMutation.isPending || blockedReason !== null}
            aria-describedby={blockedReason !== null ? blockedId : undefined}
          >
            {saveMutation.isPending ? 'Saving…' : 'Save'}
          </Button>
        </div>
      </footer>
    </form>
  )
}
