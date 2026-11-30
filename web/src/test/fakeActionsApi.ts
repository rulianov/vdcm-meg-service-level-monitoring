import type { ActionList, ActionOutcome, ActionState, ExecuteRequest, RedundancyAction } from '@/api/actions'
import type { Role } from '@/domain/roles'

/*
 * Redundancy actions part of the fake monitor API (tests only): `GET /services/{id}/actions` and
 * `POST /services/{id}/actions/{actionId}`. It mirrors internal/actions/http.go: operators list, engineers run,
 * `reason` is optional (at most 500 characters), `via` is "path", "panel" or absent, `confirm` unless a dry run, 404 for an action that is not offered, 409 for one that is
 * offered but cannot run, and a 200 outcome with `done`, `failed` or `unverified` once the device was asked.
 */

const problem = (status: number, detail: string, errors?: { field: string; code: string; message: string }[]) =>
  new Response(JSON.stringify({ title: String(status), status, detail, ...(errors && { errors }) }), {
    status,
    headers: { 'Content-Type': 'application/problem+json' },
  })

export interface FakeActionsOptions {
  /** Actions by service id. A service that is not listed answers 404. */
  actions?: Record<string, RedundancyAction[]>
  /** Answer the list route with this status instead of the list. */
  failListWith?: number
  /** Status the execution reports, by action id; default `done`. */
  statuses?: Record<string, ActionOutcome['status']>
  /** Answer every execution with this problem status (a busy device, say). */
  failRunWith?: number
  /** `liveAt` of the list (the moment of the live state it was planned from). */
  liveAt?: string
  /** Called for a real (not dry) run that was accepted: a test changes the list here, as the device would. */
  onRun?: (action: RedundancyAction) => void
  /** Actions whose target the device already shows as active (the dry run reads it; the diagram is out of date). */
  deviceHasTarget?: string[]
  /** Actions whose dry run answers `failed` (the device no longer lists the leg). */
  dryFails?: string[]
}

export function actionFixture(patch: Partial<RedundancyAction> & Pick<RedundancyAction, 'id' | 'title'>): RedundancyAction {
  return {
    kind: 'activate_input',
    level: 'input',
    description: `On MUX 01, the input will carry the service.`,
    vdcmId: 'mux1',
    vdcmName: 'MUX 01',
    entity: { entityId: 'e-m1', kind: 'source', label: 'IN 233.32.1.8:50000' },
    from: { role: 'backup', label: 'IN 233.33.1.2:50000', entityId: 'e-b1' },
    to: { role: 'main', label: 'IN 233.32.1.8:50000', entityId: 'e-m1' },
    currentlyActive: false,
    hopLeg: 'main',
    hopActive: true,
    available: true,
    ...patch,
  }
}

/** The lab case: MUX 01 carries its backup input, MUX 02 is the standby device; plus the always-unavailable device hand-over. */
export function labActions(): RedundancyAction[] {
  return [
    actionFixture({ id: 'act_main', title: 'Use input 233.32.1.8:50000 on MUX 01' }),
    actionFixture({
      id: 'act_backup',
      title: 'Use input 233.33.1.2:50000 on MUX 01',
      to: { role: 'backup', label: 'IN 233.33.1.2:50000', entityId: 'e-b1' },
      from: { role: 'backup', label: 'IN 233.33.1.2:50000', entityId: 'e-b1' },
      currentlyActive: true,
      available: false,
      reasonCode: 'already_active',
      reason: 'This input already carries the service.',
    }),
    actionFixture({
      id: 'act_out',
      kind: 'switch_leg',
      level: 'output',
      title: 'Switch output 235.10.1.1:50000 to backup input 233.33.1.2:50000 on MUX 02',
      vdcmId: 'mux2',
      vdcmName: 'MUX 02',
      hopLeg: 'backup',
      hopActive: false,
      entity: { entityId: 'e-ots2', kind: 'output_service', label: 'OUT 235.10.1.1:50000' },
      from: { role: 'main', label: 'IN 233.32.1.8:50000' },
      to: { role: 'backup', label: 'IN 233.33.1.2:50000' },
      warnings: ['The TS backup mode is Revertive: the device may switch back by itself after its configured delay.'],
    }),
    actionFixture({
      id: 'act_dev',
      kind: 'switch_leg',
      level: 'device',
      title: 'Switch output to backup (MUX 02)',
      vdcmId: 'mux2',
      vdcmName: 'MUX 02',
      hopLeg: 'backup',
      hopActive: false,
      entity: { entityId: 'mux2', kind: 'vdcm', label: 'MUX 02' },
      from: { role: 'main', label: 'MUX 01' },
      to: { role: 'backup', label: 'MUX 02' },
      available: false,
      reasonCode: 'not_supported',
      reason: 'Switching a whole device of a main/backup pair is not offered: the vDCM API documentation does not describe it.',
    }),
  ]
}

