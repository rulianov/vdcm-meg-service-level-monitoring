import { queryOptions } from '@tanstack/react-query'
import { apiFetch } from './client'

/*
 * Global settings (API_SPEC "Settings", internal/appsettings). Everyone signed in reads them; an
 * administrator changes them.
 */

export const GROUP_BY = ['channel_id', 'channel_id_only', 'name', 'none'] as const
export type GroupByMode = (typeof GROUP_BY)[number]
export const NAME_FROM = ['service', 'channel_id'] as const
export type NameFromMode = (typeof NAME_FROM)[number]

/** How the Services list groups services and what it calls a group. */
export interface ServicesSetting {
  groupBy: GroupByMode
  nameFrom: NameFromMode
}

export interface ServicesSettingResponse extends ServicesSetting {
  defaults: ServicesSetting
  /** False while the default applies. */
  custom: boolean
  updatedAt: string | null
  updatedBy?: string
}

export const settingsKeys = {
  services: ['settings', 'services'] as const,
  protection: ['settings', 'protection'] as const,
  passwordPolicy: ['settings', 'password-policy'] as const,
  redundancyModel: ['settings', 'redundancy-model'] as const,
}

export const servicesSettingQuery = () =>
  queryOptions({
    queryKey: settingsKeys.services,
    queryFn: ({ signal }) => apiFetch<ServicesSettingResponse>('/settings/services', { signal }),
    staleTime: 60_000,
  })

export const saveServicesSetting = (body: ServicesSetting, csrfToken: string) =>
  apiFetch<ServicesSettingResponse>('/settings/services', { method: 'PUT', body, csrfToken })

export const PROTECTION_MODES = ['failover', 'any_backup', 'off'] as const
export type ProtectionMode = (typeof PROTECTION_MODES)[number]

/** The rule that says when a service counts as running on its backup (PROTECTED, `running_on_backup`). */
export interface ProtectionSetting {
  mode: ProtectionMode
}

export interface ProtectionSettingResponse extends ProtectionSetting {
  defaults: ProtectionSetting
  custom: boolean
  updatedAt: string | null
  updatedBy?: string
}

export const protectionSettingQuery = () =>
  queryOptions({
    queryKey: settingsKeys.protection,
    queryFn: ({ signal }) => apiFetch<ProtectionSettingResponse>('/settings/protection', { signal }),
    staleTime: 60_000,
  })

export const saveProtectionSetting = (body: ProtectionSetting, csrfToken: string) =>
  apiFetch<ProtectionSettingResponse>('/settings/protection', { method: 'PUT', body, csrfToken })

/** Which redundancy model the monitor runs (internal/appsettings/redundancy_model.go); `groups` is the default. */
export type RedundancyModelName = 'legacy' | 'shadow' | 'groups'

/** `GET /settings/redundancy-model` (engineers and administrators). Only the fields the UI shows; it is changed through the API only. */
export interface RedundancyModelResponse {
  model: RedundancyModelName | (string & {})
  /** False while the default applies (nobody saved a value). */
  custom: boolean
  updatedAt?: string | null
  updatedBy?: string
  defaults: { model: string }
}

export const redundancyModelQuery = () =>
  queryOptions({
    queryKey: settingsKeys.redundancyModel,
    queryFn: ({ signal }) => apiFetch<RedundancyModelResponse>('/settings/redundancy-model', { signal }),
    staleTime: 60_000,
  })

/*
 * The password policy (internal/auth/policy.go, internal/appsettings/password_policy.go): what a password must
 * satisfy when it is SET. Engineers read it, an administrator changes it with If-Match. It never applies to a
 * sign-in or to a password already stored.
 */

export interface PasswordPolicy {
  /** Fewest characters, 1 to `limits.minLengthMax`. */
  minLength: number
  /** Most bytes, up to `limits.maxLengthMax`. */
  maxLength: number
  /** How many of lower case, upper case, digit and other a password must mix (0 to 4). */
  minClasses: number
  /** From this length `minClasses` no longer applies; 0 means it always applies. */
  skipClassesFrom: number
  requireLowercase: boolean
  requireUppercase: boolean
  requireDigit: boolean
  requireSymbol: boolean
  rejectCommon: boolean
  rejectUsernameInPassword: boolean
  rejectRepeatedChar: boolean
}

export interface PasswordPolicyResponse extends PasswordPolicy {
  /** The policy before anybody changes it. */
  defaults: PasswordPolicy
  /** The preset for a lab: one character is enough, no class, no lists. */
  simple: PasswordPolicy
  limits: { minLengthMax: number; maxLengthMax: number }
  /** False while the default applies. */
  custom: boolean
  updatedAt: string | null
  updatedBy?: string
  /** Send as `If-Match` when saving. */
  etag: string
}

export const passwordPolicyQuery = () =>
  queryOptions({
    queryKey: settingsKeys.passwordPolicy,
    queryFn: ({ signal }) => apiFetch<PasswordPolicyResponse>('/settings/password-policy', { signal }),
    // Always fresh when a form that sets a password opens: an administrator may have changed it a minute ago.
    staleTime: 0,
  })

export const savePasswordPolicy = (policy: PasswordPolicy, etag: string, csrfToken: string) =>
  apiFetch<PasswordPolicyResponse>('/settings/password-policy', { method: 'PUT', body: policy, ifMatch: etag, csrfToken })

/** The fields of the policy, without the metadata of the response. */
export function policyOf(r: PasswordPolicy): PasswordPolicy {
  return {
    minLength: r.minLength,
    maxLength: r.maxLength,
    minClasses: r.minClasses,
    skipClassesFrom: r.skipClassesFrom,
    requireLowercase: r.requireLowercase,
    requireUppercase: r.requireUppercase,
    requireDigit: r.requireDigit,
    requireSymbol: r.requireSymbol,
    rejectCommon: r.rejectCommon,
    rejectUsernameInPassword: r.rejectUsernameInPassword,
    rejectRepeatedChar: r.rejectRepeatedChar,
  }
}
