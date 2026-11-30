import type { ImportPlan, ImportRow } from '@/api/vdcmImport'
import type { Role } from '@/domain/roles'
import type { Vdcm } from '@/api/vdcms'
import { vdcmFixture } from './fakeVdcmApi'

/*
 * Stand-in for the Excel routes of internal/vdcmxlsx: `GET /vdcms/export.xlsx`, `GET /vdcms/import-template.xlsx`
 * and `POST /vdcms/import` (multipart; dry run by default; `dryRun=false&confirm=true` applies). The plan comes from
 * the options, as the spreadsheet itself is not parsed in tests; what is checked is how the UI drives the API.
 */

export interface FakeVdcmImportOptions {
  /** Rows of the plan every upload gets. */
  rows?: ImportRow[]
  warnings?: string[]
  /** The dry run refuses the file (unreadable, too large). */
  fileError?: { status: number; detail: string }
  /** The apply fails: 409 (registry changed) or 422 carry the plan as it is now. */
  applyFailure?: { status: number; detail: string; plan?: ImportPlan }
  /** A failing export or template download. */
  downloadFailure?: { status: number; detail: string }
}

export interface RecordedUpload {
  fileName: string
  fileSize: number
  dryRun: boolean
  confirm: string | null
  planId: string | null
}

export const importRowFixture = (patch: Partial<ImportRow> & { row: number }): ImportRow => ({
  action: 'create',
  name: `Device ${patch.row}`,
  mgmtHost: `10.1.0.${patch.row}`,
  restPort: 8443,
  changes: [],
  errors: [],
  warnings: [],
  ...patch,
})

export function importPlanFixture(rows: ImportRow[], patch: Partial<ImportPlan> = {}): ImportPlan {
  const count = (a: ImportRow['action']) => rows.filter((r) => r.action === a).length
  const totals = { rows: rows.length, create: count('create'), update: count('update'), unchanged: count('unchanged'), error: count('error') }
  return {
    dryRun: true,
    applied: false,
    planId: 'plan-1',
    canApply: totals.error === 0 && totals.create + totals.update > 0,
    file: { name: 'devices.xlsx', format: 'xlsx', sizeBytes: 5000, sha256: 'ab'.repeat(32) },
    totals,
    rows,
    warnings: [],
    notice: 'An import never deletes or disables a device: devices that are not in the file are left as they are.',
    columns: { recognized: ['Name', 'Management host'], ignored: [], unknown: [] },
    ...patch,
  }
}

export const DEFAULT_IMPORT_ROWS: ImportRow[] = [
  importRowFixture({ row: 2, action: 'create', name: 'Brand new', mgmtHost: '10.1.0.2', warnings: ['the device certificate will be read and pinned when the import is applied'] }),
  importRowFixture({
    row: 3,
    action: 'update',
    name: 'Renamed',
    mgmtHost: '10.0.0.1',
    id: 'a',
    matchedBy: 'mgmtHost+restPort',
    changes: [
      { field: 'name', from: 'Alpha', to: 'Renamed' },
      { field: 'password', from: '', to: '', secret: true },
    ],
  }),
  importRowFixture({ row: 4, action: 'unchanged', name: 'Same', mgmtHost: '10.0.0.3', id: 'c', matchedBy: 'mgmtHost+restPort' }),
]

const problem = (status: number, detail: string, extra: object = {}) =>
  new Response(JSON.stringify({ title: String(status), status, detail, ...extra }), {
    status,
    headers: { 'Content-Type': 'application/problem+json' },
  })

interface Context {
  role: Role
  unauthorized: () => boolean
  addVdcm: (v: Vdcm) => void
}

export function createVdcmImportApi(options: FakeVdcmImportOptions | undefined, ctx: Context) {
  const uploads: RecordedUpload[] = []
  let created = 0

  function handle(method: string, path: string, query: URLSearchParams, body: unknown): Response | null {
    const download = (name: string) => {
      if (ctx.unauthorized()) return problem(401, 'sign in')
      if (options?.downloadFailure) return problem(options.downloadFailure.status, options.downloadFailure.detail)
      return new Response(new Blob(['PK-fake-workbook']), {
        status: 200,
        headers: {
          'Content-Type': 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet',
          'Content-Disposition': `attachment; filename=${name}`,
        },
      })
    }
    if (method === 'GET' && path === '/vdcms/export.xlsx') return download('vdcms-20261106-103000.xlsx')
    if (method === 'GET' && path === '/vdcms/import-template.xlsx') return download('vdcm-import-template.xlsx')
    if (method !== 'POST' || path !== '/vdcms/import') return null

    if (ctx.role !== 'admin') return problem(403, 'requires the admin role')
    const file = body instanceof FormData ? body.get('file') : null
    if (!(file instanceof File)) return problem(422, 'no file was sent in the field "file"')
    const dryRun = query.get('dryRun') !== 'false'
    uploads.push({ fileName: file.name, fileSize: file.size, dryRun, confirm: query.get('confirm'), planId: query.get('planId') })

    if (options?.fileError) return problem(options.fileError.status, options.fileError.detail)
    const plan = importPlanFixture(structuredClone(options?.rows ?? DEFAULT_IMPORT_ROWS), {
      file: { name: file.name, format: file.name.toLowerCase().endsWith('.csv') ? 'csv' : 'xlsx', sizeBytes: file.size, sha256: 'ab'.repeat(32) },
      warnings: options?.warnings ?? [],
    })
    if (dryRun) return Response.json(plan)

    if (query.get('confirm') !== 'true') return problem(400, 'applying an import needs confirm=true')
    if (options?.applyFailure) {
      const { status, detail, plan: failedPlan } = options.applyFailure
      return problem(status, detail, failedPlan ?? plan)
    }
    for (const row of plan.rows) {
      if (row.action === 'create') {
        created += 1
        ctx.addVdcm(vdcmFixture({ id: `imp${created}`, name: row.name, mgmtHost: row.mgmtHost, restPort: row.restPort, health: 'UNKNOWN' }))
      }
    }
    return Response.json({ ...plan, dryRun: false, applied: true, canApply: false })
  }

  return { handle, uploads }
}