export function createActionsApi(options: FakeActionsOptions = {}, env: { role: Role; unauthorized: () => boolean }) {
  const state = (a: RedundancyAction, active: 'from' | 'to'): ActionState => ({
    active: active === 'from' ? a.from : a.to,
    legs: [a.from, a.to],
    detail: active === 'from' ? 'activeBackupTS=1' : 'activeBackupTS=0',
  })
  return {
    handle(method: string, path: string, _query: URLSearchParams, body: unknown): Response | null {
      const seg = path.split('/').filter(Boolean)
      if (seg[0] !== 'services' || seg[2] !== 'actions') return null
      const id = seg[1] ?? ''
      if (env.unauthorized()) return problem(401, 'sign in')
      // Without options the service simply has no redundancy to switch.
      const list = options.actions === undefined ? [] : options.actions[id]
      if (method === 'GET' && seg.length === 3) {
        if (options.failListWith !== undefined) return problem(options.failListWith, 'the actions could not be computed')
        if (env.role === 'viewer') return problem(403, 'operator role required')
        if (!list) return problem(404, 'no such service')
        const out: ActionList = {
          serviceId: id,
          pathVersion: 7,
          computedAt: '2026-11-06T12:00:00.000Z',
          ...(options.liveAt !== undefined && { liveAt: options.liveAt }),
          canExecute: env.role === 'engineer' || env.role === 'admin',
          items: list,
          total: list.length,
        }
        return Response.json(out)
      }
      if (method === 'POST' && seg.length === 4) {
        if (env.role !== 'engineer' && env.role !== 'admin') return problem(403, 'engineer role required')
        if (!list) return problem(404, 'no such service')
        const req = (body ?? {}) as Partial<ExecuteRequest>
        const reason = (req.reason ?? '').trim()
        if (reason.length > 500) {
          return problem(422, 'invalid request', [{ field: 'reason', code: 'invalid', message: 'at most 500 characters' }])
        }
        const via: string | undefined = req.via
        if (via !== undefined && via !== 'path' && via !== 'panel') {
          return problem(422, 'invalid request', [{ field: 'via', code: 'invalid', message: 'must be "path" or "panel" when given' }])
        }
        if (req.dryRun !== true && req.confirm !== true) {
          return problem(422, 'invalid request', [{ field: 'confirm', code: 'invalid', message: 'send confirm: true to execute the action' }])
        }
        const action = list.find((a) => a.id === seg[3])
        if (!action) return problem(404, 'no such action on the current path of the service')
        if (options.failRunWith !== undefined) return problem(options.failRunWith, 'another redundancy action of this service or device is already running')
        if (!action.available && action.reasonCode !== 'already_active') return problem(409, action.reason ?? 'not available', [{ field: 'action', code: action.reasonCode ?? 'unavailable', message: action.reason ?? '' }])
        const status = options.statuses?.[action.id] ?? 'done'
        const dry = req.dryRun === true
        if (!dry) options.onRun?.(action)
        const outcome: ActionOutcome = {
          status: dry ? (options.dryFails?.includes(action.id) ? 'failed' : 'done') : status,
          dryRun: dry,
          changed: !dry && status !== 'failed',
          message: dry && options.dryFails?.includes(action.id)
            ? 'The device no longer lists the leg as a distinct leg of this service. Nothing was sent.'
            : dry
            ? 'Dry run: nothing was sent. The device accepts the target as a leg of this service.'
            : status === 'done'
              ? `The device now shows ${action.to.label} as the active input.`
              : status === 'unverified'
                ? `The device accepted the request but did not show ${action.to.label} as active while it was read back.`
                : 'The device answered HTTP 409. {"validation_issue":"backup not ready"}',
          action,
          before: dry && options.deviceHasTarget?.includes(action.id) ? state(action, 'to') : state(action, 'from'),
          after: dry || status === 'failed' ? state(action, 'from') : status === 'unverified' ? state(action, 'from') : state(action, 'to'),
          payload: '{"sourcesBackupSettings":[{"sourceId":"11111111-0000-0000-0000-0000000000a1","tsBackup":{"activeBackupTS":0}}]}',
          warnings: action.warnings,
          at: '2026-11-06T12:00:05.000Z',
        }
        return Response.json(outcome)
      }
      return null
    },
  }
}
