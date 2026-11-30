import type { ReadinessState, RunItemStatus } from '@/api/readiness'

export const STATE_LABEL: Record<ReadinessState, string> = {
  ok: 'On',
  needs_enable: 'Off',
  unknown: 'Unknown',
  not_supported: 'Not available',
}

/** What each run status says, in words (never by colour alone). */
export const RUN_STATUS_LABEL: Record<RunItemStatus | 'refused', string> = {
  done: 'Switched on',
  unchanged: 'Already on',
  failed: 'Failed',
  unverified: 'Unverified',
  planned: 'Would switch on',
  refused: 'Not attempted',
}

/** Why a vDCM cannot be switched on, in words an operator can act on. Codes come from internal/readiness. */
export const REFUSAL_TEXT: Record<string, string> = {
  vdcm_disabled: 'The device is disabled in the registry.',
  rest_down: 'The REST API of the device is not up.',
  no_privileged_credential: 'No privileged (Rest user) credential is stored for the device.',
  no_master_key: 'The monitor has no master key, so it cannot use stored credentials.',
  busy: 'Another switch-on or audit of the device is running.',
  not_found: 'The device does not exist.',
  read_failed: 'The device could not be read.',
  timeout: 'The call ran out of time before this device was reached.',
  admin_required: 'Switching alarms on needs an administrator.',
}
