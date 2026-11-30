import { contextText, type ChartContextInfo } from './context'
import { alignSeries, type ChartSeries } from './series'
import { sourceText } from './source'

/*
 * CSV export of a chart. The file starts with what the chart is (title, the context line, the unit, the window),
 * then one row of names and one of sources for the columns, then the samples on the chart's own time grid.
 */

/** A cell: quoted when it needs it; text that a spreadsheet would run as a formula gets a leading apostrophe. */
export function csvCell(value: string | number | null | undefined): string {
  if (value === null || value === undefined) return ''
  if (typeof value === 'number') return Number.isFinite(value) ? String(value) : ''
  const safe = /^[=+\-@\t\r]/.test(value) ? `'${value}` : value
  return /[",\n\r]/.test(safe) ? `"${safe.replaceAll('"', '""')}"` : safe
}

/** Byte-order mark: without it a spreadsheet reads the UTF-8 text as Latin-1. */
const BOM = String.fromCharCode(0xfeff)

const row = (cells: readonly (string | number | null | undefined)[]) => cells.map(csvCell).join(',')

export interface CsvInput {
  title: string
  /** What the values are: "packets per 1 min", "Mb/s". */
  unit: string
  context: ChartContextInfo
  series: readonly ChartSeries[]
  step: number
  window: { from: number; to: number }
}

/** The CSV text of a chart (UTF-8 with a byte-order mark so a spreadsheet reads `›` and `·` right). Times are ISO 8601 in UTC. */
export function chartCsv({ title, unit, context, series, step, window }: CsvInput): string {
  const [xs, ...columns] = alignSeries(series, step, window.from, window.to)
  const iso = (t: number) => new Date(t * 1000).toISOString()
  const lines = [
    row(['Chart', title]),
    row(['Context', contextText(context)]),
    row(['Unit', unit]),
    row(['From (UTC)', iso(window.from), 'To (UTC)', iso(window.to), 'Step (s)', step]),
    row(['Series', ...series.map((s) => s.label)]),
    row(['Source', ...series.map((s) => (s.source ? sourceText(s.source) : ''))]),
    '',
    row(['Time (UTC)', ...series.map((s) => s.label)]),
    ...xs.map((t, i) => row([iso(t), ...columns.map((c) => c[i])])),
  ]
  return `${BOM}${lines.join('\r\n')}\r\n`
}

/** A file name from a chart title: `srt-packets-lost.csv`. */
export function csvFileName(title: string): string {
  const base = title
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '')
  return `${base || 'chart'}.csv`
}

/** Offers the text as a download. Does nothing where there is no Blob URL support (tests). */
export function downloadCsv(name: string, text: string): void {
  if (typeof URL.createObjectURL !== 'function') return
  const url = URL.createObjectURL(new Blob([text], { type: 'text/csv;charset=utf-8' }))
  const a = document.createElement('a')
  a.href = url
  a.download = name
  a.click()
  URL.revokeObjectURL(url)
}
