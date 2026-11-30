import { API_BASE, ApiError, type Problem } from './client'

/*
 * Excel export and import of the vDCM list (API_SPEC §3.5, "vDCM list in Excel"; internal/vdcmxlsx).
 * The import is two calls with the same file: a dry run that only plans, then an apply.
 */

export type ImportAction = 'create' | 'update' | 'unchanged' | 'error'

/** Column ids the server uses in plans. */
export type ImportColumn =
  | 'name'
  | 'mgmt_host'
  | 'rest_port'
  | 'metrics_service_port'
  | 'metrics_host_port'
  | 'tls_mode'
  | 'tls_fingerprint'
  | 'ha_group'
  | 'ha_role'
  | 'tags'
  | 'product'
  | 'enabled'
  | 'username'
  | 'password'
  | 'privileged_username'
  | 'privileged_password'

export interface ImportChange {
  field: ImportColumn
  from: string
  to: string
  /** A secret changes without its value being shown. */
  secret?: boolean
}

export interface ImportRow {
  /** Row number in the sheet. */
  row: number
  action: ImportAction
  matchedBy?: string
  id?: string
  name: string
  mgmtHost: string
  restPort: number
  changes: ImportChange[]
  errors: { field: string; message: string }[]
  warnings: string[]
}

export interface ImportPlan {
  dryRun: boolean
  applied: boolean
  planId: string
  canApply: boolean
  file: { name: string; format: 'xlsx' | 'csv'; sizeBytes: number; sha256: string }
  totals: { rows: number; create: number; update: number; unchanged: number; error: number }
  rows: ImportRow[]
  warnings: string[]
  notice: string
  columns: { recognized: string[]; ignored: string[]; unknown: string[] }
}

/** A failed import call; a refusal of a readable file (409, 422) carries the plan it is about. */
export class ImportError extends ApiError {
  readonly plan: ImportPlan | undefined

  constructor(status: number, problem: Problem | undefined, plan: ImportPlan | undefined) {
    super(status, problem)
    this.name = 'ImportError'
    this.plan = plan
  }
}

/** Column headers as they are in the spreadsheet, for messages. */
export const COLUMN_LABEL: Readonly<Record<string, string>> = {
  name: 'Name',
  mgmt_host: 'Management host',
  rest_port: 'REST port',
  metrics_service_port: 'Metrics service port',
  metrics_host_port: 'Metrics host port',
  tls_mode: 'TLS mode',
  tls_fingerprint: 'TLS fingerprint',
  ha_group: 'HA group',
  ha_role: 'HA role',
  tags: 'Tags',
  product: 'Product',
  enabled: 'Enabled',
  username: 'Username',
  password: 'Password',
  privileged_username: 'Privileged username',
  privileged_password: 'Privileged password',
}

export function columnLabel(id: string): string {
  return COLUMN_LABEL[id] ?? id
}

export interface ImportOptions {
  /** Plan only (default) or store. */
  apply?: { planId: string }
  signal?: AbortSignal
}

/** POST /vdcms/import with the file. Only an administrator may call it. */
export async function importVdcms(file: File, csrfToken: string, options: ImportOptions = {}): Promise<ImportPlan> {
  const query = options.apply
    ? `?dryRun=false&confirm=true&planId=${encodeURIComponent(options.apply.planId)}`
    : '?dryRun=true'
  const form = new FormData()
  form.append('file', file, file.name)
  const response = await fetch(`${API_BASE}/vdcms/import${query}`, {
    method: 'POST',
    headers: { Accept: 'application/json', 'X-CSRF-Token': csrfToken },
    body: form,
    credentials: 'same-origin',
    ...(options.signal && { signal: options.signal }),
  })
  let parsed: unknown
  try {
    parsed = await response.json()
  } catch {
    parsed = undefined
  }
  const body = typeof parsed === 'object' && parsed !== null ? (parsed as Problem & Partial<ImportPlan>) : undefined
  if (!response.ok) {
    throw new ImportError(response.status, body, body && Array.isArray(body.rows) ? (body as ImportPlan) : undefined)
  }
  return parsed as ImportPlan
}

function fileNameOf(response: Response, fallback: string): string {
  const header = response.headers.get('Content-Disposition') ?? ''
  const match = /filename="?([^";]+)"?/.exec(header)
  return match?.[1] ?? fallback
}

/** Downloads a generated workbook through the session, so that a failure can be reported instead of saved. */
export async function downloadWorkbook(path: string, fallbackName: string): Promise<void> {
  const response = await fetch(API_BASE + path, { credentials: 'same-origin' })
  if (!response.ok) {
    let problem: Problem | undefined
    try {
      problem = (await response.json()) as Problem
    } catch {
      problem = undefined
    }
    throw new ApiError(response.status, problem)
  }
  const blob = await response.blob()
  const url = URL.createObjectURL(blob)
  try {
    const link = document.createElement('a')
    link.href = url
    link.download = fileNameOf(response, fallbackName)
    document.body.appendChild(link)
    link.click()
    link.remove()
  } finally {
    // Revoking at once can cancel the download in some browsers.
    window.setTimeout(() => {
      URL.revokeObjectURL(url)
    }, 10_000)
  }
}

export const exportVdcms = () => downloadWorkbook('/vdcms/export.xlsx', 'vdcms.xlsx')
export const downloadImportTemplate = () => downloadWorkbook('/vdcms/import-template.xlsx', 'vdcm-import-template.xlsx')
